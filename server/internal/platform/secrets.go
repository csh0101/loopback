package platform

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

func init() {
	newSecretStore = func(opts SecretOptions) SecretStore {
		if opts.Service == "" {
			opts.Service = KeychainServiceFeishu
		}
		return &p16Secrets{opts: opts, run: p16Security}
	}
}

type p16Secrets struct {
	opts SecretOptions
	mu   sync.Mutex
	run  func(context.Context, string, ...string) ([]byte, error)
}

var p16SecretName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func p16Security(ctx context.Context, input string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, SecurityTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/security", args...)
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	output, err := cmd.Output()
	if err == nil {
		return output, nil
	}
	var exit *exec.ExitError
	// errSecItemNotFound (-25300) is truncated to 44 by the process exit status.
	if errors.As(err, &exit) && exit.ExitCode() == 44 {
		return nil, ErrSecretNotFound
	}
	return nil, ErrSecretUnavailable
}

// p16LoginKeychainLocators 是定位登录钥匙串的命令，按顺序尝试。macOS 27.0.1 上
// `login-keychain -d user` 退出码 1 且没有输出（其余 -d 域同样失败），而 `login-keychain`
// 不带参数和 `default-keychain -d user` 都正常返回带引号的绝对路径（AM-037）。命令行里没有秘密。
var p16LoginKeychainLocators = [][]string{
	{"login-keychain", "-d", "user"},
	{"login-keychain"},
	{"default-keychain", "-d", "user"},
}

// p16LoginKeychain 返回登录钥匙串的绝对路径。所有尝试共用一次 SecurityTimeout 预算；
// 输出必须是单个合法绝对路径且不含控制字符（多行、相对路径、乱码都视为失败），
// 全部失败时返回 ErrSecretUnavailable，由调用方改走文件退路。
func (s *p16Secrets) p16LoginKeychain(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, SecurityTimeout)
	defer cancel()
	for _, args := range p16LoginKeychainLocators {
		result, err := s.run(ctx, "", args...)
		if err != nil {
			continue
		}
		name := strings.Trim(strings.TrimSpace(string(result)), `"`)
		if filepath.IsAbs(name) && !strings.ContainsAny(name, "\r\n\x00") {
			return name, nil
		}
	}
	return "", ErrSecretUnavailable
}

func (s *p16Secrets) p16GetKeychain(ctx context.Context, account, keychain string) (string, error) {
	out, err := s.run(ctx, "", "find-generic-password", "-s", s.opts.Service, "-a", account, "-w", keychain)
	if err != nil {
		return "", err
	}
	value := strings.TrimSuffix(string(out), "\n")
	if value == "" {
		return "", ErrSecretUnavailable
	}
	return value, nil
}

func (s *p16Secrets) Get(ctx context.Context, account string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !p16SecretName.MatchString(account) || !p16SecretName.MatchString(s.opts.Service) || ctx.Err() != nil {
		return "", ErrSecretUnavailable
	}
	values, err := s.p16ReadFallback()
	if err != nil {
		return "", err
	}
	// A successful fallback write supersedes an older keychain value that could
	// not be updated. Keep using it until a successful keychain update removes it.
	if value, ok := values[account]; ok {
		return value, nil
	}
	keychain, err := s.p16LoginKeychain(ctx)
	if err != nil {
		return "", err
	}
	return s.p16GetKeychain(ctx, account, keychain)
}

func (s *p16Secrets) Set(ctx context.Context, account, value string) error {
	s.mu.Lock()
	if !p16SecretName.MatchString(account) || !p16SecretName.MatchString(s.opts.Service) || value == "" || len(value) > 4096 || strings.ContainsAny(value, "\r\n\x00") || ctx.Err() != nil {
		s.mu.Unlock()
		return ErrSecretUnavailable
	}
	values, err := s.p16ReadFallback()
	if err != nil {
		s.mu.Unlock()
		return err
	}
	keychain, err := s.p16LoginKeychain(ctx)
	if err == nil {
		// Send the hex representation on stdin, so the credential never appears
		// in the process arguments. Verify the resulting item because interactive
		// security exits independently of the command's status.
		quoted := `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(keychain) + `"`
		input := "add-generic-password -U -a " + account + " -s " + s.opts.Service + " -X " + hex.EncodeToString([]byte(value)) + " " + quoted + "\n"
		_, err = s.run(ctx, input, "-i")
		if err == nil {
			var readBack string
			readBack, err = s.p16GetKeychain(ctx, account, keychain)
			if readBack != value {
				err = ErrSecretUnavailable
			}
		}
	}
	fallback := err != nil
	if ctx.Err() != nil {
		s.mu.Unlock()
		return ErrSecretUnavailable
	}
	if fallback {
		values[account] = value
		err = s.p16WriteFallback(values)
	} else if _, ok := values[account]; ok {
		delete(values, account)
		err = s.p16WriteFallback(values)
	}
	s.mu.Unlock()
	if err == nil && fallback && s.opts.OnFallback != nil {
		s.opts.OnFallback("飞书密钥已保存到受限的本机文件")
	}
	return err
}

func (s *p16Secrets) Delete(ctx context.Context, account string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !p16SecretName.MatchString(account) || !p16SecretName.MatchString(s.opts.Service) || ctx.Err() != nil {
		return ErrSecretUnavailable
	}
	values, err := s.p16ReadFallback()
	if err != nil {
		return err
	}
	keychain, err := s.p16LoginKeychain(ctx)
	if err == nil {
		_, err = s.run(ctx, "", "delete-generic-password", "-s", s.opts.Service, "-a", account, keychain)
	}
	if err != nil && !errors.Is(err, ErrSecretNotFound) {
		return ErrSecretUnavailable
	}
	if _, ok := values[account]; ok {
		delete(values, account)
		return s.p16WriteFallback(values)
	}
	return nil
}

func (s *p16Secrets) p16OpenDir(create bool) (*os.File, error) {
	dir := s.opts.FallbackDir
	if dir == "" {
		return nil, os.ErrNotExist
	}
	if create {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, ErrSecretUnavailable
		}
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, os.ErrNotExist
	}
	if err != nil {
		return nil, ErrSecretUnavailable
	}
	var stat unix.Stat_t
	if unix.Fstat(fd, &stat) != nil || stat.Mode&07777 != 0700 || stat.Uid != uint32(os.Geteuid()) {
		_ = unix.Close(fd)
		return nil, ErrSecretUnavailable
	}
	return os.NewFile(uintptr(fd), dir), nil
}

func (s *p16Secrets) p16ReadFallback() (map[string]string, error) {
	values := make(map[string]string)
	dir, err := s.p16OpenDir(false)
	if errors.Is(err, os.ErrNotExist) {
		return values, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	fd, err := unix.Openat(int(dir.Fd()), "feishu.json", unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return values, nil
	}
	if err != nil {
		return nil, ErrSecretUnavailable
	}
	file := os.NewFile(uintptr(fd), "feishu.json")
	defer file.Close()
	var stat unix.Stat_t
	if unix.Fstat(fd, &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&07777 != 0600 || stat.Nlink != 1 || stat.Uid != uint32(os.Geteuid()) {
		return nil, ErrSecretUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(file, 65537))
	if err != nil || len(data) > 65536 || json.Unmarshal(data, &values) != nil || values == nil {
		return nil, ErrSecretUnavailable
	}
	return values, nil
}

func (s *p16Secrets) p16WriteFallback(values map[string]string) error {
	dir, err := s.p16OpenDir(len(values) > 0)
	if err != nil {
		return ErrSecretUnavailable
	}
	defer dir.Close()
	fd := int(dir.Fd())
	if len(values) == 0 {
		if err := unix.Unlinkat(fd, "feishu.json", 0); err != nil && !errors.Is(err, unix.ENOENT) {
			return ErrSecretUnavailable
		}
		return nil
	}
	tmp, err := os.CreateTemp(s.opts.FallbackDir, ".feishu-")
	if err != nil {
		return ErrSecretUnavailable
	}
	name := filepath.Base(tmp.Name())
	defer unix.Unlinkat(fd, name, 0)
	writeErr := json.NewEncoder(tmp).Encode(values)
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	if errors.Join(writeErr, syncErr, closeErr) != nil || unix.Renameat(fd, name, fd, "feishu.json") != nil {
		return ErrSecretUnavailable
	}
	return nil
}

// UsesFallback reports which storage supplies this account without reading Keychain.
func (s *p16Secrets) UsesFallback(account string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	values, err := s.p16ReadFallback()
	return err == nil && values[account] != ""
}
