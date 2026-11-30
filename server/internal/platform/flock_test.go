package platform

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// 子进程模式：模拟 loopbackd 启动时的加锁步骤（§18.1）。拿不到锁以 0 退出；拿到锁后打印 LOCKED，
// 一直持有到 stdin 关闭。
const (
	envFlockHelper = "LOOPBACK_TEST_FLOCK_HELPER"
	envFlockPath   = "LOOPBACK_TEST_FLOCK_PATH"
)

// TestD08Helper 只在子进程里运行（不用 TestMain，避免与同包其他文件冲突）；普通测试运行时直接跳过。
func TestD08Helper(t *testing.T) {
	if os.Getenv(envFlockHelper) != "1" {
		t.Skip("仅作为 D-08 的子进程运行")
	}
	os.Exit(flockHelper(os.Getenv(envFlockPath)))
}

func flockHelper(path string) int {
	lock, acquired, err := TryLock(path)
	if err != nil {
		os.Stderr.WriteString("trylock: " + err.Error() + "\n")
		return 3
	}
	if !acquired {
		os.Stdout.WriteString("BUSY\n")
		return 0 // §3.6、§16 F7：已有实例时以 0 退出
	}
	os.Stdout.WriteString("LOCKED\n")
	_, _ = io.Copy(io.Discard, os.Stdin)
	if err := lock.Release(); err != nil {
		return 4
	}
	return 0
}

type helperProc struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	first chan string
	done  chan error
}

func startHelper(t *testing.T, path string) *helperProc {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestD08Helper$", "-test.count=1")
	cmd.Env = append(os.Environ(), envFlockHelper+"=1", envFlockPath+"="+path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h := &helperProc{cmd: cmd, stdin: stdin, first: make(chan string, 1), done: make(chan error, 1)}
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		h.first <- strings.TrimSpace(line)
		_, _ = io.Copy(io.Discard, stdout)
		h.done <- cmd.Wait()
	}()
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
	})
	return h
}

func (h *helperProc) firstLine(t *testing.T) string {
	t.Helper()
	select {
	case s := <-h.first:
		return s
	case <-time.After(20 * time.Second):
		t.Fatal("子进程 20 秒内没有输出")
		return ""
	}
}

func (h *helperProc) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-h.done:
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("子进程 20 秒内没有退出")
		return nil
	}
}

// D-08：同时启动两个实例，只有一个存活，另一个以 0 退出。
func TestD08_TwoInstancesOneSurvives(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopbackd.lock")
	a := startHelper(t, path)
	b := startHelper(t, path)
	la, lb := a.firstLine(t), b.firstLine(t)

	var holder, loser *helperProc
	switch {
	case la == "LOCKED" && lb == "BUSY":
		holder, loser = a, b
	case la == "BUSY" && lb == "LOCKED":
		holder, loser = b, a
	default:
		t.Fatalf("期望恰好一个 LOCKED、一个 BUSY，实际 %q / %q", la, lb)
	}
	if err := loser.wait(t); err != nil {
		t.Fatalf("没拿到锁的实例应以 0 退出，实际 %v", err)
	}
	select {
	case err := <-holder.done:
		t.Fatalf("持锁实例不应退出，实际 %v", err)
	case <-time.After(200 * time.Millisecond):
	}

	// 持锁实例还活着时，第三个实例同样以 0 退出。
	c := startHelper(t, path)
	if got := c.firstLine(t); got != "BUSY" {
		t.Fatalf("第三个实例应拿不到锁，实际 %q", got)
	}
	if err := c.wait(t); err != nil {
		t.Fatalf("第三个实例应以 0 退出，实际 %v", err)
	}

	_ = holder.stdin.Close()
	if err := holder.wait(t); err != nil {
		t.Fatalf("持锁实例正常释放后应以 0 退出，实际 %v", err)
	}
	d := startHelper(t, path)
	if got := d.firstLine(t); got != "LOCKED" {
		t.Fatalf("前一个实例退出后应能拿到锁，实际 %q", got)
	}
}

// D-08：持锁进程崩溃（SIGKILL）后，内核释放锁，新实例可以启动。
func TestD08_CrashReleasesLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopbackd.lock")
	a := startHelper(t, path)
	if got := a.firstLine(t); got != "LOCKED" {
		t.Fatalf("第一个实例应拿到锁，实际 %q", got)
	}
	if _, ok, err := TryLock(path); err != nil || ok {
		t.Fatalf("本进程应拿不到锁：ok=%v err=%v", ok, err)
	}
	if err := a.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var exitErr *exec.ExitError
	if err := a.wait(t); !errors.As(err, &exitErr) {
		t.Fatalf("期望被杀死，实际 %v", err)
	}
	lock, ok, err := TryLock(path)
	if err != nil || !ok {
		t.Fatalf("崩溃后应能拿到锁：ok=%v err=%v", ok, err)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
}

// D-08：同进程内的第二次加锁同样失败（flock 按打开的文件计）；Release 幂等，释放后可重新加锁。
func TestD08_InProcessLockAndRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopbackd.lock")
	l1, ok, err := TryLock(path)
	if err != nil || !ok {
		t.Fatalf("首次加锁失败：ok=%v err=%v", ok, err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		t.Fatalf("锁文件权限应为 0600，实际 %o", perm)
	}
	if l, ok, err := TryLock(path); err != nil || ok || l != nil {
		t.Fatalf("重复加锁应返回 acquired=false：l=%v ok=%v err=%v", l, ok, err)
	}
	if err := l1.Release(); err != nil {
		t.Fatal(err)
	}
	if err := l1.Release(); err != nil {
		t.Fatalf("重复 Release 应返回 nil，实际 %v", err)
	}
	l2, ok, err := TryLock(path)
	if err != nil || !ok {
		t.Fatalf("释放后应能重新加锁：ok=%v err=%v", ok, err)
	}
	_ = l2.Release()
}

// 锁文件是符号链接时拒绝跟随，返回错误而不是去锁链接目标。
func TestD08_LockFileSymlinkRejected(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "loopbackd.lock")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if l, ok, err := TryLock(path); err == nil || ok || l != nil {
		t.Fatalf("符号链接锁文件应报错：l=%v ok=%v err=%v", l, ok, err)
	}
}

// 目录不存在时返回错误（调用方须先按 §18.1 创建 data_dir）。
func TestD08_MissingDirIsError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "loopbackd.lock")
	if _, ok, err := TryLock(path); err == nil || ok {
		t.Fatalf("目录不存在应报错：ok=%v err=%v", ok, err)
	}
}

func TestD08_RejectFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopbackd.lock")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	if l, ok, err := TryLock(path); err == nil || ok || l != nil {
		t.Fatalf("lock=%v acquired=%v error=%v", l, ok, err)
	}
}
