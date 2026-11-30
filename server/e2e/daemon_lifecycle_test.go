package e2e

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
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/cli"
	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/platform"
	"github.com/csh0101/loopback/server/internal/protocol"
)

// TestI1_NormalStartup：正常启动按 §18.1 建好数据目录、锁、数据库、ui.token（0600）、socket（目录 0700、socket 0600），
// hello 为 normal 且带 instance_id，status 健康。
func TestI1_NormalStartup(t *testing.T) {
	d := newDaemonDirs(t)
	p := startDaemon(t, d)
	c := p.waitDial(d.Socket)

	h := c.hello()
	if h.Service.Mode != protocol.ModeNormal || h.InstanceID == nil || !strings.HasPrefix(*h.InstanceID, "inst_") {
		t.Fatalf("hello = %+v", h)
	}
	if s := c.status(); !s.Healthy || s.Mode != protocol.ModeNormal || s.DegradedReason != nil {
		t.Fatalf("status = %+v", s)
	}
	for path, want := range map[string]os.FileMode{
		d.Data:                 0o700 | os.ModeDir,
		filepath.Dir(d.Socket): 0o700 | os.ModeDir,
		d.Socket:               0o600 | os.ModeSocket,
		filepath.Join(d.Data, config.UITokenFile):  0o600,
		filepath.Join(d.Data, config.LockFile):     0o600,
		filepath.Join(d.Data, config.DatabaseFile): 0o600,
	} {
		fi, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode() & (os.ModePerm | os.ModeDir | os.ModeSocket); got != want {
			t.Errorf("%s mode = %v, want %v", path, got, want)
		}
	}
	tok, err := os.ReadFile(filepath.Join(d.Data, config.UITokenFile))
	if err != nil || len(tok) < 40 {
		t.Fatalf("ui.token = %q, %v", tok, err)
	}
	mustNotExist(t, d.diagSocket())
	p.stop()
}

// TestI1_CLIStatus：正常启动后，用 loopbackctl 的命令行框架（P05：路径解析、连接与服务端 uid 校验、--json 输出）
// 执行 status，能连上并拿到健康状态（§7.2、§15）。
// status 命令本身由后续的 cli/commands 实现，这里登记一个只调用 status 方法的最小命令。
func TestI1_CLIStatus(t *testing.T) {
	registerCLIStatus()
	d := newDaemonDirs(t)
	p := startDaemon(t, d)
	p.waitDial(d.Socket).hello()

	env := map[string]string{config.EnvDataDir: d.Data, config.EnvSocket: d.Socket, config.EnvConfigDir: d.Config}
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	code := cli.Main(ctx, cli.Options{
		Args:    []string{"--json", "status"},
		Stdin:   strings.NewReader(""),
		Stdout:  &stdout,
		Stderr:  &stderr,
		Env:     config.Env{Getenv: func(k string) string { return env[k] }, Home: d.Home, UID: os.Getuid()},
		Version: "e2e-I1",
	})
	if code != protocol.ExitOK {
		t.Fatalf("loopbackctl status 退出码 %d，stderr：%s", code, stderr.String())
	}
	var s protocol.StatusResult
	if err := json.Unmarshal(stdout.Bytes(), &s); err != nil {
		t.Fatalf("stdout 不是 status 结果：%v：%s", err, stdout.String())
	}
	if !s.Healthy || s.Mode != protocol.ModeNormal || s.DegradedReason != nil || s.ServerVersion == "" {
		t.Fatalf("status = %+v", s)
	}
	p.stop()
}

var cliStatusOnce sync.Once

func registerCLIStatus() {
	cliStatusOnce.Do(func() {
		for _, c := range cli.Commands() {
			if len(c.Path) == 1 && c.Path[0] == "status" {
				return
			}
		}
		cli.Register(cli.Command{Path: []string{"status"}, Summary: "查看服务状态（I1 测试）",
			Run: func(ctx context.Context, c *cli.Context, _ []string) error {
				tr, err := c.Connect(ctx)
				if err != nil {
					return err
				}
				defer tr.Close()
				var s protocol.StatusResult
				if err := tr.Call(ctx, protocol.MethodStatus, protocol.StatusParams{}, &s, cli.CallOptions{}); err != nil {
					return err
				}
				return c.Emit(&s, func(w io.Writer) { fmt.Fprintf(w, "healthy=%v mode=%s\n", s.Healthy, s.Mode) })
			}})
	})
}

// TestI1_D08_TwoDaemonsOneSurvives：同时启动两个进程，只有一个存活，另一个记日志后以 0 退出（§3.6、§16 F7、D-08）。
func TestI1_D08_TwoDaemonsOneSurvives(t *testing.T) {
	d := newDaemonDirs(t)
	a, b := startDaemon(t, d), startDaemon(t, d)
	var loser, winner *daemonProc
	select {
	case <-a.done:
		loser, winner = a, b
	case <-b.done:
		loser, winner = b, a
	case <-time.After(15 * time.Second):
		t.Fatalf("两个实例都没有退出\nA：%s\nB：%s", a.stderr.String(), b.stderr.String())
	}
	if loser.code != 0 {
		t.Fatalf("落败的实例退出码 = %d：%s", loser.code, loser.stderr.String())
	}
	if !strings.Contains(loser.stderr.String(), "已有 loopbackd 在运行") {
		t.Fatalf("落败的实例没有说明原因：%s", loser.stderr.String())
	}
	c := winner.waitDial(d.Socket)
	c.hello()
	// 第三个实例同样以 0 退出，且没有删掉正在使用的 socket。
	third := startDaemon(t, d)
	if code := third.wait(15 * time.Second); code != 0 {
		t.Fatalf("第三个实例退出码 = %d", code)
	}
	c2 := winner.waitDial(d.Socket)
	if h := c2.hello(); h.Service.Mode != protocol.ModeNormal {
		t.Fatalf("hello = %+v", h)
	}
	c.hello()
	winner.stop()
}

// TestI1_F7_StaleSocketReplaced：上次异常退出留下的 socket 文件在持锁后被删除并重新绑定（§16 F7）。
func TestI1_F7_StaleSocketReplaced(t *testing.T) {
	d := newDaemonDirs(t)
	if err := os.MkdirAll(filepath.Dir(d.Socket), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: d.Socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	ln.Close()
	if fi, err := os.Lstat(d.Socket); err != nil || fi.Mode()&os.ModeSocket == 0 {
		t.Fatalf("残留 socket 没建好：%v %v", fi, err)
	}
	if _, err := net.Dial("unix", d.Socket); err == nil {
		t.Fatal("残留 socket 不应可连")
	}
	p := startDaemon(t, d)
	if h := p.waitDial(d.Socket).hello(); h.Service.Mode != protocol.ModeNormal {
		t.Fatalf("hello = %+v", h)
	}
	p.stop()
	mustNotExist(t, d.Socket)
}

// TestI1_F7_RegularFileKept：socket 路径上是同名的普通文件时不删除它（§16 F7 只删残留的 socket）；
// 正常 socket 用不了，服务改走诊断通道报告原因。
func TestI1_F7_RegularFileKept(t *testing.T) {
	d := newDaemonDirs(t)
	if err := os.MkdirAll(filepath.Dir(d.Socket), 0o700); err != nil {
		t.Fatal(err)
	}
	content := []byte("这不是 socket，不能删\n")
	if err := os.WriteFile(d.Socket, content, 0o600); err != nil {
		t.Fatal(err)
	}
	p := startDaemon(t, d)
	c := p.waitDial(d.diagSocket())
	c.expectDegraded("无法绑定 socket", d.Socket)
	if got, err := os.ReadFile(d.Socket); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("同名普通文件被改动：%q %v", got, err)
	}
	p.stop()
	if got, err := os.ReadFile(d.Socket); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("退出后同名普通文件被改动：%q %v", got, err)
	}
	mustNotExist(t, d.diagSocket())
}

// TestI1_SIGTERM_GracefulRestart：SIGTERM、SIGINT 后有序关闭并以 0 退出：socket 删除、锁释放，可以再次启动，
// 数据（instance_id）保留（§3.6、§16 F5）。
func TestI1_SIGTERM_GracefulRestart(t *testing.T) {
	d := newDaemonDirs(t)
	p := startDaemon(t, d)
	c := p.waitDial(d.Socket)
	first := c.hello()
	idle := p.waitDial(d.Socket) // 一个空闲连接不应阻止关闭

	p.signal(syscall.SIGTERM)
	if err := p.cmd.Process.Signal(syscall.SIGINT); err != nil && !errors.Is(err, os.ErrProcessDone) {
		t.Fatal(err)
	}
	if code := p.wait(15 * time.Second); code != 0 {
		t.Fatalf("SIGTERM 后退出码 = %d", code)
	}
	_ = idle
	mustNotExist(t, d.Socket)
	lock, acquired, err := platform.TryLock(filepath.Join(d.Data, config.LockFile))
	if err != nil || !acquired {
		t.Fatalf("退出后锁没有释放：acquired=%v err=%v", acquired, err)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	if out := p.stderr.String(); out != "" && strings.Contains(out, "panic") {
		t.Fatalf("输出含 panic：%s", out)
	}

	p2 := startDaemon(t, d)
	second := p2.waitDial(d.Socket).hello()
	if first.InstanceID == nil || second.InstanceID == nil || *first.InstanceID != *second.InstanceID {
		t.Fatalf("重启后 instance_id 变了：%v → %v", first.InstanceID, second.InstanceID)
	}
	p2.signal(syscall.SIGINT)
	if code := p2.wait(15 * time.Second); code != 0 {
		t.Fatalf("SIGINT 后退出码 = %d", code)
	}
	mustNotExist(t, d.Socket)
}

func TestI1_F7_SharedExplicitSocket(t *testing.T) {
	first, second := newDaemonDirs(t), newDaemonDirs(t)
	second.Socket = first.Socket
	owner := startDaemon(t, first)
	initial := owner.waitDial(first.Socket).hello()
	if initial.Service.Mode != protocol.ModeNormal || initial.InstanceID == nil {
		t.Fatalf("first hello = %+v", initial)
	}
	verifyOwner := func() {
		t.Helper()
		current := owner.waitDial(first.Socket).hello()
		if current.Service.Mode != protocol.ModeNormal || current.InstanceID == nil || *current.InstanceID != *initial.InstanceID {
			t.Fatalf("shared socket hello = %+v, want first instance", current)
		}
	}
	contender := startDaemon(t, second)
	contender.waitDial(second.diagSocket()).expectDegraded("无法绑定 socket：socket 正被另一个进程使用（" + first.Socket + "）")
	verifyOwner()
	contender.stop()
	verifyOwner()
	owner.stop()
}
