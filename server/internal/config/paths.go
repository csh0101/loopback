package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// 路径相关配置键（SPEC §14.1）。ConfigError.Key 取这些值。
const (
	KeyDataDir   = "paths.data_dir"
	KeySocket    = "paths.socket"
	KeyConfigDir = "paths.config_dir"
)

// FallbackSocketName 是回退目录里的 socket 文件名（SPEC §14.1）。
const FallbackSocketName = "s.sock"

// fallbackRoot 是回退 socket 目录的父目录（§14.1 规定为 /tmp）。只有本包测试会替换它，以免在真实 /tmp 下建目录。
var fallbackRoot = "/tmp"

// FallbackSocketDir 返回 data_dir 对应的回退 socket 目录：/tmp/loopback-<uid>-<hex8(sha256(data_dir))>（SPEC §14.1）。
// dataDir 应是 ResolvePaths 解析出的（已 Clean 的绝对路径）；哈希按其 UTF-8 字节计算，不做 Unicode 规范化。
func FallbackSocketDir(dataDir string, uid int) string {
	sum := sha256.Sum256([]byte(dataDir))
	return fallbackRoot + "/loopback-" + strconv.Itoa(uid) + "-" + hex.EncodeToString(sum[:4])
}

// getenv 读取环境变量；Getenv 为 nil 时视为全部未设置，空串等同未设置（§14.1）。
func (env Env) getenv(key string) string {
	if env.Getenv == nil {
		return ""
	}
	return env.Getenv(key)
}

// resolvePaths 实现 ResolvePaths（§14.1）。三个路径各自独立解析，按 data_dir、config_dir、socket 的顺序返回第一个错误；
// 出错时 Paths 仍包含所有能确定的路径，供降级模式使用（§16 F8）：显式 socket 不合法时，Socket 填按 data_dir 推导的
// 默认值（必要时回退），这样降级的服务仍有可绑定的地址，报告 status。
func resolvePaths(env Env) (Paths, *ConfigError) {
	var p Paths
	var first *ConfigError
	fail := func(e *ConfigError) {
		if first == nil {
			first = e
		}
	}
	homeOK := env.Home != "" && filepath.IsAbs(env.Home)

	// paths.data_dir：LOOPBACK_DATA_DIR > ~/Library/Application Support/Loopback。
	if v := env.getenv(EnvDataDir); v != "" {
		if filepath.IsAbs(v) {
			p.DataDir = filepath.Clean(v)
		} else {
			fail(&ConfigError{Key: KeyDataDir, Reason: "必须是绝对路径（来自 " + EnvDataDir + "）"})
		}
	} else if homeOK {
		p.DataDir = filepath.Join(env.Home, DefaultDataDirRel)
	} else {
		fail(&ConfigError{Key: KeyDataDir, Reason: "无法确定用户主目录，请设置 " + EnvDataDir})
	}
	if p.DataDir != "" {
		p.UIToken = filepath.Join(p.DataDir, UITokenFile)
	}

	// paths.config_dir：LOOPBACK_CONFIG_DIR > ~/.config/loopback。
	if v := env.getenv(EnvConfigDir); v != "" {
		if filepath.IsAbs(v) {
			p.ConfigDir = filepath.Clean(v)
		} else {
			fail(&ConfigError{Key: KeyConfigDir, Reason: "必须是绝对路径（来自 " + EnvConfigDir + "）"})
		}
	} else if homeOK {
		p.ConfigDir = filepath.Join(env.Home, DefaultConfigDirRel)
	} else {
		fail(&ConfigError{Key: KeyConfigDir, Reason: "无法确定用户主目录，请设置 " + EnvConfigDir})
	}

	// paths.socket：LOOPBACK_SOCKET（超长是配置错误）> <data_dir>/run/loopbackd.sock（超长时回退）。
	explicitOK := false
	if v := env.getenv(EnvSocket); v != "" {
		s := filepath.Clean(v)
		switch {
		case !filepath.IsAbs(v):
			fail(&ConfigError{Key: KeySocket, Reason: "必须是绝对路径（来自 " + EnvSocket + "）"})
		case len(s) > SocketMaxBytes:
			fail(&ConfigError{Key: KeySocket, Reason: "路径长度 " + strconv.Itoa(len(s)) +
				" 字节，超过上限 " + strconv.Itoa(SocketMaxBytes) + " 字节（来自 " + EnvSocket + "）"})
		default:
			p.Socket = s
			explicitOK = true
		}
	}
	if !explicitOK && p.DataDir != "" {
		s := filepath.Join(p.DataDir, SocketRel)
		if len(s) > SocketMaxBytes {
			s = filepath.Join(FallbackSocketDir(p.DataDir, env.UID), FallbackSocketName)
			p.SocketFallback = true
		}
		p.Socket = s
	}
	return p, first
}

// checkSocketDir 用 lstat 校验回退目录（§14.1、P-12）。create=true 时目录不存在就以 0700 创建；
// create=false 时不存在视为合法（只读检查，留给绑定 socket 时创建）。
func checkSocketDir(dir string, uid int, create bool) *ConfigError {
	if dir == "" || !filepath.IsAbs(dir) {
		return &ConfigError{Key: KeySocket, Reason: "回退目录必须是绝对路径：" + dir}
	}
	if filepath.Clean(dir) != dir {
		return &ConfigError{Key: KeySocket, Reason: "回退目录必须是规范的绝对路径：" + dir}
	}
	fi, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if !create {
			return nil
		}
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return &ConfigError{Key: KeySocket, Reason: "无法创建回退目录 " + dir + "：" + err.Error()}
		} else if err == nil {
			// Mkdir 受 umask 影响；目录是本进程刚建的，补齐为 0700 后再统一走 lstat 校验。
			// 用 O_NOFOLLOW 打开后 fchmod，避免目录在 Mkdir 之后被换成符号链接时去改链接目标的权限。
			if err := fchmodNoFollow(dir, 0o700); err != nil {
				return &ConfigError{Key: KeySocket, Reason: "无法设置回退目录权限 " + dir + "：" + err.Error()}
			}
		}
		fi, err = os.Lstat(dir)
	}
	if err != nil {
		return &ConfigError{Key: KeySocket, Reason: "无法检查回退目录 " + dir + "：" + err.Error()}
	}
	mode := fi.Mode()
	if mode&fs.ModeSymlink != 0 {
		return &ConfigError{Key: KeySocket, Reason: "回退目录 " + dir + " 是符号链接"}
	}
	if !mode.IsDir() {
		return &ConfigError{Key: KeySocket, Reason: "回退目录 " + dir + " 不是目录"}
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return &ConfigError{Key: KeySocket, Reason: "无法读取回退目录 " + dir + " 的属主"}
	}
	if uid < 0 || int64(st.Uid) != int64(uid) {
		return &ConfigError{Key: KeySocket, Reason: "回退目录 " + dir + " 的属主是 uid " +
			strconv.FormatUint(uint64(st.Uid), 10) + "，不是当前用户 " + strconv.Itoa(uid)}
	}
	if perm := mode & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky); perm != 0o700 {
		return &ConfigError{Key: KeySocket, Reason: "回退目录 " + dir + " 的权限是 " +
			strconv.FormatUint(uint64(mode.Perm()), 8) + "，必须是 700"}
	}
	return nil
}

func fchmodNoFollow(dir string, mode os.FileMode) error {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	cerr := f.Chmod(mode)
	if err := f.Close(); cerr == nil {
		cerr = err
	}
	return cerr
}
