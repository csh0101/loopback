package e2e

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
)

// 起真实 loopbackd 子进程的端到端测试（I1：§3.6、§16 F7 F8、§18.1、AM-003）。
// 每个测试在 /tmp 下建独立的短目录（socket 路径须短于 104 字节），HOME 也指向临时目录；
// 诊断目录经 LOOPBACK_DIAG_DIR 注入，不碰真实的数据目录、凭据目录和 /tmp/loopback-<uid>-diag。

// daemonBin 是 TestMain 编译出的 loopbackd。
var daemonBin string

// i2CtlBin 是 TestMain 编译出的 loopbackctl；i2RelayBin 是放在假 Loopback.app 里的 UI 中继（I2）。
var i2CtlBin, i2RelayBin string

func TestMain(m *testing.M) { os.Exit(runE2E(m)) }

func runE2E(m *testing.M) int {
	dir, err := os.MkdirTemp("", "loopbackd-bin-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(dir)
	goBin, err := exec.LookPath("go")
	if err != nil {
		fmt.Fprintln(os.Stderr, "找不到 go 命令：", err)
		return 1
	}
	daemonBin = filepath.Join(dir, "loopbackd")
	i2CtlBin = filepath.Join(dir, "loopbackctl")
	i2RelayBin, err = i2MakeUIBundle(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	for _, b := range []struct{ out, pkg string }{
		{daemonBin, "github.com/csh0101/loopback/server/cmd/loopbackd"},
		{i2CtlBin, "github.com/csh0101/loopback/server/cmd/loopbackctl"},
		{i2RelayBin, "github.com/csh0101/loopback/server/e2e/i2uirelay"},
	} {
		cmd := exec.Command(goBin, "build", "-o", b.out, b.pkg)
		if out, err := cmd.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "编译 %s 失败：%v\n%s", b.pkg, err, out)
			return 1
		}
	}
	return m.Run()
}

// daemonDirs 是一个测试的隔离目录。
type daemonDirs struct {
	Base   string // /tmp/lbI1-xxxx
	Home   string
	Data   string // LOOPBACK_DATA_DIR
	Socket string // LOOPBACK_SOCKET
	Config string // LOOPBACK_CONFIG_DIR
	Diag   string // LOOPBACK_DIAG_DIR
	Extra  []string
	// proxy 是一个只接受连接就立即关闭的本机监听器，作为 HTTPS_PROXY/HTTP_PROXY 注入：
	// Go 的 http 客户端与 WebSocket 拨号器都走 ProxyFromEnvironment，于是任何没有指向本地假服务的
	// 外部 HTTPS 请求（例如真实飞书）都在本机被拒绝；127.0.0.1 上的假服务不经代理（loopback 从不走代理）。
	proxy string
}

func newDaemonDirs(t *testing.T) *daemonDirs {
	t.Helper()
	base, err := os.MkdirTemp("/tmp", "lbI1-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// LOOPBACK_E2E_KEEP_DATA=1：保留隔离目录（数据库、WAL、日志）供事后分析，不论测试是否通过。
		if os.Getenv("LOOPBACK_E2E_KEEP_DATA") != "" {
			t.Logf("LOOPBACK_E2E_KEEP_DATA：保留隔离目录 %s", base)
			return
		}
		// 测试会把一些目录改成不可访问；删除前恢复权限。
		_ = filepath.Walk(base, func(p string, info os.FileInfo, err error) error {
			if err == nil && info.IsDir() {
				_ = os.Chmod(p, 0o700)
			}
			return nil
		})
		_ = os.Chmod(base, 0o700)
		_ = os.RemoveAll(base)
	})
	d := &daemonDirs{Base: base, Home: filepath.Join(base, "home"), Data: filepath.Join(base, "data"),
		Socket: filepath.Join(base, "run", "d.sock"), Config: filepath.Join(base, "cfg"), Diag: filepath.Join(base, "diag")}
	if err := os.Mkdir(d.Home, 0o700); err != nil {
		t.Fatal(err)
	}
	d.proxy = i2BlackholeProxy(t)
	return d
}

// i2IsProxyEnv 判断 kv 是否是代理相关的环境变量（大小写都算），避免开发机的代理设置混进测试进程。
func i2IsProxyEnv(kv string) bool {
	for _, prefix := range []string{"HTTPS_PROXY=", "HTTP_PROXY=", "NO_PROXY=", "https_proxy=", "http_proxy=", "no_proxy="} {
		if strings.HasPrefix(kv, prefix) {
			return true
		}
	}
	return false
}

// i2BlackholeProxy 起一个接受后立即关闭连接的本机 TCP 监听器，返回 http://host:port。
func i2BlackholeProxy(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	return "http://" + ln.Addr().String()
}

// mkData 预先建好 0700 的数据目录。
func (d *daemonDirs) mkData(t *testing.T) {
	t.Helper()
	if err := os.MkdirAll(d.Data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d.Data, 0o700); err != nil {
		t.Fatal(err)
	}
}

func (d *daemonDirs) diagSocket() string { return filepath.Join(d.Diag, "d.sock") }

func (d *daemonDirs) env() []string {
	var out []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "LOOPBACK_") || strings.HasPrefix(kv, "HOME=") || i2IsProxyEnv(kv) {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, "HOME="+d.Home)
	if d.Data != "" {
		out = append(out, config.EnvDataDir+"="+d.Data)
	}
	if d.Socket != "" {
		out = append(out, config.EnvSocket+"="+d.Socket)
	}
	out = append(out, config.EnvConfigDir+"="+d.Config, "LOOPBACK_DIAG_DIR="+d.Diag)
	if d.proxy != "" {
		out = append(out, "HTTPS_PROXY="+d.proxy, "HTTP_PROXY="+d.proxy, "NO_PROXY=127.0.0.1,localhost")
	}
	return append(out, d.Extra...)
}

// syncBuffer 是并发安全的输出缓冲。
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// daemonProc 是运行中的 loopbackd 子进程。
type daemonProc struct {
	t      *testing.T
	cmd    *exec.Cmd
	stderr *syncBuffer
	done   chan struct{}
	code   int
}

func startDaemon(t *testing.T, d *daemonDirs) *daemonProc {
	t.Helper()
	cmd := exec.Command(daemonBin)
	cmd.Env = d.env()
	cmd.Dir = d.Base
	p := &daemonProc{t: t, cmd: cmd, stderr: &syncBuffer{}, done: make(chan struct{})}
	cmd.Stdout = p.stderr
	cmd.Stderr = p.stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		err := cmd.Wait()
		p.code = cmd.ProcessState.ExitCode()
		var ee *exec.ExitError
		if err != nil && !errors.As(err, &ee) {
			p.code = -2
		}
		close(p.done)
	}()
	t.Cleanup(func() {
		if !p.exited() {
			_ = cmd.Process.Kill()
			<-p.done
		}
		if t.Failed() {
			t.Logf("loopbackd(pid %d) 输出：\n%s", cmd.Process.Pid, p.stderr.String())
		}
	})
	return p
}

func (p *daemonProc) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// wait 等进程退出并返回退出码；超时则测试失败。
func (p *daemonProc) wait(timeout time.Duration) int {
	p.t.Helper()
	select {
	case <-p.done:
		return p.code
	case <-time.After(timeout):
		p.t.Fatalf("loopbackd 在 %v 内没有退出；输出：\n%s", timeout, p.stderr.String())
		return -1
	}
}

func (p *daemonProc) signal(sig os.Signal) {
	p.t.Helper()
	if err := p.cmd.Process.Signal(sig); err != nil {
		p.t.Fatalf("signal: %v", err)
	}
}

// stop 发送 SIGTERM 并要求以 0 退出（§3.6）。
func (p *daemonProc) stop() {
	p.t.Helper()
	p.signal(syscall.SIGTERM)
	if code := p.wait(15 * time.Second); code != 0 {
		p.t.Fatalf("SIGTERM 后退出码 = %d，输出：\n%s", code, p.stderr.String())
	}
}

// waitDial 等 socket 可连接并返回客户端连接；进程先退出或超时则测试失败。
func (p *daemonProc) waitDial(path string) *conn {
	p.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		c, err := net.Dial("unix", path)
		if err == nil {
			p.t.Cleanup(func() { c.Close() })
			return &conn{t: p.t, c: c, r: bufio.NewReader(c)}
		}
		if p.exited() {
			p.t.Fatalf("loopbackd 已退出（code %d），socket %s 不可连：%v；输出：\n%s", p.code, path, err, p.stderr.String())
		}
		if time.Now().After(deadline) {
			p.t.Fatalf("socket %s 不可连：%v；输出：\n%s", path, err, p.stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func helloParams() protocol.HelloParams {
	return protocol.HelloParams{Client: protocol.HelloClient{Kind: "cli", Version: "e2e-I1"}}
}

func (c *conn) hello() protocol.HelloResult {
	c.t.Helper()
	var h protocol.HelloResult
	c.mustOK("", protocol.MethodHello, helloParams(), &h)
	return h
}

func (c *conn) status() protocol.StatusResult {
	c.t.Helper()
	var s protocol.StatusResult
	c.mustOK("", protocol.MethodStatus, protocol.StatusParams{}, &s)
	return s
}

// expectDegraded 检查降级模式（§16 F8、AM-003）：hello、status 正常且为 degraded，原因包含 want 的每一段；
// 其他方法返回 STORAGE_UNAVAILABLE（AM-006 P02-4：早于身份检查）。
func (c *conn) expectDegraded(want ...string) string {
	c.t.Helper()
	h := c.hello()
	if h.Service.Mode != protocol.ModeDegraded || h.Service.Accepting {
		c.t.Fatalf("hello.service = %+v, want degraded", h.Service)
	}
	s := c.status()
	if s.Healthy || s.Mode != protocol.ModeDegraded || s.DegradedReason == nil {
		c.t.Fatalf("status = %+v, want degraded", s)
	}
	reason := *s.DegradedReason
	for _, w := range want {
		if !strings.Contains(reason, w) {
			c.t.Fatalf("degraded_reason = %q, want it to contain %q", reason, w)
		}
	}
	c.mustErr("", protocol.MethodTasksList, map[string]any{}, protocol.CodeStorageUnavailable)
	c.mustErr("some-token", protocol.MethodItemsCreate, map[string]any{"title": "x"}, protocol.CodeStorageUnavailable)
	return reason
}

func mustNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s 不应存在：%v", path, err)
	}
}
