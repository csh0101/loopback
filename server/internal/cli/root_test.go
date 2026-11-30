package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
)

// registerTestCommand 登记一条只在本包测试里存在的命令（路径互不重复）。
func registerTestCommand(t *testing.T, path []string, run func(context.Context, *Context, []string) error) {
	t.Helper()
	Register(Command{Path: path, Summary: "test", Run: run})
	t.Cleanup(func() { cmdMu.Lock(); defer cmdMu.Unlock(); delete(commands, fmt.Sprint(path)) })
}

// stubPaths 替换路径解析（§14.1 的实现归 P04），把 socket 与凭据目录指到临时位置。
func stubPaths(t *testing.T, socket, configDir string) {
	t.Helper()
	old := resolvePaths
	resolvePaths = func(config.Env) (config.Paths, error) {
		return config.Paths{DataDir: filepath.Dir(socket), Socket: socket, ConfigDir: configDir}, nil
	}
	t.Cleanup(func() { resolvePaths = old })
}

// stubDiagSocket 替换诊断 socket 路径（AM-003），避免读写真实的 /tmp/loopback-<uid>-diag。
func stubDiagSocket(t *testing.T, path string) {
	t.Helper()
	stubDiagSocketFunc(t, func() string { return path })
}

// stubDiagSocketFunc 同上，但路径可以在测试过程中变化。
func stubDiagSocketFunc(t *testing.T, path func() string) {
	t.Helper()
	old := diagSocketPath
	diagSocketPath = path
	t.Cleanup(func() { diagSocketPath = old })
}

// runCLI 用可控的输入输出跑一次 loopbackctl。
func runCLI(t *testing.T, args []string, env map[string]string) (protocol.ExitCode, string, string) {
	t.Helper()
	return runCLIWithDial(t, args, env, nil)
}

// runCLIWithDial 同上，但注入拨号函数（C-04）。
func runCLIWithDial(t *testing.T, args []string, env map[string]string, dial Dialer) (protocol.ExitCode, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Main(context.Background(), Options{
		Args:    args,
		Stdin:   strings.NewReader(""),
		Stdout:  &stdout,
		Stderr:  &stderr,
		Env:     config.Env{Getenv: func(k string) string { return env[k] }, Home: t.TempDir(), UID: os.Getuid()},
		Version: "test",
		Dial:    dial,
	})
	return code, stdout.String(), stderr.String()
}

// firstLine 返回文本的第一行。
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// TestC01_ExitCodesAndErrorLine 覆盖 §19.9 C-01：每个错误码映射到 §7.3 的退出码，
// 且人类可读模式下 stderr 第一行是 `error: <CODE>`。
func TestC01_ExitCodesAndErrorLine(t *testing.T) {
	stubPaths(t, filepath.Join(t.TempDir(), "s.sock"), t.TempDir())
	registerTestCommand(t, []string{"testc01"}, func(_ context.Context, c *Context, args []string) error {
		code := protocol.ErrorCode(args[0])
		return protocol.NewError(code, "")
	})

	var golden struct {
		Exit map[protocol.ErrorCode]protocol.ExitCode `json:"exit_code"`
	}
	data, err := os.ReadFile("../../testdata/protocol/errors.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &golden); err != nil {
		t.Fatal(err)
	}
	for _, code := range protocol.AllErrorCodes {
		code := code
		t.Run(string(code), func(t *testing.T) {
			exit, stdout, stderr := runCLI(t, []string{"testc01", string(code)}, nil)
			if want := golden.Exit[code]; exit != want {
				t.Fatalf("%s 的退出码 = %d，期望 %d", code, exit, want)
			}
			if got, want := firstLine(stderr), "error: "+string(code); got != want {
				t.Fatalf("stderr 第一行 = %q，期望 %q", got, want)
			}
			if stdout != "" {
				t.Fatalf("失败时 stdout 应为空，实际 %q", stdout)
			}
		})
	}

	// 本地用法错误（未知命令）以退出码 1 结束，并给出错误码行。
	exit, _, stderr := runCLI(t, []string{"nosuchcommand"}, nil)
	if exit != protocol.ExitUsage {
		t.Fatalf("未知命令退出码 = %d，期望 %d", exit, protocol.ExitUsage)
	}
	if !strings.Contains(stderr, "error: "+string(protocol.CodeBadRequest)) {
		t.Fatalf("未知命令的 stderr = %q，期望包含 error: BAD_REQUEST", stderr)
	}
}

// TestC02_JSONSingleDocument 覆盖 §19.9 C-02：--json 模式下 stdout 恰好一个 JSON 文档。
func TestC02_JSONSingleDocument(t *testing.T) {
	stubPaths(t, filepath.Join(t.TempDir(), "s.sock"), t.TempDir())
	registerTestCommand(t, []string{"testc02"}, func(_ context.Context, c *Context, args []string) error {
		if len(args) > 0 && args[0] == "fail" {
			return protocol.NewError(protocol.CodeNotFound, "")
		}
		return c.EmitTaskLease(protocol.TaskLeaseResult{
			Task:  protocol.TaskView{ID: "task_004", State: "in_progress", Title: "写测试"},
			Lease: "lease-1",
		})
	})

	exit, stdout, _ := runCLI(t, []string{"--json", "testc02"}, nil)
	if exit != protocol.ExitOK {
		t.Fatalf("退出码 = %d，期望 0", exit)
	}
	dec := json.NewDecoder(strings.NewReader(stdout))
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("stdout 不是合法 JSON：%v（%q）", err, stdout)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		t.Fatalf("stdout 上不止一个 JSON 文档：%v", err)
	}
	if doc["lease"] != "lease-1" {
		t.Fatalf("结果里的 lease = %v，期望 lease-1", doc["lease"])
	}

	exit, stdout, _ = runCLI(t, []string{"--json", "testc02", "fail"}, nil)
	if exit != protocol.ExitNotFound {
		t.Fatalf("失败退出码 = %d，期望 %d", exit, protocol.ExitNotFound)
	}
	dec = json.NewDecoder(strings.NewReader(stdout))
	var errDoc struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := dec.Decode(&errDoc); err != nil {
		t.Fatalf("失败时 stdout 不是 JSON：%v（%q）", err, stdout)
	}
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		t.Fatalf("失败时 stdout 上不止一个 JSON 文档：%v", err)
	}
	if errDoc.Error.Code != string(protocol.CodeNotFound) {
		t.Fatalf("error.code = %q，期望 NOT_FOUND", errDoc.Error.Code)
	}
}

// TestC04_DegradedDiagnosticSocket 覆盖 AM-003：正常 socket 连不上时试诊断 socket，
// 返回降级原因并以退出码 2 结束，且不读写凭据。
func TestC04_DegradedDiagnosticSocket(t *testing.T) {
	fastRetries(t)
	configDir := t.TempDir()

	diag := newFakeServer(t, "")
	diag.setHandler(func(req protocol.Request) handlerResult {
		if req.Method == protocol.MethodStatus {
			reason := "无法读取数据库目录"
			return handlerResult{result: protocol.StatusResult{
				Healthy:        false,
				Mode:           protocol.ModeDegraded,
				DegradedReason: &reason,
				ServerVersion:  "test",
			}}
		}
		return handlerResult{result: struct{}{}}
	})
	currentDiag := diag.socketPath
	stubDiagSocketFunc(t, func() string { return currentDiag })

	missing := filepath.Join(shortTempDir(t), "no-service.sock")
	stubPaths(t, missing, configDir)

	registerTestCommand(t, []string{"testdiag"}, func(ctx context.Context, c *Context, _ []string) error {
		tr, err := c.Connect(ctx)
		if err != nil {
			return err
		}
		return tr.Close()
	})

	// 凭据文件故意写成损坏内容：降级模式下 MUST NOT 读写凭据，所以不会因此报错。
	if err := os.WriteFile(filepath.Join(configDir, protocol.CredentialsFileName), []byte("{not json"), 0o600); err != nil {
		t.Fatalf("写凭据文件: %v", err)
	}

	exit, stdout, stderr := runCLI(t, []string{"testdiag"}, nil)
	if exit != protocol.ExitUnavailable {
		t.Fatalf("退出码 = %d，期望 %d", exit, protocol.ExitUnavailable)
	}
	if stdout != "" {
		t.Fatalf("失败时 stdout 应为空，实际 %q", stdout)
	}
	if !strings.Contains(stderr, "回环服务处于降级模式：无法读取数据库目录") {
		t.Fatalf("stderr = %q，期望包含降级原因", stderr)
	}

	// 诊断 socket 也连不上：按“服务未运行”处理。
	currentDiag = filepath.Join(shortTempDir(t), "no-diag.sock")
	exit, _, stderr = runCLI(t, []string{"testdiag"}, nil)
	if exit != protocol.ExitUnavailable {
		t.Fatalf("退出码 = %d，期望 %d", exit, protocol.ExitUnavailable)
	}
	if !strings.Contains(stderr, MsgServiceDown) {
		t.Fatalf("stderr = %q，期望包含 %q", stderr, MsgServiceDown)
	}

	// 诊断 socket 的服务端 uid 不符：同样报告身份异常（§6.1）。
	currentDiag = diag.socketPath
	oldPeer := peerUID
	peerUID = func(net.Conn) (int, error) { return os.Getuid() + 1, nil }
	t.Cleanup(func() { peerUID = oldPeer })
	exit, _, stderr = runCLI(t, []string{"testdiag"}, nil)
	if exit != protocol.ExitUnavailable {
		t.Fatalf("退出码 = %d，期望 %d", exit, protocol.ExitUnavailable)
	}
	if !strings.Contains(stderr, MsgServerIdentity) {
		t.Fatalf("stderr = %q，期望包含 %q", stderr, MsgServerIdentity)
	}
}

// TestGlobalFlags 覆盖 §7.1 的全局参数与环境变量回退：--socket、--agent、--source、--lease、
// --json、--timeout，以及参数可以出现在命令之后。
func TestGlobalFlags(t *testing.T) {
	fastRetries(t)
	srv := newFakeServer(t, "inst_a")
	configDir := t.TempDir()
	stubPaths(t, srv.socketPath, configDir)
	stubDiagSocket(t, filepath.Join(shortTempDir(t), "no-diag.sock"))

	var got Identity
	var gotLease string
	var gotTimeout time.Duration
	var gotJSON bool
	registerTestCommand(t, []string{"testglobals"}, func(_ context.Context, c *Context, _ []string) error {
		got, gotLease, gotTimeout, gotJSON = c.Identity, c.Lease, c.Timeout, c.JSON
		return nil
	})

	exit, _, stderr := runCLI(t, []string{"testglobals", "--agent", "cindy", "--lease", "L1", "--timeout", "0.5", "--json"}, nil)
	if exit != protocol.ExitOK {
		t.Fatalf("退出码 = %d（%s）", exit, stderr)
	}
	if got != (Identity{Kind: protocol.ClientAgent, Name: "cindy"}) || gotLease != "L1" || gotJSON != true {
		t.Fatalf("身份=%+v lease=%q json=%v", got, gotLease, gotJSON)
	}
	if gotTimeout != 500*time.Millisecond {
		t.Fatalf("timeout = %v，期望 500ms", gotTimeout)
	}

	// 环境变量在参数缺省时生效。
	exit, _, stderr = runCLI(t, []string{"testglobals"},
		map[string]string{config.EnvSource: "ci-bot", config.EnvLease: "L2"})
	if exit != protocol.ExitOK {
		t.Fatalf("退出码 = %d（%s）", exit, stderr)
	}
	if got != (Identity{Kind: protocol.ClientSource, Name: "ci-bot"}) || gotLease != "L2" {
		t.Fatalf("身份=%+v lease=%q", got, gotLease)
	}

	// --agent 与 --source 同时出现是用法错误。
	exit, _, stderr = runCLI(t, []string{"--agent", "a", "--source", "s", "testglobals"}, nil)
	if exit != protocol.ExitUsage || !strings.Contains(stderr, "error: BAD_REQUEST") {
		t.Fatalf("退出码 = %d、stderr = %q", exit, stderr)
	}

	// 非法 timeout 是用法错误。
	exit, _, _ = runCLI(t, []string{"--timeout", "abc", "testglobals"}, nil)
	if exit != protocol.ExitUsage {
		t.Fatalf("退出码 = %d，期望 %d", exit, protocol.ExitUsage)
	}
}

// TestC05_IDNormalization 覆盖 §19.9 C-05：编号的三种写法等价，输出为规范形式。
func TestC05_IDNormalization(t *testing.T) {
	for _, in := range []string{"task_7", "task_007", "7"} {
		got, err := ParseTaskID(in)
		if err != nil {
			t.Fatalf("ParseTaskID(%q): %v", in, err)
		}
		if got != "task_007" {
			t.Fatalf("ParseTaskID(%q) = %q，期望 task_007", in, got)
		}
	}
	if _, err := ParseTaskID("abc"); err == nil {
		t.Fatal("非法编号应当报用法错误")
	} else {
		exit, code, _ := classifyError(err)
		if exit != protocol.ExitUsage || code != protocol.CodeBadRequest {
			t.Fatalf("非法编号：退出码 %d、错误码 %q，期望 1、BAD_REQUEST", exit, code)
		}
	}

	// 命令输出使用规范形式。
	stubPaths(t, filepath.Join(t.TempDir(), "s.sock"), t.TempDir())
	registerTestCommand(t, []string{"testc05"}, func(_ context.Context, c *Context, args []string) error {
		id, err := ParseTaskID(args[0])
		if err != nil {
			return err
		}
		return c.Emit(map[string]string{"task": id}, func(w io.Writer) { io.WriteString(w, id+"\n") })
	})
	exit, stdout, _ := runCLI(t, []string{"testc05", "task_7"}, nil)
	if exit != protocol.ExitOK || strings.TrimSpace(stdout) != "task_007" {
		t.Fatalf("退出码 %d、stdout %q，期望 0、task_007", exit, stdout)
	}
}

func TestReviewOutput(t *testing.T) {
	stubPaths(t, filepath.Join(t.TempDir(), "unused"), t.TempDir())
	registerTestCommand(t, []string{"late-failure"}, func(_ context.Context, c *Context, _ []string) error {
		if err := c.Emit("success", nil); err != nil {
			return err
		}
		return c.Emit("again", nil)
	})
	for _, args := range [][]string{{"late-failure", "--json"}, {"--timeout", "NaN", "--json"}, {"--json", "--help"}, {"--json", "--version"}} {
		_, out, _ := runCLI(t, args, nil)
		if !json.Valid([]byte(out)) {
			t.Errorf("%q: %q", args, out)
		}
	}
	registerTestCommand(t, []string{"lease-lines"}, func(_ context.Context, c *Context, _ []string) error {
		return c.EmitTaskLease(protocol.TaskLeaseResult{Task: protocol.TaskView{ID: "task_007"}, Lease: "lease-7"})
	})
	_, out, _ := runCLI(t, []string{"lease-lines"}, nil)
	if !strings.HasSuffix(out, "TASK=task_007\nLEASE=lease-7\n") {
		t.Fatal(out)
	}
}

func TestNormalSocketDegraded(t *testing.T) {
	srv := newFakeServer(t, "")
	stubPaths(t, srv.socketPath, t.TempDir())
	old := loadCredentials
	loadCredentials = func(string) (*protocol.CredentialsFile, error) {
		t.Fatal("read credentials for degraded instance")
		return nil, nil
	}
	t.Cleanup(func() { loadCredentials = old })
	registerTestCommand(t, []string{"degraded"}, func(ctx context.Context, c *Context, _ []string) error {
		tr, err := c.Connect(ctx)
		if tr != nil {
			tr.Close()
		}
		return err
	})
	for _, args := range [][]string{{"degraded"}, {"degraded", "--agent", "a"}} {
		for _, token := range []string{"", "override"} {
			exit, _, err := runCLI(t, args, map[string]string{config.EnvToken: token})
			if exit != 2 || firstLine(err) != "error: CLI_SERVICE_DEGRADED" {
				t.Fatal(exit, err)
			}
		}
	}
}

func TestSocketOverrideAndWaitOptions(t *testing.T) {
	dir := shortTempDir(t)
	socket := filepath.Join(dir, "server.sock")
	old := resolvePaths
	resolvePaths = func(env config.Env) (config.Paths, error) {
		if got := env.Getenv(config.EnvSocket); got != socket {
			t.Fatalf("resolver got %q", got)
		}
		return config.Paths{Socket: socket, ConfigDir: dir}, nil
	}
	t.Cleanup(func() { resolvePaths = old })
	registerTestCommand(t, []string{"tasks", "wait"}, func(_ context.Context, c *Context, args []string) error {
		if strings.Join(args, " ") != "--timeout 90" || c.Timeout != time.Second || c.Identity.Name != "override" {
			t.Fatal(args, c.Timeout, c.Identity)
		}
		return nil
	})
	exit, _, err := runCLI(t, []string{"--socket", socket, "--timeout", "1", "tasks", "wait", "--timeout", "90", "--agent", "override"}, map[string]string{config.EnvSocket: "bad", config.EnvSource: "default"})
	if exit != 0 {
		t.Fatal(err)
	}
}

func TestLocalErrorContract(t *testing.T) {
	for _, test := range []struct {
		err  error
		code string
		exit protocol.ExitCode
	}{
		{connectionExitError(os.ErrNotExist), "CLI_UNAVAILABLE", 2},
		{connectionExitError(syscall.EACCES), "CLI_SOCKET_DENIED", 2},
		{outcomeUnknownError(protocol.MethodTasksPlan), "CLI_OUTCOME_UNKNOWN", 2},
		{ErrDegraded, "CLI_SERVICE_DEGRADED", 2},
		{connectionExitError(errServerIdentity), "CLI_SERVER_IDENTITY", 2},
		{&CredentialsError{Path: "credentials.json"}, "CLI_CREDENTIALS_WRITE", 8},
	} {
		var out, stderr bytes.Buffer
		o := Options{Stdout: &out, Stderr: &stderr}
		if exit := renderError(o, false, test.err); exit != test.exit || firstLine(stderr.String()) != "error: "+test.code {
			t.Fatal(exit, stderr.String())
		}
		renderError(o, true, test.err)
		var doc errorDocument
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil || string(doc.Error.Code) != test.code {
			t.Fatal(out.String(), err)
		}
	}
}
