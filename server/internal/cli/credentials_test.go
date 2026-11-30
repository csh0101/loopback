package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
)

// TestC06_CredentialsFile 覆盖 §19.9 C-06 的前半部分：凭据文件权限 0600、按实例与名字存储、
// 写临时文件后原子替换。
func TestC06_CredentialsFile(t *testing.T) {
	configDir := t.TempDir()
	cred := protocol.Credential{Kind: protocol.ClientAgent, Token: "tok_a", ClientID: "cli_a", CredentialGen: 1}
	if err := SaveCredential(configDir, "inst_a", "cindy", cred); err != nil {
		t.Fatalf("SaveCredential: %v", err)
	}
	second := protocol.Credential{Kind: protocol.ClientSource, Token: "tok_b", ClientID: "cli_b", CredentialGen: 2}
	if err := SaveCredential(configDir, "inst_a", "ci-bot", second); err != nil {
		t.Fatalf("SaveCredential: %v", err)
	}

	path := filepath.Join(configDir, protocol.CredentialsFileName)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("凭据文件权限 = %04o，期望 0600", got)
	}

	file, err := LoadCredentials(configDir)
	if err != nil {
		t.Fatalf("LoadCredentials: %v", err)
	}
	if file.Version != protocol.CredentialsFileVersion {
		t.Fatalf("version = %d，期望 %d", file.Version, protocol.CredentialsFileVersion)
	}
	byName := file.Instances["inst_a"]
	if byName["cindy"] != cred || byName["ci-bot"] != second {
		t.Fatalf("读回的凭据与写入不一致：%+v", byName)
	}

	// 文件内容符合冻结格式（SPEC §7.1、金样例 testdata/protocol/cli/credentials.json）。
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var raw struct {
		Version   int                                          `json:"version"`
		Instances map[string]map[string]map[string]interface{} `json:"instances"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("凭据文件不是合法 JSON：%v", err)
	}
	entry := raw.Instances["inst_a"]["cindy"]
	if entry["token"] != "tok_a" || entry["client_id"] != "cli_a" || entry["kind"] != "agent" {
		t.Fatalf("凭据条目 = %+v", entry)
	}

	// 不存在的文件返回空结构。
	empty, err := LoadCredentials(t.TempDir())
	if err != nil {
		t.Fatalf("LoadCredentials(空目录): %v", err)
	}
	if len(empty.Instances) != 0 {
		t.Fatalf("空目录应返回空凭据，实际 %+v", empty.Instances)
	}
}

// TestC06_ConcurrentProcesses 覆盖 §19.9 C-06：两个进程同时注册不同的名字，两条凭据都在。
func TestC06_ConcurrentProcesses(t *testing.T) {
	if os.Getenv("CLI_CREDENTIALS_HELPER") == "1" {
		t.Skip("由父测试通过子进程调用")
	}
	configDir := t.TempDir()

	// 先写一条，确认并发写入不会丢掉已有条目。
	pre := protocol.Credential{Kind: protocol.ClientAgent, Token: "tok_pre", ClientID: "cli_pre", CredentialGen: 1}
	if err := SaveCredential(configDir, "inst_a", "pre", pre); err != nil {
		t.Fatalf("SaveCredential: %v", err)
	}

	run := func(name string) *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run=TestC06_HelperProcess")
		cmd.Env = append(os.Environ(),
			"CLI_CREDENTIALS_HELPER=1",
			"CLI_CREDENTIALS_DIR="+configDir,
			"CLI_CREDENTIALS_NAME="+name,
		)
		return cmd
	}
	first, second := run("alpha"), run("beta")
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, cmd := range []*exec.Cmd{first, second} {
		wg.Add(1)
		go func(i int, cmd *exec.Cmd) {
			defer wg.Done()
			out, err := cmd.CombinedOutput()
			if err != nil {
				errs[i] = &helperError{err: err, out: string(out)}
			}
		}(i, cmd)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatalf("子进程失败：%v", err)
		}
	}

	file, err := LoadCredentials(configDir)
	if err != nil {
		t.Fatalf("LoadCredentials: %v", err)
	}
	byName := file.Instances["inst_a"]
	for _, name := range []string{"pre", "alpha", "beta"} {
		if _, ok := byName[name]; !ok {
			t.Fatalf("并发写入后缺少凭据 %q：%+v", name, byName)
		}
	}
}

// helperError 带上子进程输出，便于定位。
type helperError struct {
	err error
	out string
}

func (e *helperError) Error() string { return e.err.Error() + "：" + e.out }

// TestC06_HelperProcess 是并发测试的子进程入口。
func TestC06_HelperProcess(t *testing.T) {
	if os.Getenv("CLI_CREDENTIALS_HELPER") != "1" {
		t.Skip("只在子进程中运行")
	}
	configDir := os.Getenv("CLI_CREDENTIALS_DIR")
	name := os.Getenv("CLI_CREDENTIALS_NAME")
	cred := protocol.Credential{
		Kind:          protocol.ClientAgent,
		Token:         "tok_" + name,
		ClientID:      "cli_" + name,
		CredentialGen: 1,
	}
	if err := SaveCredential(configDir, "inst_a", name, cred); err != nil {
		t.Fatalf("SaveCredential(%q): %v", name, err)
	}
}

// TestC06_UnwritableDirExit8 覆盖 §19.9 C-06：目录不可写时退出码为 8。
func TestC06_UnwritableDirExit8(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("以 root 运行时目录权限不生效")
	}
	configDir := t.TempDir()
	if err := os.Chmod(configDir, 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(configDir, 0o700) })

	stubPaths(t, filepath.Join(t.TempDir(), "s.sock"), configDir)
	registerTestCommand(t, []string{"testc06save"}, func(_ context.Context, c *Context, _ []string) error {
		return SaveCredential(c.Paths.ConfigDir, "inst_a", "cindy", protocol.Credential{
			Kind: protocol.ClientAgent, Token: "tok_x", ClientID: "cli_x", CredentialGen: 1,
		})
	})

	exit, _, stderr := runCLI(t, []string{"testc06save"}, nil)
	if exit != protocol.ExitCredentials {
		t.Fatalf("退出码 = %d，期望 %d", exit, protocol.ExitCredentials)
	}
	if !strings.Contains(stderr, "无法保存回环凭据") || !strings.Contains(stderr, protocol.CredentialsFileName) {
		t.Fatalf("stderr = %q，期望包含凭据保存失败提示与路径", stderr)
	}
}

// TestC06_TokenPriority 覆盖 §19.9 C-06：LOOPBACK_TOKEN 优先于凭据文件；
// 没有环境变量时按 hello 的 instance_id 从文件取 token。
func TestC06_TokenPriority(t *testing.T) {
	fastRetries(t)
	srv := newFakeServer(t, "inst_a")
	configDir := t.TempDir()
	stubPaths(t, srv.socketPath, configDir)

	if err := SaveCredential(configDir, "inst_a", "cindy", protocol.Credential{
		Kind: protocol.ClientAgent, Token: "file-token", ClientID: "cli_file", CredentialGen: 1,
	}); err != nil {
		t.Fatalf("SaveCredential: %v", err)
	}
	// 另一个实例下的同名凭据不应被用到。
	if err := SaveCredential(configDir, "inst_other", "cindy", protocol.Credential{
		Kind: protocol.ClientAgent, Token: "other-token", ClientID: "cli_other", CredentialGen: 1,
	}); err != nil {
		t.Fatalf("SaveCredential: %v", err)
	}

	registerTestCommand(t, []string{"testc06status"}, func(ctx context.Context, c *Context, _ []string) error {
		tr, err := c.Connect(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tr.Close() }()
		var res protocol.StatusResult
		return tr.Call(ctx, protocol.MethodStatus, protocol.StatusParams{}, &res, CallOptions{})
	})

	tokenOf := func() string {
		t.Helper()
		for _, r := range srv.captured() {
			if r.req.Method == protocol.MethodStatus {
				return r.req.Token
			}
		}
		t.Fatal("假服务端没有收到 status 请求")
		return ""
	}

	exit, _, stderr := runCLI(t, []string{"--agent", "cindy", "testc06status"}, nil)
	if exit != protocol.ExitOK {
		t.Fatalf("退出码 = %d（%s）", exit, stderr)
	}
	if got := tokenOf(); got != "file-token" {
		t.Fatalf("凭据文件里的 token 未被使用：%q", got)
	}

	srv.reset()
	exit, _, stderr = runCLI(t, []string{"--agent", "cindy", "--json", "testc06status"},
		map[string]string{config.EnvToken: "env-token"})
	if exit != protocol.ExitOK {
		t.Fatalf("退出码 = %d（%s）", exit, stderr)
	}
	if got := tokenOf(); got != "env-token" {
		t.Fatalf("LOOPBACK_TOKEN 未优先：%q", got)
	}
}

// TestC06_DegradedSkipsCredentials 覆盖 AM-002：instance_id 为 null 时不得写凭据，退出码 2。
func TestC06_DegradedSkipsCredentials(t *testing.T) {
	fastRetries(t)
	srv := newFakeServer(t, "")
	stubPaths(t, srv.socketPath, t.TempDir())
	registerTestCommand(t, []string{"testc06degraded"}, func(_ context.Context, c *Context, _ []string) error {
		return SaveCredential(c.Paths.ConfigDir, "", "cindy", protocol.Credential{Token: "t"})
	})

	exit, _, stderr := runCLI(t, []string{"testc06degraded"}, nil)
	if exit != protocol.ExitUnavailable {
		t.Fatalf("退出码 = %d，期望 %d", exit, protocol.ExitUnavailable)
	}
	if !strings.Contains(stderr, MsgDegraded) {
		t.Fatalf("stderr = %q，期望包含 %q", stderr, MsgDegraded)
	}
}
