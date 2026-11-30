package main

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/csh0101/loopback/server/internal/config"
)

// keyUIToken 是 ui.token 的配置键（§14.1 paths.ui_token）。
const keyUIToken = "paths.ui_token"

// uiTokenBytes 是 ui.token 的随机字节数（§6.3、§17.2：CSPRNG，base64url 无填充）。
const uiTokenBytes = 32

// uiTokenMaxBytes 是读取 ui.token 的上限，防止读入异常大的文件。
const uiTokenMaxBytes = 4096

// ensureUIToken 确保 paths.ui_token 存在且合规（§6.3、§17.2、§18.1 ensure_ui_token）：
//   - 不存在：生成 32 字节随机 token，先写临时文件（0600）并 fsync，再用 link 原子发布，不会留下半个文件；
//   - 已存在：必须是普通文件、不是符号链接、属于本用户、权限恰好 0600，否则返回配置错误（不修正、不覆盖）；
//   - 已存在但内容为空（例如上次写入中途掉电）：重新生成并原子替换。
//
// 调用方持有单实例锁。
func ensureUIToken(path string, uid int) *config.ConfigError {
	bad := func(reason string) *config.ConfigError { return &config.ConfigError{Key: keyUIToken, Reason: reason} }
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := publishUIToken(path, false); err != nil {
			return bad("无法创建：" + unwrapPath(err).Error())
		}
		return nil
	case err != nil:
		return bad("无法访问：" + unwrapPath(err).Error())
	}
	if reason := tokenFileProblem(fi, uid); reason != "" {
		return bad(reason)
	}
	if fi.Size() == 0 {
		if err := publishUIToken(path, true); err != nil {
			return bad("内容为空且无法重新生成：" + unwrapPath(err).Error())
		}
	}
	return nil
}

func tokenFileProblem(fi os.FileInfo, uid int) string {
	mode := fi.Mode()
	if mode&fs.ModeSymlink != 0 {
		return "是符号链接"
	}
	if !mode.IsRegular() {
		return "不是普通文件"
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return "无法读取属主"
	}
	if int64(st.Uid) != int64(uid) {
		return fmt.Sprintf("属主是 uid %d，不是当前用户 %d", st.Uid, uid)
	}
	if perm := mode & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky); perm != 0o600 {
		return "权限是 " + strconv.FormatUint(uint64(mode.Perm()), 8) + "，必须是 600"
	}
	if fi.Size() > uiTokenMaxBytes {
		return "文件过大"
	}
	return ""
}

// publishUIToken 生成新 token 并原子发布到 path。replace=false 时用 link（目标已存在则失败），
// replace=true 时用 rename 替换。
func publishUIToken(path string, replace bool) error {
	b := make([]byte, uiTokenBytes)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return err
	}
	tok := base64.RawURLEncoding.EncodeToString(b)
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".ui.token.tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	// CreateTemp 已是 0600；再显式设一次，不依赖实现细节。
	err = tmp.Chmod(0o600)
	if err == nil {
		_, err = tmp.WriteString(tok)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if replace {
		err = os.Rename(tmpName, path)
	} else {
		err = os.Link(tmpName, path)
	}
	if err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// readUIToken 读取 ui.token 的当前内容（§6.3 UI 身份第 1 条，F17 文件可能被重新生成）。不跟随符号链接，最多读 4 KiB。
func readUIToken(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if reason := tokenFileProblem(fi, os.Getuid()); reason != "" {
		return "", fmt.Errorf("%s：%s", keyUIToken, reason)
	}
	b, err := io.ReadAll(io.LimitReader(f, uiTokenMaxBytes+1))
	if len(b) == 0 || len(b) > uiTokenMaxBytes {
		return "", errors.New("ui.token 长度无效")
	}
	return string(b), err
}
