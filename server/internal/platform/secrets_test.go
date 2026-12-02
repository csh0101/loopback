package platform

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// AM-037（D-P21-1）：macOS 27.0.1 上 `security login-keychain -d user` 退出码 1 且无输出，
// 旧实现因此永远走 0600 文件退路。这里用假的 security 运行器覆盖：首选失败后回退成功、
// 全部失败、非法输出，以及密钥只经标准输入（十六进制）进入 security、不出现在 argv。

const p16TestKeychain = "/Users/test/Library/Keychains/login.keychain-db"

// fakeSecurityCall 是一次 /usr/bin/security 调用：input 是送进 `-i` 的标准输入，args 是命令行。
type fakeSecurityCall struct {
	input string
	args  []string
}

// fakeSecurity 记录每次调用并模拟一个钥匙串：以 (service, account, keychain) 为键保存
// `-X` 十六进制写入的值，供 `find-generic-password -w` 读回。
type fakeSecurity struct {
	mu         sync.Mutex
	calls      []fakeSecurityCall
	items      map[string]string
	locator    func(args []string) ([]byte, error) // 定位命令的应答；nil 表示像本机一样失败
	deadlines  []bool
	onFallback []string
}

func (f *fakeSecurity) key(service, account, keychain string) string {
	return service + "\x00" + account + "\x00" + keychain
}

func (f *fakeSecurity) run(ctx context.Context, input string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, hasDeadline := ctx.Deadline()
	f.deadlines = append(f.deadlines, hasDeadline)
	f.calls = append(f.calls, fakeSecurityCall{input: input, args: append([]string(nil), args...)})
	switch args[0] {
	case "login-keychain", "default-keychain":
		if f.locator != nil {
			return f.locator(args)
		}
		return nil, ErrSecretUnavailable
	case "-i":
		return f.interactive(input)
	case "find-generic-password":
		// find-generic-password -s <service> -a <account> -w <keychain>
		if value, ok := f.items[f.key(args[2], args[4], args[6])]; ok {
			return []byte(value + "\n"), nil
		}
		return nil, ErrSecretNotFound
	case "delete-generic-password":
		// delete-generic-password -s <service> -a <account> <keychain>
		delete(f.items, f.key(args[2], args[4], args[5]))
		return nil, nil
	}
	return nil, ErrSecretUnavailable
}

// interactive 解析 `security -i` 的一行输入：add-generic-password -U -a <account> -s <service> -X <hex> "<keychain>"。
func (f *fakeSecurity) interactive(input string) ([]byte, error) {
	line := strings.TrimSpace(input)
	if !strings.HasPrefix(line, "add-generic-password -U ") {
		return nil, ErrSecretUnavailable
	}
	fields := strings.Fields(line)
	if len(fields) != 9 || fields[0] != "add-generic-password" || fields[6] != "-X" {
		return nil, ErrSecretUnavailable
	}
	value, err := hex.DecodeString(fields[7])
	if err != nil {
		return nil, ErrSecretUnavailable
	}
	if f.items == nil {
		f.items = map[string]string{}
	}
	f.items[f.key(fields[5], fields[3], strings.Trim(fields[8], `"`))] = string(value)
	return nil, nil
}

func (f *fakeSecurity) callCount(prefix ...string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if len(c.args) >= len(prefix) && strings.Join(c.args[:len(prefix)], " ") == strings.Join(prefix, " ") {
			n++
		}
	}
	return n
}

func (f *fakeSecurity) secretInArgs(secret string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if strings.Contains(strings.Join(c.args, " "), secret) {
			return true
		}
	}
	return false
}

func newFakeSecrets(f *fakeSecurity, dir string) *p16Secrets {
	opts := SecretOptions{Service: KeychainServiceFeishu, FallbackDir: dir, OnFallback: func(reason string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.onFallback = append(f.onFallback, reason)
	}}
	return &p16Secrets{opts: opts, run: f.run}
}

// macOS 27 的真实行为：`login-keychain -d user` 失败，`login-keychain`（无参数）返回路径。
func mac27Locator(invalid ...[]byte) func([]string) ([]byte, error) {
	return func(args []string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "login-keychain -d user":
			if len(invalid) > 0 {
				return invalid[0], nil
			}
			return nil, ErrSecretUnavailable
		case "login-keychain":
			if len(invalid) > 1 {
				return invalid[1], nil
			}
			return []byte("    \"" + p16TestKeychain + "\"\n"), nil
		default:
			if len(invalid) > 2 {
				return invalid[2], nil
			}
			return []byte("\"" + p16TestKeychain + "\"\n"), nil
		}
	}
}

func TestP16LoginKeychainFallsBackWhenDomainQueryFails(t *testing.T) {
	f := &fakeSecurity{locator: mac27Locator()}
	s := newFakeSecrets(f, filepath.Join(t.TempDir(), "secrets"))
	name, err := s.p16LoginKeychain(context.Background())
	if err != nil || name != p16TestKeychain {
		t.Fatalf("login keychain: %q %v", name, err)
	}
	if f.callCount("login-keychain", "-d", "user") != 1 || f.callCount("login-keychain") != 2 {
		t.Fatalf("locator calls: %+v", f.calls)
	}
	for i, has := range f.deadlines {
		if !has {
			t.Fatalf("call %d ran without a deadline", i)
		}
	}
	// 只有第二条命令（无参数）成功时不再尝试 default-keychain。
	if f.callCount("default-keychain") != 0 {
		t.Fatalf("default-keychain must not run after login-keychain succeeded: %+v", f.calls)
	}
}

func TestP16LoginKeychainTriesEveryLocator(t *testing.T) {
	f := &fakeSecurity{locator: func(args []string) ([]byte, error) {
		if strings.Join(args, " ") == "default-keychain -d user" {
			return []byte("\"" + p16TestKeychain + "\"\n"), nil
		}
		return nil, ErrSecretUnavailable
	}}
	s := newFakeSecrets(f, filepath.Join(t.TempDir(), "secrets"))
	if name, err := s.p16LoginKeychain(context.Background()); err != nil || name != p16TestKeychain {
		t.Fatalf("default-keychain fallback: %q %v", name, err)
	}
	if f.callCount("default-keychain", "-d", "user") != 1 {
		t.Fatalf("calls: %+v", f.calls)
	}
}

func TestP16LoginKeychainRejectsInvalidOutput(t *testing.T) {
	cases := map[string][][]byte{
		"relative path": {[]byte("login.keychain-db\n"), []byte("relative/path\n"), []byte("./x\n")},
		"two lines":     {[]byte("\"/a\"\n\"/b\"\n"), []byte("/a\n/b\n"), []byte("/a\r\n/b")},
		"control char":  {[]byte("\"/a\x00b\"\n"), []byte("/a\x00b\n"), []byte("/a\x00b")},
		"garbage":       {[]byte("security: unknown error\n"), []byte("\"\"\n"), []byte("\n")},
	}
	for name, outputs := range cases {
		t.Run(name, func(t *testing.T) {
			f := &fakeSecurity{locator: mac27Locator(outputs...)}
			s := newFakeSecrets(f, filepath.Join(t.TempDir(), "secrets"))
			if got, err := s.p16LoginKeychain(context.Background()); !errors.Is(err, ErrSecretUnavailable) || got != "" {
				t.Fatalf("invalid output accepted: %q %v", got, err)
			}
			if len(f.calls) != 3 {
				t.Fatalf("expected all three locators to run: %+v", f.calls)
			}
		})
	}
	t.Run("first invalid then valid", func(t *testing.T) {
		f := &fakeSecurity{locator: mac27Locator([]byte("relative\n"))}
		s := newFakeSecrets(f, filepath.Join(t.TempDir(), "secrets"))
		if got, err := s.p16LoginKeychain(context.Background()); err != nil || got != p16TestKeychain {
			t.Fatalf("valid fallback not used: %q %v", got, err)
		}
	})
}

func TestP16SecretsUseKeychainWhenLocated(t *testing.T) {
	const secret = "fixture-secret-argv-free"
	f := &fakeSecurity{locator: mac27Locator()}
	s := newFakeSecrets(f, filepath.Join(t.TempDir(), "secrets"))
	ctx := context.Background()
	if err := s.Set(ctx, "app_secret", secret); err != nil {
		t.Fatal(err)
	}
	var written string
	for _, c := range f.calls {
		if len(c.args) == 1 && c.args[0] == "-i" {
			written = c.input
		}
	}
	if f.callCount("-i") != 1 || !strings.Contains(written, "-X "+hex.EncodeToString([]byte(secret))+" \""+p16TestKeychain+"\"") {
		t.Fatalf("keychain write must go through -i stdin with the located path: %q", written)
	}
	if f.secretInArgs(secret) {
		t.Fatal("secret leaked into security argv")
	}
	if _, statErr := os.Stat(filepath.Join(s.opts.FallbackDir, "feishu.json")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("fallback file written although the keychain was located: %v", statErr)
	}
	got, err := s.Get(ctx, "app_secret")
	if err != nil || got != secret {
		t.Fatalf("get: %q %v", got, err)
	}
	if s.UsesFallback("app_secret") || len(f.onFallback) != 0 {
		t.Fatalf("fallback reported: uses=%v reasons=%v", s.UsesFallback("app_secret"), f.onFallback)
	}
	if err := s.Delete(ctx, "app_secret"); err != nil {
		t.Fatal(err)
	}
	if f.callCount("delete-generic-password", "-s", KeychainServiceFeishu, "-a", "app_secret", p16TestKeychain) != 1 {
		t.Fatalf("delete must target the located keychain: %+v", f.calls)
	}
	if _, err := s.Get(ctx, "app_secret"); !errors.Is(err, ErrSecretNotFound) {
		t.Fatalf("get after delete: %v", err)
	}
}

func TestP16SecretsFallBackToFilesWhenNoKeychain(t *testing.T) {
	const secret = "fixture-secret-file-fallback"
	f := &fakeSecurity{} // 定位命令全部失败，像 macOS 27.0.1 上的旧行为
	dir := filepath.Join(t.TempDir(), "secrets")
	s := newFakeSecrets(f, dir)
	ctx := context.Background()
	if err := s.Set(ctx, "app_secret", secret); err != nil {
		t.Fatal(err)
	}
	if f.callCount("-i") != 0 || f.secretInArgs(secret) {
		t.Fatalf("no keychain write expected, argv must stay secret-free: %+v", f.calls)
	}
	if !s.UsesFallback("app_secret") || len(f.onFallback) != 1 {
		t.Fatalf("fallback not reported: uses=%v reasons=%v", s.UsesFallback("app_secret"), f.onFallback)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("fallback dir mode: %v %v", info, err)
	}
	file := filepath.Join(dir, "feishu.json")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if info, err = os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("fallback file mode: %v %v", info, err)
	}
	var values map[string]string
	if json.Unmarshal(data, &values) != nil || values["app_secret"] != secret {
		t.Fatal("fallback file content")
	}
	if got, err := s.Get(ctx, "app_secret"); err != nil || got != secret {
		t.Fatalf("get from fallback: %q %v", got, err)
	}
	// 钥匙串恢复可用后，下一次保存写进钥匙串并删除文件里的值。
	f.locator = mac27Locator()
	if err := s.Set(ctx, "app_secret", secret+"-2"); err != nil {
		t.Fatal(err)
	}
	if s.UsesFallback("app_secret") {
		t.Fatal("fallback still in use after a keychain write")
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fallback file should be removed: %v", err)
	}
	if got, err := s.Get(ctx, "app_secret"); err != nil || got != secret+"-2" {
		t.Fatalf("get from keychain: %q %v", got, err)
	}
}

// TestP16LoginKeychainRealReadOnly 用真实 /usr/bin/security 只读执行三条定位命令（不写钥匙串），
// 默认跳过；设置 LOOPBACK_SECURITY_REAL=1 时运行并记录本机的实际行为。
func TestP16LoginKeychainRealReadOnly(t *testing.T) {
	if os.Getenv("LOOPBACK_SECURITY_REAL") == "" {
		t.Skip("set LOOPBACK_SECURITY_REAL=1 to run the real read-only security commands")
	}
	for _, args := range p16LoginKeychainLocators {
		out, err := p16Security(context.Background(), "", args...)
		t.Logf("security %s => %q, %v", strings.Join(args, " "), strings.TrimSpace(string(out)), err)
	}
	s := &p16Secrets{opts: SecretOptions{Service: KeychainServiceFeishu}, run: p16Security}
	name, err := s.p16LoginKeychain(context.Background())
	t.Logf("p16LoginKeychain => %q, %v", name, err)
	if err == nil && !filepath.IsAbs(name) {
		t.Fatalf("non-absolute keychain path: %q", name)
	}
}
