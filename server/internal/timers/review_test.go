package timers

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// §18.7：步骤内部按事项隔离——一个事项的意图持续失败，其他到点的搁置、remind24 照常处理。
func TestN01_PerItemIsolation(t *testing.T) {
	e := newEnv(t, nil)
	e.startup()
	bad := e.newItem(protocol.KindSelf, protocol.StateTodo, "坏的", nil)
	good := e.newItem(protocol.KindSelf, protocol.StateTodo, "好的", nil)
	e.snooze(bad, protocol.Snooze10m)
	e.snooze(good, protocol.Snooze10m)
	rBad := e.newItem(protocol.KindTask, protocol.StateAwaitingReview, "坏的验收", nil)
	rGood := e.newItem(protocol.KindTask, protocol.StateAwaitingReview, "好的验收", nil)
	e.notes.failKey = protocol.FormatItemID(bad) + ":"
	e.clk.Advance(25 * time.Hour)
	if err := e.tm.Tick(e.ctx); err == nil || !strings.Contains(err.Error(), protocol.FormatItemID(bad)) {
		t.Fatalf("Tick err = %v", err)
	}
	if e.item(good).State != protocol.StateTodo || e.item(bad).State != protocol.StateSnoozed {
		t.Fatalf("good=%s bad=%s", e.item(good).State, e.item(bad).State)
	}
	if e.item(rGood).RemindedRound != 1 || e.item(rBad).RemindedRound != 1 {
		t.Fatal("remind24 not applied")
	}
	// remind24 也按事项隔离。
	e.notes.failKey = "remind24:" + protocol.FormatItemID(rBad)
	e.write(func(tx store.WriteTx) error {
		for _, s := range []int64{rBad, rGood} {
			it, err := tx.Item(s)
			if err != nil {
				return err
			}
			it.Round = 2
			if err := tx.UpdateItem(it); err != nil {
				return err
			}
		}
		return nil
	})
	_ = e.tm.Tick(e.ctx)
	if e.item(rGood).RemindedRound != 2 || e.item(rBad).RemindedRound != 1 {
		t.Fatalf("remind24 isolation: good=%d bad=%d", e.item(rGood).RemindedRound, e.item(rBad).RemindedRound)
	}
	e.notes.failKey = ""
	e.tick()
	if e.item(bad).State != protocol.StateTodo || e.item(rBad).RemindedRound != 2 {
		t.Fatal("failed items not retried")
	}
}

// N-07：按客户端隔离——A 的离线通知持续失败，B 的上线、下线照常持久化，新一段离线照常通知。
func TestN07_PerClientIsolation(t *testing.T) {
	e := newEnv(t, nil)
	const b = "cli_BETA"
	e.write(func(tx store.WriteTx) error {
		now := e.clk.Now()
		return tx.InsertClient(&store.Client{ID: b, Kind: protocol.ClientAgent, Name: "beta", DisplayName: "Beta", Letter: "B",
			State: protocol.ClientApproved, TokenHash: "h-beta", CredentialGen: 1, CreatedAt: now, ApprovedAt: &now})
	})
	for _, id := range []string{agentID, b} {
		id := id
		e.newItem(protocol.KindTask, protocol.StateInProgress, id, func(it *store.Item) { it.HolderClientID = &id })
		e.pres.Touch(id)
	}
	e.notes.failKey = "offline:" + agentID
	e.startup()
	e.awakeLoose(45 * time.Minute)
	if got := e.notes.keys(); len(got) != 1 || !strings.Contains(got[0], b) {
		t.Fatalf("intents = %v", got)
	}
	first := *e.client(b).OfflineSince
	e.pres.Touch(b)
	_ = e.tm.Tick(e.ctx)
	if e.client(b).OfflineSince != nil {
		t.Fatal("B's return not persisted")
	}
	e.awakeLoose(45 * time.Minute)
	got := e.notes.keys()
	if len(got) != 2 || strings.Contains(got[1], protocol.NewTime(first).String()) {
		t.Fatalf("second episode intents = %v", got)
	}
	if c := e.client(agentID); c.OfflineSince == nil || c.OfflineNotified {
		t.Fatalf("A = %+v", c)
	}
}

// §15：持续失败的步骤只记一次 WARN；每分钟才执行的步骤在没执行的周期不算“恢复”；真正成功后记一次 INFO。
func TestN01_ReportDedup(t *testing.T) {
	e := newEnv(t, nil)
	var buf bytes.Buffer
	var mu sync.Mutex
	e.tm.SetLogger(slog.New(slog.NewTextHandler(&lockedWriter{w: &buf, mu: &mu}, nil)))
	e.expirer.err = errors.New("uploads broken")
	ctx := e.ctx
	e.tm.report(ctx, e.tm.tickOnce(ctx, true))
	for i := 0; i < 60; i++ {
		e.clk.Advance(5 * time.Second)
		e.tm.report(ctx, e.tm.tickOnce(ctx, false))
	}
	mu.Lock()
	out := buf.String()
	mu.Unlock()
	if strings.Count(out, "level=WARN") != 1 || strings.Contains(out, "level=INFO") {
		t.Fatalf("log while failing:\n%s", out)
	}
	e.expirer.err = nil
	for i := 0; i < 15; i++ {
		e.clk.Advance(5 * time.Second)
		e.tm.report(ctx, e.tm.tickOnce(ctx, false))
	}
	mu.Lock()
	out = buf.String()
	mu.Unlock()
	if strings.Count(out, "level=WARN") != 1 || strings.Count(out, "level=INFO") != 1 || !strings.Contains(out, "step=uploads") {
		t.Fatalf("log after recovery:\n%s", out)
	}
}

type lockedWriter struct {
	w  *bytes.Buffer
	mu *sync.Mutex
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// D-03：时钟回拨后重启，启动时的那一次清理不会把持久化的下次时间往回挪，当天已执行过的 03:30 不再执行。
func TestD03_StartupAfterRollback(t *testing.T) {
	sh := mustLoc(t, "Asia/Shanghai")
	e := newEnv(t, sh)
	e.startup()
	slot := e.nextRetention() // 12-02 03:30
	e.clk.SetWall(slot)
	e.tick()
	after := e.nextRetention() // 12-03 03:30
	if !after.Equal(slot.Add(24 * time.Hour)) {
		t.Fatalf("next = %v", after.In(sh))
	}
	e.clk.SetWall(slot.Add(-30 * time.Minute))
	e.restart()
	e.startup()
	if got := e.nextRetention(); !got.Equal(after) {
		t.Fatalf("startup after rollback moved next to %v", got.In(sh))
	}
	closedAt := e.clk.Now().Add(-31 * 24 * time.Hour)
	victim := e.newItem(protocol.KindSelf, protocol.StateDone, "x", func(it *store.Item) {
		r := protocol.CloseAccepted
		it.ClosedAt, it.CloseReason = &closedAt, &r
	})
	e.clk.SetWall(slot.Add(time.Minute))
	e.tick()
	if !e.exists(victim) {
		t.Fatal("03:30 ran again after rollback + restart")
	}
}

// §13.4：启动时的那一次清理没成功（事务失败）时，在后续周期补上。
func TestD03_StartupRetentionRetried(t *testing.T) {
	e := newEnv(t, nil)
	e.failCommit.Store(true)
	if errs := e.tm.tickOnce(e.ctx, true).errs; len(errs) == 0 {
		t.Fatal("expected failure")
	}
	e.failCommit.Store(false)
	e.read(func(tx store.ReadTx) error {
		if _, ok, _ := tx.Meta(store.MetaNextRetentionAt); ok {
			t.Error("retention recorded although commit failed")
		}
		return nil
	})
	e.tick()
	if e.nextRetention().IsZero() {
		t.Fatal("startup retention not retried")
	}
}

// deletingExpirer 是实现了 DeletePendingFiles 的 P09 替身（AM-011）：ExpireUploads 在事务里登记一个文件，
// DeletePendingFiles 记录调用时能否在已提交的数据里看到这个登记。
type deletingExpirer struct {
	dataDir string
	mu      sync.Mutex
	n       int
	calls   int
	seen    []bool // 每次调用时，最近一次登记是否已提交可见
	last    string
	quiet   bool // 为 true 时 ExpireUploads 什么都不写
	st      store.Store
	err     error
}

func (d *deletingExpirer) ExpireUploads(_ context.Context, tx store.WriteTx, _ time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.quiet {
		return nil
	}
	d.n++
	d.last = filepath.Join(d.dataDir, "uploads", "u"+strings.Repeat("x", d.n)+".part")
	return tx.QueueFileDeletion(d.last)
}

func (d *deletingExpirer) DeletePendingFiles(ctx context.Context) error {
	d.mu.Lock()
	last := d.last
	d.mu.Unlock()
	visible := false
	if err := d.st.Read(ctx, func(tx store.ReadTx) error {
		ps, err := tx.PendingFileDeletions()
		for _, p := range ps {
			visible = visible || p == last
		}
		return err
	}); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls++
	d.seen = append(d.seen, visible)
	return d.err
}

// AM-011：每次巡检的写事务成功提交后调用成果服务的 DeletePendingFiles；事务失败或回滚时不调用；出错只记日志。
func TestAM011_DeletePendingFilesAfterCommit(t *testing.T) {
	e := newEnv(t, nil)
	d := &deletingExpirer{dataDir: e.dir, st: e.st}
	e.tm = New(e.c, Deps{Notify: e.ticker, Artifacts: d, Presence: e.pres})
	e.tm.SetLogger(nil)
	e.startup()
	if d.calls != 1 || !d.seen[0] {
		t.Fatalf("calls=%d seen=%v", d.calls, d.seen)
	}
	// 写事务失败：不调用。
	e.failCommit.Store(true)
	e.clk.Advance(HousekeepInterval)
	if err := e.tm.Tick(e.ctx); err == nil {
		t.Fatal("expected commit failure")
	}
	if d.calls != 1 {
		t.Fatalf("DeletePendingFiles called after failed commit (%d)", d.calls)
	}
	e.failCommit.Store(false)
	e.tick()
	if d.calls != 2 || !d.seen[1] {
		t.Fatalf("calls=%d seen=%v", d.calls, d.seen)
	}
	// 没有任何写入的周期（事务回滚）：不调用。
	d.mu.Lock()
	d.quiet = true
	d.mu.Unlock()
	e.awake(5*time.Minute, 5*time.Second)
	if d.calls != 2 {
		t.Fatalf("DeletePendingFiles called on rolled-back ticks (%d)", d.calls)
	}
	// 出错只记日志，后续巡检照常。
	d.mu.Lock()
	d.quiet, d.err = false, errors.New("disk busy")
	d.mu.Unlock()
	e.clk.Advance(HousekeepInterval)
	err := e.tm.Tick(e.ctx)
	if err == nil || !strings.Contains(err.Error(), "artifact_files") {
		t.Fatalf("Tick err = %v", err)
	}
	seq := e.newItem(protocol.KindSelf, protocol.StateTodo, "x", nil)
	e.snooze(seq, protocol.Snooze10m)
	e.clk.Advance(11 * time.Minute)
	_ = e.tm.Tick(e.ctx)
	if e.item(seq).State != protocol.StateTodo {
		t.Fatal("tick stopped working after DeletePendingFiles error")
	}
	// 没实现该接口的成果服务直接跳过（其余测试里的 fakeExpirer 即是）。
	var _ UploadExpirer = &fakeExpirer{}
	if _, ok := any(&fakeExpirer{}).(pendingFileDeleter); ok {
		t.Fatal("fakeExpirer unexpectedly implements DeletePendingFiles")
	}
}

// panickyTicker 模拟其他包里的缺陷。
type panickyTicker struct{ on bool }

func (p *panickyTicker) Tick(context.Context, store.WriteTx, time.Time) error {
	if p.on {
		panic("boom")
	}
	return nil
}

// 库代码不 panic：被调用的服务 panic 时巡检只报错，服务不崩溃，之后照常运行。
func TestN01_PanicRecovered(t *testing.T) {
	e := newEnv(t, nil)
	pt := &panickyTicker{on: true}
	e.tm = New(e.c, Deps{Notify: pt, Artifacts: e.expirer, Presence: e.pres})
	e.tm.SetLogger(nil)
	if err := e.tm.Tick(e.ctx); err == nil || !strings.Contains(err.Error(), "panic") {
		t.Fatalf("Tick err = %v", err)
	}
	pt.on = false
	seq := e.newItem(protocol.KindSelf, protocol.StateTodo, "x", nil)
	e.snooze(seq, protocol.Snooze10m)
	e.clk.Advance(11 * time.Minute)
	e.tick()
	if e.item(seq).State != protocol.StateTodo {
		t.Fatal("not working after panic")
	}
}

// §18.7 broadcast presence changes：本进程第一次巡检把全部已批准的智能体登记为有变化（App 拿到正确的在线状态）。
func TestN07_FirstTickBroadcastsPresence(t *testing.T) {
	e := newEnv(t, nil)
	var mu sync.Mutex
	var clients []map[string]bool
	e.st.SetAfterCommit(func(c store.Commit) {
		mu.Lock()
		defer mu.Unlock()
		clients = append(clients, c.Changes.Clients)
	})
	e.pres.Touch(agentID)
	e.write(func(tx store.WriteTx) error { return nil }) // 基线
	e.startup()
	e.tick()
	mu.Lock()
	defer mu.Unlock()
	n := 0
	for _, cs := range clients {
		if cs[agentID] {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("client.upserted commits for agent = %d (%v)", n, clients)
	}
}

// §13.4：待删除表里不在 artifacts/、uploads/ 之内的路径（数据库、备份、经符号链接逃出的路径）不删除，也不丢登记。
func TestD03_DrainOnlyArtifactDirs(t *testing.T) {
	e := newEnv(t, nil)
	e.startup()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(e.dir, "artifacts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(e.dir, "artifacts", "link")); err != nil {
		t.Fatal(err)
	}
	escaped := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(escaped, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(e.dir, "backups", "b.db")
	if err := os.MkdirAll(filepath.Dir(backup), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backup, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(e.dir, "uploads", "nope", "gone.part")
	db := filepath.Join(e.dir, "loopback.db")
	e.write(func(tx store.WriteTx) error {
		for _, p := range []string{filepath.Join(e.dir, "artifacts", "link", "secret.txt"), backup, db, gone, "../x"} {
			if err := tx.QueueFileDeletion(p); err != nil {
				return err
			}
		}
		return nil
	})
	e.tm.housekept = false
	e.tick()
	for _, p := range []string{escaped, backup, db} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s deleted: %v", p, err)
		}
	}
	var pending []string
	e.read(func(tx store.ReadTx) error { var err error; pending, err = tx.PendingFileDeletions(); return err })
	if len(pending) != 4 || containsStr(pending, gone) {
		t.Fatalf("pending = %v", pending)
	}
}

func containsStr(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// awakeLoose 与 awake 相同（每分钟巡检一次），但不要求巡检成功。
func (e *env) awakeLoose(d time.Duration) {
	for ; d > 0; d -= time.Minute {
		e.clk.Advance(time.Minute)
		_ = e.tm.Tick(e.ctx)
	}
}
