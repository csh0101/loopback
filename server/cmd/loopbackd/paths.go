package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/rpc"
	"github.com/csh0101/loopback/server/internal/store"
)

// EnvDiagDir 覆盖诊断目录（AM-003 默认为 /tmp/loopback-<uid>-diag）。只供测试使用，让端到端测试不碰真实的诊断目录；
// 值必须是规范的绝对路径，否则按诊断目录不安全处理（以 78 退出）。
const EnvDiagDir = "LOOPBACK_DIAG_DIR"

// diagDirChoice 是诊断目录及其来源。
type diagDirChoice struct {
	Dir string
	Err error // EnvDiagDir 的值不合法
}

// diagDirFrom 返回诊断目录（AM-003）：EnvDiagDir（仅测试）> /tmp/loopback-<uid>-diag。
func diagDirFrom(getenv func(string) string, uid int) diagDirChoice {
	if getenv != nil {
		if v := getenv(EnvDiagDir); v != "" {
			if !filepath.IsAbs(v) || filepath.Clean(v) != v {
				return diagDirChoice{Dir: v, Err: fmt.Errorf("%s 必须是规范的绝对路径：%q", EnvDiagDir, v)}
			}
			return diagDirChoice{Dir: v}
		}
	}
	return diagDirChoice{Dir: rpc.DiagDir(uid)}
}

// ensureDataDir 确保数据目录可用（§14.1、§18.1、AM-003）：不存在时以 0700 创建；存在时必须是目录、属于本用户、
// 权限恰好 0700。不合规时不做修正，返回原因，调用方改走诊断通道。
func ensureDataDir(dir string, uid int) error {
	created := false
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
			return fmt.Errorf("无法创建：%v", unwrapPath(err))
		}
		err := os.Mkdir(dir, 0o700)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("无法创建：%v", unwrapPath(err))
		}
		created = err == nil
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("无法访问：%v", unwrapPath(err))
	}
	if !fi.IsDir() {
		return errors.New("不是目录")
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("无法读取属主")
	}
	if int64(st.Uid) != int64(uid) {
		return fmt.Errorf("属主是 uid %d，不是当前用户 %d", st.Uid, uid)
	}
	perm := fi.Mode() & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky)
	if perm != 0o700 {
		if created {
			// 刚由本进程创建，只是受了 umask 影响：补齐为 0700。
			if err := os.Chmod(dir, 0o700); err != nil {
				return fmt.Errorf("无法设置权限：%v", unwrapPath(err))
			}
			return nil
		}
		return fmt.Errorf("权限是 %s，必须是 700", strconv.FormatUint(uint64(fi.Mode().Perm()), 8))
	}
	return nil
}

func unwrapPath(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// configReason 组出配置错误的降级原因（§14.1：哪个键、什么原因）。config.toml 里的键另附文件路径。
func configReason(cerr *config.ConfigError, cfg config.Static) string {
	switch cerr.Key {
	case config.KeyDataDir, config.KeySocket, config.KeyConfigDir:
		return cerr.Error()
	}
	return rpc.DiagReason(cerr.Error(), filepath.Join(cfg.Paths.DataDir, config.ConfigFile))
}

// storeReason 把打开数据库的错误转成 status.degraded_reason（§16 F8、§13.2、AM-006 P01-2），附相关路径。
// 详细错误只进服务日志。
func storeReason(err error, dbPath, backupDir string) string {
	switch {
	case errors.Is(err, store.ErrFull):
		return rpc.DiagReason("磁盘空间不足，回环暂时无法打开数据文件", dbPath)
	case errors.Is(err, store.ErrTooNew):
		return rpc.DiagReason("数据由更新版本的回环创建，请升级", dbPath)
	case errors.Is(err, store.ErrMigration):
		return rpc.DiagReason("迁移失败，数据文件未改动，请检查备份目录", dbPath, backupDir)
	case errors.Is(err, store.ErrUnavailable):
		return rpc.DiagReason("无法访问数据目录", dbPath)
	default:
		return rpc.DiagReason("数据文件无法打开", dbPath)
	}
}
