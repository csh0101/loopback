package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/store"
)

// TestI1_F8_Degraded：数据库损坏、版本过新、无法访问数据文件、配置非法、ui.token 不合规时进入降级模式：
// hello、status 正常且报告具体原因和路径，其他方法返回 STORAGE_UNAVAILABLE；原文件不被覆盖（§16 F8、§13.2、§18.1）。
func TestI1_F8_Degraded(t *testing.T) {
	dbName := config.DatabaseFile
	cases := []struct {
		name  string
		setup func(t *testing.T, d *daemonDirs) (keep string) // 返回须保持原样的文件
		want  func(d *daemonDirs) []string
	}{
		{"corrupt_db", func(t *testing.T, d *daemonDirs) string {
			p := filepath.Join(d.Data, dbName)
			writeFile(t, p, bytes.Repeat([]byte("这不是 SQLite 数据库。"), 400), 0o600)
			return p
		}, func(d *daemonDirs) []string {
			return []string{"数据文件无法打开", filepath.Join(d.Data, dbName)}
		}},
		{"db_too_new", func(t *testing.T, d *daemonDirs) string {
			p := filepath.Join(d.Data, dbName)
			makeDB(t, p)
			setUserVersion(t, p, store.SchemaVersion+7)
			return p
		}, func(d *daemonDirs) []string {
			return []string{"数据由更新版本的回环创建，请升级", filepath.Join(d.Data, dbName)}
		}},
		{"db_unreadable", func(t *testing.T, d *daemonDirs) string {
			p := filepath.Join(d.Data, dbName)
			makeDB(t, p)
			if err := os.Chmod(p, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(p, 0o600) })
			return ""
		}, func(d *daemonDirs) []string {
			return []string{"无法访问数据目录", filepath.Join(d.Data, dbName)}
		}},
		{"bad_config", func(t *testing.T, d *daemonDirs) string {
			p := filepath.Join(d.Data, config.ConfigFile)
			writeFile(t, p, []byte("[log]\nlevel = \"loud\"\n"), 0o600)
			return p
		}, func(d *daemonDirs) []string {
			return []string{"配置错误", "log.level", filepath.Join(d.Data, config.ConfigFile)}
		}},
		{"ui_token_mode", func(t *testing.T, d *daemonDirs) string {
			p := filepath.Join(d.Data, config.UITokenFile)
			writeFile(t, p, []byte("existing-token"), 0o644)
			return p
		}, func(d *daemonDirs) []string {
			return []string{"paths.ui_token", "权限是 644", filepath.Join(d.Data, config.UITokenFile)}
		}},
		{"ui_token_symlink", func(t *testing.T, d *daemonDirs) string {
			target := filepath.Join(d.Base, "elsewhere.token")
			writeFile(t, target, []byte("elsewhere"), 0o600)
			if err := os.Symlink(target, filepath.Join(d.Data, config.UITokenFile)); err != nil {
				t.Fatal(err)
			}
			return target
		}, func(d *daemonDirs) []string { return []string{"paths.ui_token", "符号链接"} }},
		{"ui_token_directory", func(t *testing.T, d *daemonDirs) string {
			if err := os.Mkdir(filepath.Join(d.Data, config.UITokenFile), 0o700); err != nil {
				t.Fatal(err)
			}
			return ""
		}, func(d *daemonDirs) []string { return []string{"paths.ui_token", "不是普通文件"} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newDaemonDirs(t)
			d.mkData(t)
			keep := tc.setup(t, d)
			var before []byte
			var beforeMode os.FileMode
			if keep != "" {
				before = readFile(t, keep)
				beforeMode = mode(t, keep)
			}
			p := startDaemon(t, d)
			c := p.waitDial(d.Socket) // 降级模式仍绑定正常 socket
			c.expectDegraded(tc.want(d)...)
			mustNotExist(t, d.diagSocket())
			p.stop()
			if keep != "" {
				if !bytes.Equal(readFile(t, keep), before) || mode(t, keep) != beforeMode {
					t.Fatalf("%s 被改动了", keep)
				}
			}
		})
	}
}

// TestI1_AM003_DataDirUnavailable：数据目录不是 0700 时不使用它，改走诊断通道：诊断 socket 可连，状态为降级，
// 原因写明数据目录；正常 socket 不绑定（AM-003 第 1 种情况）。
func TestI1_AM003_DataDirUnavailable(t *testing.T) {
	d := newDaemonDirs(t)
	if err := os.Mkdir(d.Data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d.Data, 0o755); err != nil {
		t.Fatal(err)
	}
	p := startDaemon(t, d)
	c := p.waitDial(d.diagSocket())
	c.expectDegraded("数据目录不可用", "权限是 755", d.Data)
	if h := c.hello(); h.InstanceID != nil {
		t.Fatalf("诊断通道的 instance_id 应为 null：%v", *h.InstanceID)
	}
	if fi, err := os.Lstat(d.diagSocket()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("诊断 socket：%v %v", fi, err)
	}
	if fi, err := os.Lstat(d.Diag); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("诊断目录：%v %v", fi, err)
	}
	mustNotExist(t, d.Socket)
	mustNotExist(t, filepath.Join(d.Data, config.LockFile))
	mustNotExist(t, filepath.Join(d.Data, config.DatabaseFile))

	// 第二个实例：诊断通道已被占用，以 0 退出。
	second := startDaemon(t, d)
	if code := second.wait(15 * time.Second); code != 0 {
		t.Fatalf("第二个实例退出码 = %d：%s", code, second.stderr.String())
	}
	c.hello()
	p.stop()
	mustNotExist(t, d.diagSocket())
}

// TestI1_AM003_DataDirNotCreatable：数据目录无法创建时同样走诊断通道。
func TestI1_AM003_DataDirNotCreatable(t *testing.T) {
	d := newDaemonDirs(t)
	parent := filepath.Join(d.Base, "ro")
	if err := os.Mkdir(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	d.Data = filepath.Join(parent, "data")
	p := startDaemon(t, d)
	p.waitDial(d.diagSocket()).expectDegraded("数据目录不可用", "无法创建", d.Data)
	p.stop()
}

// TestI1_AM003_DiagDirUnsafe：数据目录不可用、诊断目录也不安全时，把原因写到 stderr 与 <诊断目录>.stderr.log，
// 以 78 退出（AM-003）。
func TestI1_AM003_DiagDirUnsafe(t *testing.T) {
	d := newDaemonDirs(t)
	for _, dir := range []string{d.Data, d.Diag} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	p := startDaemon(t, d)
	if code := p.wait(15 * time.Second); code != 78 {
		t.Fatalf("退出码 = %d，want 78；输出：%s", code, p.stderr.String())
	}
	out := p.stderr.String()
	for _, w := range []string{"诊断目录不安全", d.Diag, "数据目录不可用", d.Data} {
		if !strings.Contains(out, w) {
			t.Fatalf("stderr 缺少 %q：%s", w, out)
		}
	}
	logged := string(readFile(t, d.Diag+".stderr.log"))
	if !strings.Contains(logged, "诊断目录不安全") || !strings.Contains(logged, d.Data) {
		t.Fatalf("%s.stderr.log = %q", d.Diag, logged)
	}
	if m := mode(t, d.Diag+".stderr.log"); m.Perm() != 0o600 {
		t.Fatalf("stderr.log mode = %v", m)
	}
	mustNotExist(t, d.diagSocket())
	if m := mode(t, d.Diag); m.Perm() != 0o755 {
		t.Fatalf("诊断目录被改动：%v", m)
	}

	// 诊断目录是符号链接：同样以 78 退出。
	d2 := newDaemonDirs(t)
	if err := os.Mkdir(d2.Data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d2.Data, 0o755); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(d2.Base, "real-diag")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, d2.Diag); err != nil {
		t.Fatal(err)
	}
	p2 := startDaemon(t, d2)
	if code := p2.wait(15 * time.Second); code != 78 {
		t.Fatalf("符号链接：退出码 = %d；输出：%s", code, p2.stderr.String())
	}
	mustNotExist(t, filepath.Join(real, "d.sock"))

	// 诊断目录合规，但 d.sock 是同名普通文件：不删除它，诊断通道无法提供，以 78 退出。
	d3 := newDaemonDirs(t)
	for _, dir := range []string{d3.Data, d3.Diag} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(d3.Data, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, d3.diagSocket(), []byte("keep"), 0o600)
	p3 := startDaemon(t, d3)
	if code := p3.wait(15 * time.Second); code != 78 {
		t.Fatalf("d.sock 是普通文件：退出码 = %d；输出：%s", code, p3.stderr.String())
	}
	if got := string(readFile(t, d3.diagSocket())); got != "keep" {
		t.Fatalf("d.sock 被改动：%q", got)
	}
	if out := p3.stderr.String(); !strings.Contains(out, "无法提供诊断通道") || !strings.Contains(out, d3.diagSocket()) {
		t.Fatalf("stderr：%s", out)
	}
}

// TestI1_AM003_TwoDaemonsDiag：数据目录不可用时同时启动两个进程，只有一个提供诊断通道，另一个以 0 退出（D-08 同理）。
func TestI1_AM003_TwoDaemonsDiag(t *testing.T) {
	for i := 0; i < 5; i++ {
		d := newDaemonDirs(t)
		if err := os.Mkdir(d.Data, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(d.Data, 0o755); err != nil {
			t.Fatal(err)
		}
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
			t.Fatalf("第 %d 轮：落败的实例退出码 = %d：%s", i, loser.code, loser.stderr.String())
		}
		winner.waitDial(d.diagSocket()).expectDegraded("数据目录不可用")
		winner.stop()
	}
}

// TestI1_AM003_FallbackDirUnsafe：数据目录路径过长、socket 回退到 /tmp/loopback-<uid>-<hash>/ 时，回退目录不安全
// （权限不是 0700）则改走诊断通道，原因写明回退目录（§14.1、AM-003 第 2 种情况）。
// 回退目录名由本测试独有的数据目录哈希得出，测试结束时删除。
func TestI1_AM003_FallbackDirUnsafe(t *testing.T) {
	d := newDaemonDirs(t)
	d.Socket = "" // 用默认 socket：<data_dir>/run/loopbackd.sock 超过 103 字节，回退到 /tmp
	d.Data = filepath.Join(d.Base, strings.Repeat("long-data-dir-", 6))
	d.mkData(t)
	if n := len(filepath.Join(d.Data, config.SocketRel)); n <= config.SocketMaxBytes {
		t.Fatalf("数据目录不够长：%d", n)
	}
	paths, err := config.ResolvePaths(config.Env{Getenv: func(k string) string {
		if k == config.EnvDataDir {
			return d.Data
		}
		return ""
	}, Home: d.Home, UID: os.Getuid()})
	if err != nil || !paths.SocketFallback {
		t.Fatalf("paths = %+v, err = %v", paths, err)
	}
	fallback := filepath.Dir(paths.Socket)
	sum := sha256.Sum256([]byte(d.Data))
	if want := "/tmp/loopback-" + strconv.Itoa(os.Getuid()) + "-" + hex.EncodeToString(sum[:4]); fallback != want {
		t.Fatalf("回退目录 = %s, want %s", fallback, want)
	}
	if _, err := os.Lstat(fallback); err == nil {
		t.Fatalf("回退目录 %s 已存在，拒绝改动", fallback)
	}
	if err := os.Mkdir(fallback, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(fallback) })
	if err := os.Chmod(fallback, 0o755); err != nil {
		t.Fatal(err)
	}

	p := startDaemon(t, d)
	c := p.waitDial(d.diagSocket())
	c.expectDegraded("回退目录", fallback, "权限是 755")
	mustNotExist(t, paths.Socket)
	p.stop()

	// 修好回退目录后正常启动，socket 绑定在回退目录里。
	if err := os.Chmod(fallback, 0o700); err != nil {
		t.Fatal(err)
	}
	p2 := startDaemon(t, d)
	c2 := p2.waitDial(paths.Socket)
	if s := c2.status(); !s.Healthy {
		t.Fatalf("status = %+v", s)
	}
	p2.stop()
	mustNotExist(t, paths.Socket)
}

func writeFile(t *testing.T, path string, b []byte, perm os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, b, perm); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, perm); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode()
}

// makeDB 用 store.Open 建一个当前版本的空库并关闭（WAL 已合并回主文件）。
func makeDB(t *testing.T, path string) {
	t.Helper()
	st, err := store.Open(context.Background(), store.Options{Path: path, BackupDir: filepath.Join(filepath.Dir(path), "backups")})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	for _, sfx := range []string{"-wal", "-shm"} {
		if fi, err := os.Stat(path + sfx); err == nil && fi.Size() > 0 && sfx == "-wal" {
			t.Fatalf("%s%s 关闭后仍有内容", path, sfx)
		}
	}
}

// setUserVersion 直接改写 SQLite 文件头里的 user_version（偏移 60，4 字节大端），模拟更新版本的回环创建的数据。
func setUserVersion(t *testing.T, path string, v int) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(v))
	if _, err := f.WriteAt(b[:], 60); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(); err != nil {
		t.Fatal(fmt.Errorf("sync: %w", err))
	}
}
