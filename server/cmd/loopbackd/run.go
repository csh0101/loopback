package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/csh0101/loopback/server/internal/artifacts"
	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/notify"
	"github.com/csh0101/loopback/server/internal/outbound"
	"github.com/csh0101/loopback/server/internal/platform"
	"github.com/csh0101/loopback/server/internal/rpc"
	"github.com/csh0101/loopback/server/internal/sources/feishu"
	"github.com/csh0101/loopback/server/internal/sources/folo"
	"github.com/csh0101/loopback/server/internal/store"
	"github.com/csh0101/loopback/server/internal/timers"
)

// 退出码（§3.6、AM-003）。
const (
	exitOK       = 0 // 正常关闭，或已有实例在运行
	exitFailure  = 1 // 意外错误；launchd 按 ThrottleInterval 重新拉起
	exitDiagFail = rpc.DiagExitCode
)

// backgroundGrace 是关闭时等待计时器等后台任务退出的上限（之后仍会关闭数据库，Close 会等进行中的写事务）。
const backgroundGrace = 10 * time.Second

// EnvFeishuBaseURL 仅供测试：把飞书 OpenAPI 与长连接指向本地假服务，让端到端测试走真实的适配器路径
// （配对、回复、补齐）而不连接真实飞书。只在同时设置了 LOOPBACK_DIAG_DIR（EnvDiagDir，仅测试）时生效，
// 且必须是 http:// 或 https:// 地址；生产环境的 LaunchAgent 两个变量都不设置，始终连飞书默认地址。
const EnvFeishuBaseURL = "LOOPBACK_FEISHU_BASE_URL"

// EnvFoloBaseURL 仅供测试：把 Folo mock 指向本地合成服务。只在同时设置 LOOPBACK_DIAG_DIR 时生效，
// 且必须是 http:// 或 https:// 地址；生产 LaunchAgent 不设置它，不访问真实 Folo。
const EnvFoloBaseURL = "LOOPBACK_FOLO_BASE_URL"

// EnvFoloReal 显式启用官方 Folo CLI 的真实只读适配器。默认不设置，生产不会自动访问真实账号。
const EnvFoloReal = "LOOPBACK_FOLO_REAL"

// EnvFoloNpx 指定官方 Folo CLI 的 npx 绝对路径；launchd 的最小 PATH 可能找不到 nvm 安装的 npx。
const EnvFoloNpx = "LOOPBACK_FOLO_NPX"

func foloRealEnabled(getenv func(string) string) bool {
	return getenv != nil && strings.TrimSpace(getenv(EnvFoloReal)) == "1"
}

func foloNpxPathFrom(getenv func(string) string) string {
	if getenv == nil {
		return ""
	}
	path := strings.TrimSpace(getenv(EnvFoloNpx))
	if path == "" || !strings.HasPrefix(path, "/") || strings.ContainsRune(path, 0) {
		return ""
	}
	return path
}

func foloBaseURLFrom(getenv func(string) string) string {
	if getenv == nil || getenv(EnvDiagDir) == "" {
		return ""
	}
	v := strings.TrimRight(strings.TrimSpace(getenv(EnvFoloBaseURL)), "/")
	if !strings.HasPrefix(v, "http://") && !strings.HasPrefix(v, "https://") {
		return ""
	}
	return v
}

// feishuBaseURLFrom 返回测试用的飞书地址覆盖（EnvFeishuBaseURL）；非测试环境或值不合法时返回空串。
func feishuBaseURLFrom(getenv func(string) string) string {
	if getenv == nil || getenv(EnvDiagDir) == "" {
		return ""
	}
	v := strings.TrimRight(strings.TrimSpace(getenv(EnvFeishuBaseURL)), "/")
	if !strings.HasPrefix(v, "http://") && !strings.HasPrefix(v, "https://") {
		return ""
	}
	return v
}

// run 是 loopbackd 的主流程（SPEC §18.1、§16 F7 F8、AM-003），返回进程退出码。ctx 结束即开始有序关闭。
func run(ctx context.Context, o options) int {
	if len(o.Args) > 0 && (o.Args[0] == "--version" || o.Args[0] == "-version") {
		fmt.Fprintln(o.Stdout, Version)
		return exitOK
	}
	boot := platform.NewJSONLogger(o.Stderr, slog.LevelInfo, nil) // 服务日志打开之前写 stderr（StandardErrorPath）
	env := config.Env{Getenv: o.Getenv, Home: o.Home, UID: o.UID}
	r := &runner{o: o, log: boot, diagDir: diagDirFrom(o.Getenv, o.UID)}

	// 第 1 步：加载配置。路径解析失败时仍尽量给出 data_dir（§14.1）。
	cfg, cfgErr := config.Load(env)
	r.cfg = cfg
	dataDir := cfg.Paths.DataDir
	if dataDir == "" {
		reason := "数据目录不可用"
		if cfgErr != nil {
			reason = cfgErr.Error()
		}
		return r.serveDiag(ctx, reason)
	}

	// 第 2 步：数据目录 0700、属于本用户（AM-003 第 1 种情况）。
	if err := ensureDataDir(dataDir, o.UID); err != nil {
		return r.serveDiag(ctx, "数据目录不可用："+err.Error(), dataDir)
	}

	// 第 3 步：单实例锁（§16 F7、D-08）。
	lockPath := filepath.Join(dataDir, config.LockFile)
	lock, acquired, err := platform.TryLock(lockPath)
	if err != nil {
		return r.serveDiag(ctx, "数据目录不可用：无法加锁："+err.Error(), lockPath)
	}
	if !acquired {
		boot.Info("已有 loopbackd 在运行", "data_dir", dataDir) // §3.6：以 0 退出，launchd 不会反复拉起
		return exitOK
	}
	defer func() {
		if err := lock.Release(); err != nil {
			r.log.Warn("释放单实例锁失败", "detail", err.Error())
		}
	}()

	// 持锁之后才打开服务日志，避免两个实例同时写、同时轮转同一个文件（§15）。
	r.openServiceLog()
	defer r.closeServiceLog()
	r.log.Info("loopbackd 启动", "version", Version, "data_dir", dataDir, "socket", cfg.Paths.Socket)

	// 第 4–6 步：配置 → 数据库（必要时备份并迁移）→ ui.token。任何一步失败都进入降级模式（§16 F8）。
	reason := ""
	var st store.Store
	switch {
	case cfgErr != nil:
		reason = configReason(cfgErr, cfg)
		r.log.Warn("配置错误，进入降级模式", "key", cfgErr.Key, "reason", cfgErr.Reason)
	default:
		dbPath := filepath.Join(dataDir, config.DatabaseFile)
		st, err = store.Open(ctx, store.Options{Path: dbPath, BackupDir: filepath.Join(dataDir, "backups")})
		if err != nil && ctx.Err() != nil {
			r.log.Info("启动期间收到退出信号")
			return exitOK
		}
		if err != nil {
			reason = storeReason(err, dbPath, filepath.Join(dataDir, "backups"))
			r.log.Error("无法打开数据库，进入降级模式", "path", dbPath, "detail", err.Error())
			st = nil
		}
	}
	instanceID := ""
	if st != nil {
		defer func() {
			// Close 会等待进行中的写事务完成（§13.1）。
			if err := st.Close(); err != nil {
				r.log.Warn("关闭数据库失败", "detail", err.Error())
			}
		}()
		_ = st.Read(ctx, func(tx store.ReadTx) error {
			instanceID, _, err = tx.Meta(store.MetaInstanceID)
			return err
		})
		if terr := ensureUIToken(cfg.Paths.UIToken, o.UID); terr != nil {
			reason = rpc.DiagReason(terr.Error(), cfg.Paths.UIToken)
			r.log.Error("ui.token 不合规，进入降级模式", "path", cfg.Paths.UIToken, "reason", terr.Reason)
		}
	}

	// 第 7 步：绑定 socket。目录校验在持锁状态下进行；回退目录不安全时改走诊断通道（AM-003 第 2 种情况）。
	sockPath := cfg.Paths.Socket
	if cfg.Paths.SocketFallback {
		if cerr := config.CheckSocketDir(filepath.Dir(sockPath), o.UID); cerr != nil {
			return r.serveDiag(ctx, cerr.Error(), sockPath)
		}
	}
	ln, err := rpc.Listen(sockPath, cfg.Paths.SocketFallback)
	if err != nil {
		// 例如同名的普通文件（§16 F7：只删除残留的 socket，别的文件不动）。正常 socket 用不了，改走诊断通道。
		r.log.Error("无法绑定 socket", "path", sockPath, "detail", err.Error())
		if errors.Is(err, rpc.ErrSocketInUse) {
			return r.serveDiag(ctx, "无法绑定 socket："+rpc.ErrSocketInUse.Error(), sockPath)
		}
		return r.serveDiag(ctx, "无法绑定 socket："+err.Error(), sockPath)
	}

	opts := rpc.Options{Config: cfg, DegradedReason: reason, Peers: platform.SystemPeerVerifier{},
		ReadUIToken: func() (string, error) { return readUIToken(cfg.Paths.UIToken) }, ServerVersion: Version,
		InstanceID: instanceID, StartedAt: time.Now()}

	// 后台任务用独立的 ctx：关闭时先停止接受连接，再停后台任务，最后关闭数据库、释放锁。
	bg, stopBG := context.WithCancel(context.WithoutCancel(ctx))
	defer stopBG()
	var wg sync.WaitGroup
	if reason == "" {
		r.wireServices(ctx, bg, &opts, st, &wg)
	} else {
		r.log.Warn("降级模式：只响应 hello 与 status", "reason", reason)
	}

	srv, err := rpc.NewServerWith(opts, rpc.ServerExtras{Logger: r.log})
	if err != nil {
		_ = ln.Close()
		stopBG()
		r.waitBackground(&wg)
		r.log.Error("无法启动服务", "detail", err.Error())
		return exitFailure
	}
	code := r.serve(ctx, srv, ln, sockPath)
	stopBG()
	r.waitBackground(&wg)
	return code
}

// runner 保存一次运行的状态。
type runner struct {
	o       options
	cfg     config.Static
	log     *slog.Logger
	logFile *platform.RotatingFile
	diagDir diagDirChoice
	// feishuSDKLog 是飞书 SDK 的脱敏日志适配器（§15），在 wireServices 注入 feishu.Options。
	feishuSDKLog *platform.SDKLogger
}

// openServiceLog 打开 <data_dir>/logs/loopbackd.log（§15：JSON Lines、脱敏、按大小轮转）。
// 打不开时继续写 stderr，不影响服务。
func (r *runner) openServiceLog() {
	level := r.cfg.LogLevel
	if _, err := platform.ParseLogLevel(level); err != nil {
		level = "info"
	}
	path := filepath.Join(platform.LogDir(r.cfg.Paths.DataDir), platform.LogFileName)
	l, f, err := platform.OpenServiceLog(platform.LogOptions{Path: path, Level: level,
		MaxSizeMB: r.cfg.LogMaxSizeMB, MaxFiles: r.cfg.LogMaxFiles})
	if err != nil {
		r.log.Error("无法打开服务日志，改写 stderr", "path", path, "detail", err.Error())
		return
	}
	r.log, r.logFile = l, f
	r.feishuSDKLog = platform.NewSDKLogger(l, "feishu")
	// core 没有自己的 logger，提交后清理等出错时用 slog.Default 记录，让它也进服务日志（AM-015）。
	slog.SetDefault(l)
	// data.clear 截断日志文件时走轮转文件自己的 Purge（§13.4、AM-015）。
	rpc.DataClearLogPurge = f.Purge
}

func (r *runner) closeServiceLog() {
	if r.logFile != nil {
		r.log.Info("loopbackd 已退出")
		_ = r.logFile.Close()
	}
}

// wireServices 构造 core 与各服务，执行启动对账，启动计时器和飞书适配器（§18.1 reconcile 之后的步骤）。
// 业务包尚未实现的步骤只记日志，不影响服务。
func (r *runner) wireServices(startup, ctx context.Context, opts *rpc.Options, st store.Store, wg *sync.WaitGroup) {
	cfg := r.cfg
	clock := core.NewSystemClock(nil)
	presence := timers.NewPresence(clock, time.Duration(cfg.AgentOfflineAfterSeconds)*time.Second)
	c := core.New(core.Deps{Store: st, Config: cfg, Clock: clock, Version: Version, Snooze: timers.SnoozeUntil,
		Presence: presence})
	pol := notify.New(c)
	pol.SetPusher(rpc.NotifyPusher(c)) // notify 事件只推给最近建立的 UI 订阅（§6.6、AM-015）
	c.Notifier = pol
	c.AddCommitListener(pol)
	arts := artifacts.New(c, cfg.Paths.DataDir)
	c.Artifacts = arts
	c.ResearchArtifacts = arts
	if foloRealEnabled(r.o.Getenv) {
		c.ResearchSource = folo.NewReal(folo.RealOptions{Core: c, NpxPath: foloNpxPathFrom(r.o.Getenv)})
	} else if baseURL := foloBaseURLFrom(r.o.Getenv); baseURL != "" {
		c.ResearchSource = folo.NewMock(folo.Options{Core: c, BaseURL: baseURL})
	}
	secrets := platform.NewSecretStore(platform.SecretOptions{Service: platform.KeychainServiceFeishu,
		FallbackDir: filepath.Join(cfg.Paths.DataDir, "secrets")})
	fs := feishu.New(feishu.Options{Core: c, Secrets: secrets, Logger: r.feishuSDKLog, BaseURL: feishuBaseURLFrom(r.o.Getenv)})
	ob := outbound.New(c, fs)
	opts.Core = c
	opts.Services = &rpc.Services{Notify: pol, Artifacts: arts, Feishu: fs, Outbound: ob}

	// §18.1 reconcile：内置来源、过期的 pending 客户端、上传对账、pending 的 Outbound → unknown。各步独立。
	steps := []struct {
		name string
		fn   func(context.Context) error
	}{
		{"sources.EnsureBuiltin", func(ctx context.Context) error {
			_, err := c.Write(ctx, func(tx store.WriteTx) error { return c.Sources.EnsureBuiltin(ctx, tx) })
			return err
		}},
		{"clients.ExpirePending", func(ctx context.Context) error {
			_, err := c.Write(ctx, func(tx store.WriteTx) error { return c.Clients.ExpirePending(ctx, tx, clock.Now()) })
			return err
		}},
		{"artifacts.Reconcile", arts.Reconcile},
		{"outbound.MarkPendingUnknown", ob.MarkPendingUnknown},
	}
	for _, s := range steps {
		if err := s.fn(startup); err != nil {
			r.log.Warn("启动对账未完成", "step", s.name, "err", err)
		}
	}
	if mock, ok := c.ResearchSource.(*folo.Mock); ok {
		if err := mock.Start(startup); err != nil {
			r.log.Warn("Folo mock 未启动", "err", err)
		}
	}
	if real, ok := c.ResearchSource.(*folo.Real); ok {
		if err := real.Start(startup); err != nil {
			r.log.Warn("Folo CLI 未启动", "err", err)
		}
	}
	if err := c.Research.Start(ctx); err != nil {
		r.log.Warn("研究同步未启动", "err", err)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-ctx.Done()
		if err := c.Research.Stop(); err != nil {
			r.log.Warn("研究同步停止失败", "err", err)
		}
	}()

	// 通知推送队列的消费方：App 在线时实时推送（§12.4、AM-021）。
	pol.SetLogger(r.log)
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := pol.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			r.log.Warn("通知推送未运行", "err", err)
		}
	}()

	tm := timers.New(c, timers.Deps{Notify: pol, Artifacts: arts, Presence: presence})
	tm.SetLogger(r.log) // 计时器日志进入服务日志（§15、AM-013）
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := tm.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			r.log.Warn("计时器未运行", "err", err)
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := fs.Start(ctx); err != nil && !errors.Is(err, context.Canceled) {
			r.log.Warn("飞书适配器未启动", "err", err)
		}
		<-ctx.Done()
		if err := fs.Stop(); err != nil {
			r.log.Warn("飞书适配器停止失败", "err", err)
		}
	}()
}

// serve 运行 socket 服务直到 ctx 结束（SIGTERM、SIGINT）。Serve 返回前已停止接受连接、关闭现有连接并等处理中的请求返回；
// 监听器关闭时 socket 文件随之删除。
func (r *runner) serve(ctx context.Context, srv rpc.Server, ln *net.UnixListener, socket string) int {
	r.log.Info("开始服务", "socket", socket)
	if r.o.Ready != nil {
		r.o.Ready(socket)
	}
	err := srv.Serve(ctx, ln)
	_ = ln.Close()
	if err != nil && !errors.Is(err, context.Canceled) {
		r.log.Error("服务异常退出", "detail", err.Error())
		return exitFailure
	}
	r.log.Info("收到退出信号，已停止接受连接")
	return exitOK
}

// waitBackground 等后台任务退出，最多 backgroundGrace。
func (r *runner) waitBackground(wg *sync.WaitGroup) {
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(backgroundGrace):
		r.log.Warn("后台任务未在时限内退出，继续关闭")
	}
}
