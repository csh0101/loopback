// Command loopbackd 是回环的本机常驻任务服务（SPEC §3.1、§3.6、§18.1）。
//
// 第 0b 波：按 §18.1 的启动顺序把各包接起来；各包实现之前，启动会在第一个未实现的步骤处退出。
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/csh0101/loopback/server/internal/artifacts"
	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/notify"
	"github.com/csh0101/loopback/server/internal/outbound"
	"github.com/csh0101/loopback/server/internal/platform"
	"github.com/csh0101/loopback/server/internal/rpc"
	"github.com/csh0101/loopback/server/internal/sources/feishu"
	"github.com/csh0101/loopback/server/internal/store"
	"github.com/csh0101/loopback/server/internal/timers"
)

// Version 由构建脚本用 -ldflags "-X main.Version=..." 写入（§3.6 版本一致性检查）。
var Version = "0.1.0-dev"

func main() { os.Exit(run()) }

func run() int {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println(Version)
		return 0
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	home, _ := os.UserHomeDir()
	env := config.Env{Getenv: os.Getenv, Home: home, UID: os.Getuid()}

	cfg, cfgErr := config.Load(env)
	if cfg.Paths.DataDir == "" {
		paths, err := config.ResolvePaths(env)
		if err != nil {
			log.Error("无法解析数据目录", "err", err)
			return 1
		}
		cfg.Paths = paths
	}
	if err := os.MkdirAll(cfg.Paths.DataDir, 0o700); err != nil {
		log.Error("无法创建数据目录", "err", err)
		return 1
	}
	lock, acquired, err := platform.TryLock(filepath.Join(cfg.Paths.DataDir, config.LockFile))
	if err != nil {
		log.Error("无法加锁", "err", err)
		return 1
	}
	if !acquired {
		log.Info("已有 loopbackd 在运行") // §3.6：以 0 退出，launchd 不会反复拉起
		return 0
	}
	defer lock.Release()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	degraded := ""
	if cfgErr != nil {
		degraded = cfgErr.Error()
	}
	var st store.Store
	if degraded == "" {
		st, err = store.Open(ctx, store.Options{
			Path:      filepath.Join(cfg.Paths.DataDir, config.DatabaseFile),
			BackupDir: filepath.Join(cfg.Paths.DataDir, "backups"),
		})
		if err != nil {
			degraded = degradedReason(err)
		}
	}
	if st != nil {
		defer st.Close()
	}
	if err := ensureUIToken(cfg.Paths.UIToken); err != nil {
		log.Error("无法写入 ui.token", "err", err)
		return 1
	}

	opts := rpc.Options{Config: cfg, DegradedReason: degraded, Peers: platform.SystemPeerVerifier{},
		ReadUIToken:   func() (string, error) { b, err := os.ReadFile(cfg.Paths.UIToken); return string(b), err },
		ServerVersion: Version, StartedAt: time.Now()}
	var tm *timers.Timers
	var fs *feishu.Adapter
	if degraded == "" {
		clock := core.NewSystemClock(nil)
		presence := timers.NewPresence(clock, time.Duration(cfg.AgentOfflineAfterSeconds)*time.Second)
		c := core.New(core.Deps{Store: st, Config: cfg, Clock: clock, Version: Version, Snooze: timers.SnoozeUntil,
			Presence: presence})
		pol := notify.New(c)
		c.Notifier = pol
		c.AddCommitListener(pol)
		arts := artifacts.New(c, cfg.Paths.DataDir)
		c.Artifacts = arts
		secrets := platform.NewSecretStore(platform.SecretOptions{Service: platform.KeychainServiceFeishu,
			FallbackDir: filepath.Join(cfg.Paths.DataDir, "secrets")})
		fs = feishu.New(feishu.Options{Core: c, Secrets: secrets})
		ob := outbound.New(c, fs)
		opts.Core = c
		opts.Services = &rpc.Services{Notify: pol, Artifacts: arts, Feishu: fs, Outbound: ob}

		// §18.1 ensure_instance_id（store.Open 首次创建时生成）与 reconcile。
		_ = st.Read(ctx, func(tx store.ReadTx) error {
			opts.InstanceID, _, err = tx.Meta(store.MetaInstanceID)
			return err
		})
		if _, err := c.Write(ctx, func(tx store.WriteTx) error {
			if err := c.Sources.EnsureBuiltin(ctx, tx); err != nil {
				return err
			}
			return c.Clients.ExpirePending(ctx, tx, clock.Now())
		}); err != nil {
			log.Warn("启动对账失败", "step", "sources/clients", "err", err)
		}
		for name, f := range map[string]func(context.Context) error{
			"artifacts.Reconcile":         arts.Reconcile,
			"outbound.MarkPendingUnknown": ob.MarkPendingUnknown,
		} {
			if err := f(ctx); err != nil {
				log.Warn("启动对账失败", "step", name, "err", err)
			}
		}
		tm = timers.New(c, timers.Deps{Notify: pol, Artifacts: arts, Presence: presence})
	}

	ln, err := rpc.Listen(cfg.Paths.Socket, cfg.Paths.SocketFallback)
	if err != nil {
		log.Error("无法绑定 socket", "err", err)
		return 1
	}
	srv, err := rpc.NewServer(opts)
	if err != nil {
		log.Error("无法启动服务", "err", err)
		return 1
	}
	if tm != nil {
		go func() {
			if err := tm.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				log.Error("计时器退出", "err", err)
			}
		}()
	}
	if fs != nil {
		if err := fs.Start(ctx); err != nil {
			log.Warn("飞书适配器未启动", "err", err)
		}
		defer fs.Stop()
	}
	if err := srv.Serve(ctx, ln); err != nil && !errors.Is(err, context.Canceled) {
		log.Error("服务退出", "err", err)
		return 1
	}
	return 0
}

// degradedReason 把打开数据库的错误转成 status 里显示的原因（§16 F8、§13.2）。
func degradedReason(err error) string {
	switch {
	case errors.Is(err, store.ErrTooNew):
		return "数据由更新版本的回环创建，请升级"
	case errors.Is(err, store.ErrMigration):
		return "迁移失败"
	case errors.Is(err, store.ErrCorrupt):
		return "数据文件无法打开"
	default:
		return "数据文件无法打开：" + err.Error()
	}
}

// ensureUIToken 在首次启动时生成 paths.ui_token（权限 0600，§6.3）。已存在则不动。
func ensureUIToken(path string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	c := core.New(core.Deps{})
	tok, err := c.RandomToken(32)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		return err
	}
	if _, err := f.WriteString(tok); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
