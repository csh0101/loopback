package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// TestI1_OpenUnavailable：权限不足、路径不可访问等非损坏原因返回 ErrUnavailable，不是 ErrCorrupt；
// 原文件保持原样（SPEC §16 F8、AM-006 P01-2）。
func TestI1_OpenUnavailable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 不受文件权限限制")
	}
	ctx := context.Background()
	dir := testDataDir(t)
	opts := testOptions(dir)
	st, err := Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(opts.Path)
	if err != nil {
		t.Fatal(err)
	}

	check := func(name string, o Options) {
		t.Helper()
		s, err := Open(ctx, o)
		if s != nil {
			s.Close()
		}
		if !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrCorrupt) {
			t.Fatalf("%s: err = %v, want ErrUnavailable", name, err)
		}
	}

	// 数据文件不可读。
	if err := os.Chmod(opts.Path, 0); err != nil {
		t.Fatal(err)
	}
	check("file mode 000", opts)
	if err := os.Chmod(opts.Path, 0o600); err != nil {
		t.Fatal(err)
	}

	// 数据目录不可访问。
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	check("dir mode 000", opts)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// 数据目录只读：建不了 -wal、-shm，取不到写锁（不能静默退化为只读打开）。
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	check("dir mode 500", opts)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(opts.Path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("数据文件被改动：err=%v", err)
	}

	// 无法创建父目录、无法创建数据文件。
	ro := filepath.Join(dir, "ro")
	if err := os.Mkdir(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(ro, 0o700) })
	check("mkdir denied", Options{Path: filepath.Join(ro, "sub", "loopback.db")})
	check("create denied", Options{Path: filepath.Join(ro, "loopback.db")})

	// 数据文件的位置是一个目录。
	asDir := filepath.Join(dir, "dir.db")
	if err := os.Mkdir(asDir, 0o700); err != nil {
		t.Fatal(err)
	}
	check("path is a directory", Options{Path: asDir})

	// 路径中间有一段是普通文件。
	check("not a directory", Options{Path: filepath.Join(opts.Path, "loopback.db")})
}

// TestI1_OpenImmutableFile：数据文件不可写（macOS 的 uchg 标志，等同于属于其他用户的文件）时返回 ErrUnavailable，
// 不能以只读方式“正常”打开（AM-006 P01-2）。
func TestI1_OpenImmutableFile(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("chflags 只在 macOS 上可用")
	}
	ctx := context.Background()
	opts := testOptions(testDataDir(t))
	st, err := Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if out, err := exec.Command("chflags", "uchg", opts.Path).CombinedOutput(); err != nil {
		t.Skipf("chflags: %v %s", err, out)
	}
	t.Cleanup(func() { exec.Command("chflags", "nouchg", opts.Path).Run() })
	s, err := Open(ctx, opts)
	if s != nil {
		s.Close()
	}
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}
