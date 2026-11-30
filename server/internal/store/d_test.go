package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 子进程模式：TestMain 看到 LOOPBACK_STORE_CHILD 时执行指定动作后直接 os.Exit，不关闭数据库，
// 用来模拟进程在提交前后被终止（D-06），以及留下尚未 checkpoint 的 WAL（D-01）。
const childEnv = "LOOPBACK_STORE_CHILD"

func TestMain(m *testing.M) {
	if action := os.Getenv(childEnv); action != "" {
		os.Exit(runChild(action))
	}
	os.Exit(m.Run())
}

// childMigrations 返回子进程使用的迁移列表（版本由 LOOPBACK_STORE_CHILD_VERSION 指定，默认当前版本）。
func childMigrations() []migration {
	n, _ := strconv.Atoi(os.Getenv("LOOPBACK_STORE_CHILD_VERSION"))
	if n <= len(migrations) {
		return migrations
	}
	return extraMigrations(n)
}

func runChild(action string) int {
	dir := os.Getenv("LOOPBACK_DATA_DIR")
	opts := testOptions(dir)
	title := os.Getenv("LOOPBACK_STORE_CHILD_TITLE")
	switch action {
	case "exit-before-commit":
		opts.BeforeCommit = func() error { os.Exit(42); return nil }
	}
	st, err := openWith(context.Background(), opts, childMigrations())
	if err != nil {
		fmt.Fprintln(os.Stderr, "open:", err)
		return 2
	}
	s := st.(*sqlStore)
	// 关闭自动 checkpoint，保证提交的数据只在 WAL 里（D-01、D-06）。
	if _, err := s.wconn.ExecContext(context.Background(), "PRAGMA wal_autocheckpoint=0"); err != nil {
		fmt.Fprintln(os.Stderr, "autocheckpoint:", err)
		return 2
	}
	switch action {
	case "clear-and-exit":
		st.SetAfterCommit(func(c Commit) {
			if len(c.Changes.RemovedItems) != 30 || len(c.Changes.Items) != 0 {
				os.Exit(2)
			}
			os.Exit(45)
		})
		_, err := st.Write(context.Background(), func(tx WriteTx) error { return tx.ClearAll() })
		fmt.Fprintln(os.Stderr, "clear failed:", err)
		return 2
	case "exit-after-commit":
		st.SetAfterCommit(func(Commit) { os.Exit(43) })
	}
	_, err = st.Write(context.Background(), func(tx WriteTx) error {
		it := sampleItem(title)
		if err := tx.InsertItem(it); err != nil {
			return err
		}
		if err := tx.AppendTimeline(&TimelineEvent{ItemSeq: it.Seq, At: t0, Text: title}); err != nil {
			return err
		}
		if err := tx.AppendAgentEvent(&AgentEvent{ItemSeq: it.Seq, ClientID: "agent", At: t0}); err != nil {
			return err
		}
		if err := tx.PutIdempotency(&IdempotencyRecord{RequestID: "child", ClientKey: "agent", CreatedAt: t0}); err != nil {
			return err
		}
		if _, err := tx.InsertNotifyIntent(&NotifyIntent{ID: "n", CollapseKey: "child", CreatedAt: t0, State: IntentPending}); err != nil {
			return err
		}
		return tx.AppendEventLog(t0, "child "+title)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "write:", err)
		return 2
	}
	// "write-and-exit"：提交后不关闭数据库就退出，WAL 保留未 checkpoint 的帧。
	return 44
}

// runChildProcess 以子进程模式重新执行测试二进制，返回退出码。
func runChildProcess(t *testing.T, dir, action, title string, version int) int {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), childEnv+"="+action, "LOOPBACK_DATA_DIR="+dir,
		"LOOPBACK_STORE_CHILD_TITLE="+title, "LOOPBACK_STORE_CHILD_VERSION="+strconv.Itoa(version))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ee.ExitCode() == 2 {
			t.Fatalf("child failed: %s", stderr.String())
		}
		return ee.ExitCode()
	}
	if err != nil {
		t.Fatalf("child: %v", err)
	}
	return 0
}

// extraMigrations 在正式迁移之后追加若干无害的测试迁移，得到版本 n 的迁移列表（D-01 备份轮转）。
func extraMigrations(n int) []migration {
	migs := append([]migration(nil), migrations...)
	for v := len(migrations) + 1; v <= n; v++ {
		migs = append(migs, migration{name: fmt.Sprintf("test v%d", v),
			up: execAll(fmt.Sprintf("CREATE TABLE test_v%d (x INTEGER)", v))})
	}
	return migs
}

func titlesIn(t *testing.T, path string) []string {
	t.Helper()
	// 用独立的只读连接打开（不经 Open，避免触发迁移或备份）。
	db, err := openRaw(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer db.Close()
	rows, err := db.Query("SELECT title FROM items ORDER BY seq")
	if err != nil {
		t.Fatalf("query %s: %v", path, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func fileHash(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

// TestD01_BackupIncludesWAL：迁移前的备份包含 WAL 中尚未 checkpoint 的事务（SPEC §13.2、D-01）。
func TestD01_BackupIncludesWAL(t *testing.T) {
	dir := testDataDir(t)
	opts := testOptions(dir)
	openTest(t, opts).Close() // 先建库并正常关闭（关闭时 checkpoint），之后只有子进程的事务留在 WAL 里
	if code := runChildProcess(t, dir, "write-and-exit", "只在 WAL 里的事项", SchemaVersion); code != 44 {
		t.Fatalf("child exit %d", code)
	}
	wal, err := os.Stat(opts.Path + "-wal")
	if err != nil || wal.Size() == 0 {
		t.Fatalf("expected non-empty WAL after crash: %v", err)
	}
	// 前提确认：只复制 .db 文件会丢掉这条事项（这正是 §13.2 禁止直接复制的原因）。
	raw := filepath.Join(t.TempDir(), "copy.db")
	b, err := os.ReadFile(opts.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(raw, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := titlesIn(t, raw); len(got) != 0 { // 只复制主文件：表在，但没有这条事项
		t.Fatalf("test premise broken: plain copy already has %v", got)
	}

	opts.Now = func() time.Time { return t0 }
	st, err := openWith(context.Background(), opts, extraMigrations(SchemaVersion+1))
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	defer st.Close()
	names, err := ListBackups(opts.BackupDir)
	if err != nil || len(names) != 1 {
		t.Fatalf("backups = %v, %v", names, err)
	}
	want := fmt.Sprintf("loopback-v%d-%s.db", SchemaVersion, t0.Format(backupTimeLayout))
	if names[0] != want {
		t.Fatalf("backup name %q, want %q", names[0], want)
	}
	backup := filepath.Join(opts.BackupDir, names[0])
	if got := titlesIn(t, backup); len(got) != 1 || got[0] != "只在 WAL 里的事项" {
		t.Fatalf("backup items = %v", got)
	}
	// 备份是完整的单文件数据库：版本是迁移前的版本。
	if v := userVersion(t, backup); v != SchemaVersion {
		t.Fatalf("backup user_version = %d", v)
	}
	if v := userVersion(t, opts.Path); v != SchemaVersion+1 {
		t.Fatalf("migrated user_version = %d", v)
	}
}

func userVersion(t *testing.T, path string) int {
	t.Helper()
	db, err := openRaw(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var v int
	if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// TestD01_BackupRetainsThree：每次迁移前生成一份备份，只保留最近 3 份（SPEC §13.2、D-01）。
func TestD01_BackupRetainsThree(t *testing.T) {
	dir := testDataDir(t)
	opts := testOptions(dir)
	st := openTest(t, opts)
	insertItem(t, st, "a")
	st.Close()
	// 无关文件不受轮转影响。
	if err := os.MkdirAll(opts.BackupDir, 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(opts.BackupDir, "notes.txt")
	if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		o := opts
		o.Now = func() time.Time { return t0.Add(time.Duration(i) * time.Minute) }
		s, err := openWith(context.Background(), o, extraMigrations(SchemaVersion+i))
		if err != nil {
			t.Fatalf("migration %d: %v", i, err)
		}
		s.Close()
	}
	names, err := ListBackups(opts.BackupDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != BackupKeep {
		t.Fatalf("backups = %v", names)
	}
	for i, n := range names {
		v := SchemaVersion + 2 + i // 保留第 3、4、5 次迁移前的备份
		if !strings.HasPrefix(n, fmt.Sprintf("loopback-v%d-", v)) {
			t.Fatalf("backup[%d] = %q, want version %d", i, n, v)
		}
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("unrelated file removed: %v", err)
	}
	// 再次以同一版本打开：不迁移，不生成备份。
	s, err := openWith(context.Background(), opts, extraMigrations(SchemaVersion+5))
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if again, _ := ListBackups(opts.BackupDir); len(again) != BackupKeep || again[2] != names[2] {
		t.Fatalf("backups after plain reopen = %v", again)
	}
}

// TestD01_FreshDatabaseNoBackup：全新的数据库直接建表，不生成备份（SPEC §13.2）。
func TestD01_FreshDatabaseNoBackup(t *testing.T) {
	dir := testDataDir(t)
	openTest(t, testOptions(dir))
	if names, _ := ListBackups(filepath.Join(dir, "backups")); len(names) != 0 {
		t.Fatalf("unexpected backups %v", names)
	}
}

// TestD01_MigrationFailureRollsBack：迁移失败整体回滚，返回 ErrMigration（降级模式），原数据完好（SPEC §13.2、§16 F8、D-01）。
func TestD01_MigrationFailureRollsBack(t *testing.T) {
	dir := testDataDir(t)
	opts := testOptions(dir)
	st := openTest(t, opts)
	insertItem(t, st, "迁移前的事项")
	st.Close()

	bad := append(append([]migration(nil), migrations...),
		migration{name: "ok part", up: execAll(`CREATE TABLE half_done (x INTEGER)`, `INSERT INTO meta(key, value) VALUES ('half', '1')`)},
		migration{name: "broken", up: execAll(`CREATE TABLE broken (`)})
	_, err := openWith(context.Background(), opts, bad)
	if !errors.Is(err, ErrMigration) {
		t.Fatalf("err = %v, want ErrMigration", err)
	}
	if v := userVersion(t, opts.Path); v != SchemaVersion {
		t.Fatalf("user_version after failed migration = %d", v)
	}
	db, err := openRaw(opts.Path)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = 'half_done'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("half migration left table (n=%d, err=%v)", n, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM meta WHERE key = 'half'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("half migration left meta row (n=%d, err=%v)", n, err)
	}
	db.Close()
	// 备份仍然生成了（迁移前），原程序版本照常打开，数据完整。
	if names, _ := ListBackups(opts.BackupDir); len(names) != 1 {
		t.Fatalf("backups = %v", names)
	}
	st = openTest(t, opts)
	mustRead(t, st, func(tx ReadTx) error {
		items, err := tx.ListItems(ItemQuery{})
		if err != nil || len(items) != 1 || items[0].Title != "迁移前的事项" {
			t.Fatalf("items = %v, %v", items, err)
		}
		return nil
	})
}

// TestD02_TooNewRefused：数据库版本高于程序支持的版本时拒绝打开写入，文件保持不变（SPEC §13.2、§16 F8、D-02）。
func TestD02_TooNewRefused(t *testing.T) {
	dir := testDataDir(t)
	opts := testOptions(dir)
	s, err := openWith(context.Background(), opts, extraMigrations(SchemaVersion+1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Write(context.Background(), func(tx WriteTx) error { return tx.InsertItem(sampleItem("新版本写的")) }); err != nil {
		t.Fatal(err)
	}
	s.Close()
	before := fileHash(t, opts.Path)
	info, _ := os.Stat(opts.Path)

	st, err := Open(context.Background(), opts)
	if !errors.Is(err, ErrTooNew) || st != nil {
		t.Fatalf("Open = %v, %v; want ErrTooNew", st, err)
	}
	if after := fileHash(t, opts.Path); after != before {
		t.Fatal("database file modified by refused open")
	}
	if info2, _ := os.Stat(opts.Path); !info2.ModTime().Equal(info.ModTime()) {
		t.Fatal("database mtime changed")
	}
	if names, _ := ListBackups(opts.BackupDir); len(names) != 0 {
		t.Fatalf("refused open produced backups %v", names)
	}
}

// TestD02_CorruptRefused：quick_check 失败或不是数据库时返回 ErrCorrupt，原文件不被覆盖（SPEC §16 F8）。
func TestD02_CorruptRefused(t *testing.T) {
	dir := testDataDir(t)
	opts := testOptions(dir)
	junk := bytes.Repeat([]byte("not a sqlite database "), 400)
	if err := os.WriteFile(opts.Path, junk, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), opts); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("err = %v, want ErrCorrupt", err)
	}
	if b, _ := os.ReadFile(opts.Path); !bytes.Equal(b, junk) {
		t.Fatal("corrupt file was modified")
	}

	// 页面级损坏：正常建库后破坏一个 B 树页。
	dir2 := t.TempDir()
	opts2 := testOptions(dir2)
	st := openTest(t, opts2)
	for i := 0; i < 50; i++ {
		insertItem(t, st, strings.Repeat("x", 200))
	}
	st.Close()
	b, err := os.ReadFile(opts2.Path)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) < 4096*3 {
		t.Fatalf("db too small: %d", len(b))
	}
	for i := 4096 * 2; i < 4096*3; i++ { // 第 3 页整页写乱
		b[i] = 0xA5
	}
	if err := os.WriteFile(opts2.Path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), opts2); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("damaged page: err = %v, want ErrCorrupt", err)
	}
	if after, _ := os.ReadFile(opts2.Path); !bytes.Equal(after, b) {
		t.Fatal("damaged file was modified")
	}
}

// TestD06_KillBeforeCommit：提交前进程终止，重启后这笔事务不存在，cursor 不变，库可正常使用（SPEC §16 F5、D-06）。
func TestD06_KillBeforeCommit(t *testing.T) {
	dir := testDataDir(t)
	opts := testOptions(dir)
	st := openTest(t, opts)
	insertItem(t, st, "已提交")
	st.Close()

	if code := runChildProcess(t, dir, "exit-before-commit", "未提交", SchemaVersion); code != 42 {
		t.Fatalf("child exit %d", code)
	}
	st = openTest(t, opts)
	mustRead(t, st, func(tx ReadTx) error {
		checkCrashRows(t, tx, false)
		items, err := tx.ListItems(ItemQuery{})
		if err != nil || len(items) != 1 || items[0].Title != "已提交" {
			t.Fatalf("items = %+v, %v", items, err)
		}
		if tx.Cursor() != 1 {
			t.Fatalf("cursor = %d, want 1", tx.Cursor())
		}
		if v, _, _ := tx.Meta(MetaNextItemSeq); v != "2" {
			t.Fatalf("next_item_seq = %s", v)
		}
		if log, _ := tx.EventLog(0); len(log) != 0 {
			t.Fatalf("event log = %v", log)
		}
		return nil
	})
	c := mustWrite(t, st, func(tx WriteTx) error { return tx.InsertItem(sampleItem("重启后")) })
	if c.Cursor != 2 {
		t.Fatalf("cursor after restart = %d", c.Cursor)
	}
}

// TestD06_KillAfterCommit：提交后（回调前）进程终止，重启后这笔事务完整存在（SPEC §16 F5、D-06）。
func TestD06_KillAfterCommit(t *testing.T) {
	dir := testDataDir(t)
	opts := testOptions(dir)
	st := openTest(t, opts)
	insertItem(t, st, "第一条")
	st.Close()

	if code := runChildProcess(t, dir, "exit-after-commit", "第二条", SchemaVersion); code != 43 {
		t.Fatalf("child exit %d", code)
	}
	st = openTest(t, opts)
	mustRead(t, st, func(tx ReadTx) error {
		checkCrashRows(t, tx, true)
		items, err := tx.ListItems(ItemQuery{})
		if err != nil || len(items) != 2 || items[1].Title != "第二条" || items[1].Seq != 2 {
			t.Fatalf("items = %+v, %v", items, err)
		}
		if tx.Cursor() != 2 {
			t.Fatalf("cursor = %d, want 2", tx.Cursor())
		}
		log, _ := tx.EventLog(0)
		if len(log) != 1 || log[0].Text != "child 第二条" {
			t.Fatalf("event log = %v", log)
		}
		return nil
	})
	if c := mustWrite(t, st, func(tx WriteTx) error { return tx.InsertItem(sampleItem("第三条")) }); c.Cursor != 3 {
		t.Fatalf("cursor = %d", c.Cursor)
	}
}

// TestD01_BackupSurvivesClockRollback：时钟回拨后生成的备份按版本排序，不会被当作最旧的立即删除（SPEC §13.2）。
func TestD01_BackupSurvivesClockRollback(t *testing.T) {
	dir := testDataDir(t)
	opts := testOptions(dir)
	openTest(t, opts).Close()
	for i := 1; i <= 4; i++ {
		o := opts
		at := t0.Add(time.Duration(i) * time.Hour)
		if i == 4 {
			at = t0.Add(-24 * time.Hour) // 回拨
		}
		o.Now = func() time.Time { return at }
		s, err := openWith(context.Background(), o, extraMigrations(SchemaVersion+i))
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
	}
	names, _ := ListBackups(opts.BackupDir)
	want := fmt.Sprintf("loopback-v%d-%s.db", SchemaVersion+3, t0.Add(-24*time.Hour).Format(backupTimeLayout))
	if len(names) != BackupKeep || names[len(names)-1] != want {
		t.Fatalf("backups = %v, want newest %s", names, want)
	}
}

func TestD01_RepeatedMigrationKeepsLatestThree(t *testing.T) {
	dir := testDataDir(t)
	opts := testOptions(dir)
	openTest(t, opts).Close()
	for i := 1; i <= 2; i++ { // 两次成功迁移：留下 v1、v2 的备份
		o := opts
		at := t0.Add(time.Duration(i) * time.Hour)
		o.Now = func() time.Time { return at }
		s, err := openWith(context.Background(), o, extraMigrations(SchemaVersion+i))
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
	}
	bad := append(extraMigrations(SchemaVersion+2), migration{name: "broken", up: execAll(`CREATE TABLE broken (`)})
	for i := 0; i < 4; i++ {
		o := opts
		at := t0.Add(time.Duration(10+i) * time.Hour)
		o.Now = func() time.Time { return at }
		if _, err := openWith(context.Background(), o, bad); !errors.Is(err, ErrMigration) {
			t.Fatalf("err = %v", err)
		}
	}
	names, _ := ListBackups(opts.BackupDir)
	if len(names) != 3 {
		t.Fatalf("backups = %v", names)
	}
	for i, n := range names {
		if !strings.Contains(n, t0.Add(time.Duration(11+i)*time.Hour).Format(backupTimeLayout)) {
			t.Fatalf("backups = %v", names)
		}
	}
	if !strings.Contains(names[2], t0.Add(13*time.Hour).Format(backupTimeLayout)) {
		t.Fatalf("latest failed-attempt backup not kept: %v", names)
	}
}

func checkCrashRows(t *testing.T, tx ReadTx, committed bool) {
	t.Helper()
	timeline, err := tx.Timeline(2)
	if err != nil || len(timeline) != boolInt(committed) || committed && timeline[0].Cursor != tx.Cursor() {
		t.Fatalf("timeline: %v %v", timeline, err)
	}
	events, err := tx.AgentEvents(2, "agent", 0)
	if err != nil || len(events) != boolInt(committed) || committed && events[0].Cursor != tx.Cursor() {
		t.Fatalf("agent events: %v %v", events, err)
	}
	_, idemErr := tx.Idempotency("agent", "child")
	_, notifyErr := tx.NotifyIntent("n")
	for _, err := range []error{idemErr, notifyErr} {
		if committed && err != nil || !committed && !errors.Is(err, ErrNotFound) {
			t.Fatalf("related record: committed=%v, err=%v", committed, err)
		}
	}
}

func TestD02_UncheckpointedNewerVersion(t *testing.T) {
	dir := testDataDir(t)
	opts := testOptions(dir)
	openTest(t, opts).Close()
	if code := runChildProcess(t, dir, "write-and-exit", "future", SchemaVersion+1); code != 44 {
		t.Fatal(code)
	}
	files := []string{opts.Path, opts.Path + "-wal"}
	before := [][32]byte{fileHash(t, files[0]), fileHash(t, files[1])}
	if st, err := Open(context.Background(), opts); !errors.Is(err, ErrTooNew) || st != nil {
		t.Fatalf("Open: %v %v", st, err)
	}
	for i, p := range files {
		if fileHash(t, p) != before[i] {
			t.Fatalf("modified %s", p)
		}
	}
}
