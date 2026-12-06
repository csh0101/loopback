package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/platform"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/rpc"
	"github.com/csh0101/loopback/server/internal/store"
)

func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "lbI1u-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func TestEnsureUIToken(t *testing.T) {
	dir := t.TempDir()
	uid := os.Getuid()
	path := filepath.Join(dir, "ui.token")

	// 不存在：新建，0600，43 字符 base64url，没有残留的临时文件。
	if err := ensureUIToken(path, uid); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode() != 0o600 {
		t.Fatalf("mode = %v, err = %v", fi.Mode(), err)
	}
	tok, _ := os.ReadFile(path)
	if len(tok) != 43 || strings.ContainsAny(string(tok), "+/=\n") {
		t.Fatalf("token = %q", tok)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".ui.token.tmp-*")); len(left) != 0 {
		t.Fatalf("临时文件残留：%v", left)
	}
	// 已存在且合规：不动。
	if err := ensureUIToken(path, uid); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(path); !bytes.Equal(again, tok) {
		t.Fatal("已有 token 被改写")
	}
	if got, err := readUIToken(path); err != nil || got != string(tok) {
		t.Fatalf("readUIToken = %q, %v", got, err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readUIToken(path); err == nil {
		t.Fatal("读取了权限不合规的 token")
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	// 内容为空：重新生成。
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensureUIToken(path, uid); err != nil {
		t.Fatal(err)
	}
	if regen, _ := os.ReadFile(path); len(regen) != 43 {
		t.Fatalf("空文件没有重新生成：%q", regen)
	}

	bad := func(name string, setup func(p string), want string) {
		t.Helper()
		p := filepath.Join(t.TempDir(), "ui.token")
		setup(p)
		err := ensureUIToken(p, uid)
		if err == nil || err.Key != keyUIToken || !strings.Contains(err.Reason, want) {
			t.Fatalf("%s: err = %v, want %q", name, err, want)
		}
	}
	bad("mode 644", func(p string) { os.WriteFile(p, []byte("x"), 0o644); os.Chmod(p, 0o644) }, "权限是 644")
	bad("mode 400", func(p string) { os.WriteFile(p, []byte("x"), 0o400); os.Chmod(p, 0o400) }, "权限是 400")
	bad("symlink", func(p string) {
		target := p + ".target"
		os.WriteFile(target, []byte("x"), 0o600)
		os.Symlink(target, p)
	}, "符号链接")
	bad("directory", func(p string) { os.Mkdir(p, 0o700) }, "不是普通文件")
	bad("fifo", func(p string) { mkfifo(t, p) }, "不是普通文件")
	if err := ensureUIToken(filepath.Join(dir, "ui.token"), uid+1); err == nil || !strings.Contains(err.Reason, "属主") {
		t.Fatalf("其他属主：%v", err)
	}
	if _, err := readUIToken(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("readUIToken 读到了不存在的文件")
	}
}

func TestEnsureDataDir(t *testing.T) {
	base := t.TempDir()
	uid := os.Getuid()
	fresh := filepath.Join(base, "a", "b")
	if err := ensureDataDir(fresh, uid); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(fresh); fi.Mode().Perm() != 0o700 {
		t.Fatalf("mode = %v", fi.Mode())
	}
	if err := ensureDataDir(fresh, uid); err != nil {
		t.Fatal(err)
	}
	open := filepath.Join(base, "open")
	os.Mkdir(open, 0o755)
	os.Chmod(open, 0o755)
	if err := ensureDataDir(open, uid); err == nil || !strings.Contains(err.Error(), "权限是 755") {
		t.Fatalf("0755: %v", err)
	}
	if fi, _ := os.Stat(open); fi.Mode().Perm() != 0o755 {
		t.Fatal("已有目录的权限被修改")
	}
	if err := ensureDataDir(fresh, uid+1); err == nil || !strings.Contains(err.Error(), "属主") {
		t.Fatalf("other uid: %v", err)
	}
	file := filepath.Join(base, "file")
	os.WriteFile(file, nil, 0o600)
	if err := ensureDataDir(file, uid); err == nil || !strings.Contains(err.Error(), "不是目录") {
		t.Fatalf("file: %v", err)
	}
	if err := ensureDataDir(filepath.Join(file, "sub"), uid); err == nil {
		t.Fatal("创建在普通文件下面")
	}
	link := filepath.Join(base, "link")
	os.Symlink(fresh, link) // 指向合规目录的符号链接按目标判断
	if err := ensureDataDir(link, uid); err != nil {
		t.Fatalf("symlink to good dir: %v", err)
	}
}

func TestDiagDirFrom(t *testing.T) {
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == EnvDiagDir {
				return v
			}
			return ""
		}
	}
	if c := diagDirFrom(env(""), 501); c.Err != nil || c.Dir != "/tmp/loopback-501-diag" {
		t.Fatalf("default: %+v", c)
	}
	if c := diagDirFrom(nil, 7); c.Dir != rpc.DiagDir(7) {
		t.Fatalf("nil getenv: %+v", c)
	}
	if c := diagDirFrom(env("/x/diag"), 501); c.Err != nil || c.Dir != "/x/diag" {
		t.Fatalf("override: %+v", c)
	}
	for _, v := range []string{"rel/diag", "/x/../diag", "/x/diag/"} {
		if c := diagDirFrom(env(v), 501); c.Err == nil {
			t.Fatalf("%q accepted", v)
		}
	}
}

// 飞书地址覆盖只在测试模式（设置了 LOOPBACK_DIAG_DIR）下生效，且只接受 http(s) 地址（P16 评审）。
func TestFeishuBaseURLFrom(t *testing.T) {
	env := func(diag, url string) func(string) string {
		return func(k string) string {
			switch k {
			case EnvDiagDir:
				return diag
			case EnvFeishuBaseURL:
				return url
			}
			return ""
		}
	}
	for _, c := range []struct {
		diag, url, want string
	}{
		{"", "http://127.0.0.1:1/", ""},
		{"/x/diag", "", ""},
		{"/x/diag", " http://127.0.0.1:1/ ", "http://127.0.0.1:1"},
		{"/x/diag", "https://example.invalid/", "https://example.invalid"},
		{"/x/diag", "ftp://127.0.0.1/", ""},
		{"/x/diag", "127.0.0.1:1", ""},
	} {
		if got := feishuBaseURLFrom(env(c.diag, c.url)); got != c.want {
			t.Fatalf("feishuBaseURLFrom(diag=%q url=%q) = %q, want %q", c.diag, c.url, got, c.want)
		}
	}
	if got := feishuBaseURLFrom(nil); got != "" {
		t.Fatalf("nil getenv: %q", got)
	}
}

func TestFoloBaseURLFrom(t *testing.T) {
	env := func(diag, url string) func(string) string {
		return func(k string) string {
			switch k {
			case EnvDiagDir:
				return diag
			case EnvFoloBaseURL:
				return url
			}
			return ""
		}
	}
	for _, c := range []struct {
		diag, url, want string
	}{
		{"", "http://127.0.0.1:1/", ""},
		{"/x/diag", "", ""},
		{"/x/diag", " http://127.0.0.1:1/ ", "http://127.0.0.1:1"},
		{"/x/diag", "https://example.invalid/", "https://example.invalid"},
		{"/x/diag", "ftp://127.0.0.1/", ""},
		{"/x/diag", "127.0.0.1:1", ""},
	} {
		if got := foloBaseURLFrom(env(c.diag, c.url)); got != c.want {
			t.Fatalf("foloBaseURLFrom(diag=%q url=%q) = %q, want %q", c.diag, c.url, got, c.want)
		}
	}
	if got := foloBaseURLFrom(nil); got != "" {
		t.Fatalf("nil getenv: %q", got)
	}
}

func TestFoloRealEnabled(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
	}{{"", false}, {"0", false}, {"true", false}, {"1", true}, {" 1 ", true}} {
		if got := foloRealEnabled(func(string) string { return tc.value }); got != tc.want {
			t.Fatalf("foloRealEnabled(%q) = %v", tc.value, got)
		}
	}
	if foloRealEnabled(nil) {
		t.Fatal("nil getenv must disable real Folo")
	}
}

func TestFoloNpxPathFrom(t *testing.T) {
	for _, tc := range []struct{ value, want string }{
		{"", ""}, {"relative/npx", ""}, {"/opt/homebrew/bin/npx", "/opt/homebrew/bin/npx"}, {"  /opt/homebrew/bin/npx  ", "/opt/homebrew/bin/npx"}, {"/bad\x00npx", ""},
	} {
		if got := foloNpxPathFrom(func(string) string { return tc.value }); got != tc.want {
			t.Fatalf("foloNpxPathFrom(%q) = %q, want %q", tc.value, got, tc.want)
		}
	}
	if got := foloNpxPathFrom(nil); got != "" {
		t.Fatalf("nil getenv: %q", got)
	}
}

func TestReasons(t *testing.T) {
	db, bk := "/d/loopback.db", "/d/backups"
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("%w: %w: x", store.ErrUnavailable, store.ErrFull), "磁盘空间不足"},
		{fmt.Errorf("%w: x", store.ErrTooNew), "数据由更新版本的回环创建，请升级（/d/loopback.db）"},
		{fmt.Errorf("%w: x", store.ErrMigration), "迁移失败"},
		{fmt.Errorf("%w: x", store.ErrUnavailable), "无法访问数据目录（/d/loopback.db）"},
		{fmt.Errorf("%w: x", store.ErrCorrupt), "数据文件无法打开（/d/loopback.db）"},
		{errors.New("other"), "数据文件无法打开（/d/loopback.db）"},
	} {
		if got := storeReason(tc.err, db, bk); !strings.Contains(got, tc.want) {
			t.Errorf("storeReason(%v) = %q", tc.err, got)
		}
	}
	if got := storeReason(store.ErrMigration, db, bk); !strings.Contains(got, bk) {
		t.Errorf("migration reason 缺少备份目录：%q", got)
	}
	cfg := config.Static{Paths: config.Paths{DataDir: "/d"}}
	if got := configReason(&config.ConfigError{Key: "log.level", Reason: "bad"}, cfg); got != "配置错误：log.level bad（/d/config.toml）" {
		t.Errorf("configReason = %q", got)
	}
	if got := configReason(&config.ConfigError{Key: config.KeySocket, Reason: "bad"}, cfg); got != "配置错误：paths.socket bad" {
		t.Errorf("configReason(paths) = %q", got)
	}
}

func TestAppendStderrLog(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x.stderr.log")
	appendStderrLog(p, "a\n")
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	appendStderrLog(p, "b\n")
	if b, _ := os.ReadFile(p); string(b) != "a\nb\n" {
		t.Fatalf("content = %q", b)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode())
	}
	// 不跟随符号链接。
	target := filepath.Join(dir, "target")
	os.WriteFile(target, []byte("keep"), 0o600)
	link := filepath.Join(dir, "link.stderr.log")
	os.Symlink(target, link)
	appendStderrLog(link, "x\n")
	if b, _ := os.ReadFile(target); string(b) != "keep" {
		t.Fatalf("经符号链接写入：%q", b)
	}
	// 不写有多个硬链接的文件（/tmp 里别人预先放好的硬链接）。
	victim := filepath.Join(dir, "victim")
	os.WriteFile(victim, []byte("keep"), 0o600)
	hard := filepath.Join(dir, "hard.stderr.log")
	if err := os.Link(victim, hard); err != nil {
		t.Fatal(err)
	}
	appendStderrLog(hard, "x\n")
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Fatalf("经硬链接写入：%q", b)
	}
	// FIFO 不阻塞、不写。
	fifo := filepath.Join(dir, "fifo.stderr.log")
	mkfifo(t, fifo)
	done := make(chan struct{})
	go func() { appendStderrLog(fifo, "x\n"); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("写 FIFO 阻塞")
	}
}

// TestRunInProcess：在进程内跑完整流程（带 -race）：启动、hello、status、取消 ctx 后以 0 退出并释放锁；
// 服务日志打开后飞书 SDK 日志适配器已就绪。
func TestRunInProcess(t *testing.T) {
	base := shortDir(t)
	env := map[string]string{
		config.EnvDataDir:   filepath.Join(base, "data"),
		config.EnvSocket:    filepath.Join(base, "run", "s.sock"),
		config.EnvConfigDir: filepath.Join(base, "cfg"),
		EnvDiagDir:          filepath.Join(base, "diag"),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan string, 1)
	var stderr, stdout bytes.Buffer
	code := make(chan int, 1)
	go func() {
		code <- run(ctx, options{Getenv: func(k string) string { return env[k] }, Home: filepath.Join(base, "home"),
			UID: os.Getuid(), Stdout: &stdout, Stderr: &stderr, Ready: func(s string) { ready <- s }})
	}()
	var sock string
	select {
	case sock = <-ready:
	case c := <-code:
		t.Fatalf("run 提前退出：%d", c)
	case <-time.After(15 * time.Second):
		t.Fatal("run 没有就绪")
	}
	if sock != env[config.EnvSocket] {
		t.Fatalf("socket = %s", sock)
	}
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r := bufio.NewReader(c)
	call := func(method string, params string) protocol.Response {
		t.Helper()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprintf(c, `{"v":1,"id":"1","method":%q,"params":%s}`+"\n", method, params)
		line, err := r.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var resp protocol.Response
		if err := json.Unmarshal(line, &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}
	if resp := call("hello", `{"client":{"kind":"cli","version":"t"}}`); !resp.OK {
		t.Fatalf("hello: %+v", resp.Error)
	}
	var st protocol.StatusResult
	if resp := call("status", `{}`); !resp.OK || json.Unmarshal(resp.Result, &st) != nil || !st.Healthy {
		t.Fatalf("status: %+v %s", resp.Error, resp.Result)
	}
	cancel()
	select {
	case c := <-code:
		if c != 0 {
			t.Fatalf("exit = %d, stderr = %s", c, stderr.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("取消后没有退出")
	}
	lock, ok, err := platform.TryLock(filepath.Join(env[config.EnvDataDir], config.LockFile))
	if err != nil || !ok {
		t.Fatalf("锁没有释放：%v %v", ok, err)
	}
	lock.Release()
	if _, err := os.Lstat(sock); !os.IsNotExist(err) {
		t.Fatalf("socket 没有删除：%v", err)
	}
}

func TestOpenServiceLogSDK(t *testing.T) {
	dir := t.TempDir()
	r := &runner{cfg: config.Defaults(), log: platform.DiscardLogger()}
	r.cfg.Paths.DataDir = dir
	r.cfg.LogLevel = "bogus" // 不认识的级别按 info
	r.openServiceLog()
	if r.logFile == nil || r.feishuSDKLog == nil {
		t.Fatal("服务日志或 SDK 适配器没有就绪")
	}
	secret := "t-g1044ghJ3X8PSECRETSECRETSECRETSECRETxyz"
	r.feishuSDKLog.Info(context.Background(), "tenant_access_token=", secret)
	r.feishuSDKLog.Warn(context.Background(), "connect failed, Authorization: Bearer "+secret)
	r.closeServiceLog()
	b, err := os.ReadFile(filepath.Join(platform.LogDir(dir), platform.LogFileName))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte(secret)) || !bytes.Contains(b, []byte("feishu")) {
		t.Fatalf("SDK 日志：%s", b)
	}
	if fi, _ := os.Stat(platform.LogDir(dir)); fi.Mode().Perm() != 0o700 {
		t.Fatalf("log dir mode %v", fi.Mode())
	}
}

func TestVersionFlag(t *testing.T) {
	var out bytes.Buffer
	if c := run(context.Background(), options{Args: []string{"--version"}, Stdout: &out, Stderr: &out}); c != 0 ||
		strings.TrimSpace(out.String()) != Version {
		t.Fatalf("code %d out %q", c, out.String())
	}
}

func mkfifo(t *testing.T, p string) {
	t.Helper()
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Fatal(err)
	}
}
