package timers

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// ---- P10 测试环境：真实 store（临时目录）+ core.FakeClock + 通知、成果服务的替身（P11、P09 同波，不得调用）----

var p10T0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// fakeNotifier 是 P11 Notifier 的替身：按 collapse_key insert-or-ignore 写入意图表（§12.1），记录真正插入的 key。
type fakeNotifier struct {
	clock    core.Clock
	mu       sync.Mutex
	inserted []string
	calls    int
	failKey  string // collapse_key 含这个子串的意图返回错误（模拟某一个事项或客户端持续失败）
}

func (n *fakeNotifier) Intent(_ context.Context, tx store.WriteTx, in core.Intent) error {
	n.mu.Lock()
	fail := n.failKey != "" && strings.Contains(in.CollapseKey, n.failKey)
	n.mu.Unlock()
	if fail {
		return errors.New("injected intent failure")
	}
	ok, err := tx.InsertNotifyIntent(&store.NotifyIntent{ID: "ntf_" + in.CollapseKey, Category: in.Category, ItemSeq: in.ItemSeq,
		CollapseKey: in.CollapseKey, Title: in.Title, Body: in.Body, State: store.IntentPending, CreatedAt: n.clock.Now()})
	if err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls++
	if ok {
		n.inserted = append(n.inserted, in.Category+"|"+in.CollapseKey)
	}
	return nil
}

func (n *fakeNotifier) keys() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.inserted...)
}

// fakeTicker 是 NotifyTicker（P11）的替身。
type fakeTicker struct {
	mu    sync.Mutex
	times []time.Time
	err   error
}

func (f *fakeTicker) Tick(_ context.Context, _ store.WriteTx, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.times = append(f.times, now)
	return f.err
}

func (f *fakeTicker) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.times) }

// fakeExpirer 是 UploadExpirer（P09）的替身：按 AM-006 P01-3 删除 OrphanedAt + undo.window_ms + 60 秒之前作废的成果，
// 文件路径交给待删除表。
type fakeExpirer struct {
	mu     sync.Mutex
	times  []time.Time
	window time.Duration
	err    error
}

func (f *fakeExpirer) ExpireUploads(_ context.Context, tx store.WriteTx, now time.Time) error {
	f.mu.Lock()
	f.times = append(f.times, now)
	err := f.err
	f.mu.Unlock()
	if err != nil {
		return err
	}
	arts, err := tx.ListArtifacts(store.ArtifactQuery{States: []store.ArtifactState{store.ArtifactOrphaned}})
	if err != nil {
		return err
	}
	for _, a := range arts {
		if a.OrphanedAt == nil || now.Before(a.OrphanedAt.Add(f.window+60*time.Second)) {
			continue
		}
		if err := tx.QueueFileDeletion(a.StoredPath); err != nil {
			return err
		}
		if err := tx.DeleteArtifact(a.ID); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeExpirer) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.times) }

// countingWriter 记录 TouchLastSeen 调用（AM-006 P01-1 节流）。
type countingWriter struct {
	mu    sync.Mutex
	inner store.PresenceWriter
	calls map[string]int
}

func (w *countingWriter) TouchLastSeen(ctx context.Context, id string, at time.Time) error {
	w.mu.Lock()
	if w.calls == nil {
		w.calls = map[string]int{}
	}
	w.calls[id]++
	w.mu.Unlock()
	return w.inner.TouchLastSeen(ctx, id, at)
}

func (w *countingWriter) n(id string) int { w.mu.Lock(); defer w.mu.Unlock(); return w.calls[id] }

type env struct {
	t       testing.TB
	ctx     context.Context
	dir     string
	st      store.Store
	clk     *core.FakeClock
	cfg     config.Static
	c       *core.Core
	notes   *fakeNotifier
	ticker  *fakeTicker
	expirer *fakeExpirer
	pres    *Presence
	tm      *Timers

	failCommit atomic.Bool // 为 true 时 store 在 COMMIT 之前失败（事务回滚）
}

const agentID = "cli_ALPHA"

func newEnv(t testing.TB, loc *time.Location) *env {
	t.Helper()
	dir := t.TempDir()
	ctx := context.Background()
	e := &env{}
	st, err := store.Open(ctx, store.Options{Path: filepath.Join(dir, "loopback.db"), BackupDir: filepath.Join(dir, "backups"),
		BeforeCommit: func() error {
			if e.failCommit.Load() {
				return errors.New("injected commit failure")
			}
			return nil
		}})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := config.Defaults()
	cfg.Paths.DataDir = dir
	clk := core.NewFakeClock(p10T0, loc)
	*e = env{t: t, ctx: ctx, dir: dir, st: st, clk: clk, cfg: cfg, notes: &fakeNotifier{clock: clk},
		ticker: &fakeTicker{}, expirer: &fakeExpirer{window: time.Duration(cfg.UndoWindowMS) * time.Millisecond}}
	e.restart()
	e.write(func(tx store.WriteTx) error {
		now := p10T0
		return tx.InsertClient(&store.Client{ID: agentID, Kind: protocol.ClientAgent, Name: "alpha", DisplayName: "Alpha",
			Letter: "A", State: protocol.ClientApproved, TokenHash: "h-alpha", CredentialGen: 1, CreatedAt: now, ApprovedAt: &now})
	})
	return e
}

// restart 模拟服务重启：重新构造 core、Presence、Timers（内存状态全部丢失，只剩数据库）。
func (e *env) restart() {
	e.pres = NewPresence(e.clk, time.Duration(e.cfg.AgentOfflineAfterSeconds)*time.Second)
	e.c = core.New(core.Deps{Store: e.st, Config: e.cfg, Clock: e.clk, Version: "test", Notifier: e.notes, Presence: e.pres,
		Snooze: SnoozeUntil})
	// P12 同波：Clients 用替身，只覆盖计时器调用的 ExpirePending。
	e.c.Clients = &fakeClients{Clients: e.c.Clients}
	e.tm = New(e.c, Deps{Notify: e.ticker, Artifacts: e.expirer, Presence: e.pres})
	e.tm.SetLogger(nil)
}

// fakeClients 是 core.Clients（P12）的替身：ExpirePending 记录调用。
type fakeClients struct {
	core.Clients
	mu    sync.Mutex
	calls int
}

func (f *fakeClients) ExpirePending(context.Context, store.WriteTx, time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return nil
}

func (e *env) write(fn func(tx store.WriteTx) error) store.Commit {
	e.t.Helper()
	c, err := e.st.Write(e.ctx, fn)
	if err != nil {
		e.t.Fatalf("write: %v", err)
	}
	return c
}

func (e *env) read(fn func(tx store.ReadTx) error) {
	e.t.Helper()
	if err := e.st.Read(e.ctx, fn); err != nil {
		e.t.Fatalf("read: %v", err)
	}
}

func (e *env) tick() {
	e.t.Helper()
	if err := e.tm.Tick(e.ctx); err != nil {
		e.t.Fatalf("Tick: %v", err)
	}
}

// startup 执行 Run 启动时的那一次巡检（含保留期清理）。
func (e *env) startup() {
	e.t.Helper()
	if err := errorsJoin(e.tm.tickOnce(e.ctx, true).errs); err != nil {
		e.t.Fatalf("startup tick: %v", err)
	}
}

// awake 让电脑清醒地运行 d，每 step 巡检一次。
func (e *env) awake(d, step time.Duration) {
	e.t.Helper()
	for d > 0 {
		s := min(step, d)
		e.clk.Advance(s)
		e.tick()
		d -= s
	}
}

func (e *env) item(seq int64) *store.Item {
	e.t.Helper()
	var it *store.Item
	e.read(func(tx store.ReadTx) error { var err error; it, err = tx.Item(seq); return err })
	return it
}

func (e *env) client(id string) *store.Client {
	e.t.Helper()
	var c *store.Client
	e.read(func(tx store.ReadTx) error { var err error; c, err = tx.Client(id); return err })
	return c
}

func (e *env) cursor() int64 {
	e.t.Helper()
	var cur int64
	e.read(func(tx store.ReadTx) error { cur = tx.Cursor(); return nil })
	return cur
}

func (e *env) setSetting(key string, v any) {
	e.t.Helper()
	e.write(func(tx store.WriteTx) error {
		s, err := tx.Settings()
		if err != nil {
			return err
		}
		if s == nil {
			s = protocol.Settings{}
		}
		s[key] = v
		return tx.PutSettings(s)
	})
}

// newItem 直接插入一条事项（mutate 在插入前修改字段）。
func (e *env) newItem(kind protocol.Kind, state protocol.State, title string, mutate func(*store.Item)) int64 {
	e.t.Helper()
	var seq int64
	e.write(func(tx store.WriteTx) error {
		var err error
		if seq, err = tx.NextItemSeq(); err != nil {
			return err
		}
		now := e.clk.Now()
		src := protocol.SourceIDManual
		it := &store.Item{Seq: seq, Kind: kind, State: state, Title: title,
			Origin: protocol.Origin{SourceID: &src, SourceType: protocol.SourceTypeManual, ChannelLabel: "手动记录",
				Trust: protocol.TrustOwner, ContentTrust: protocol.ContentTrustOwner, ReceivedAt: protocol.NewTime(now)},
			Round: 1, CreatedAt: now, UpdatedAt: now, StateEnteredAt: now, GroupEnteredAt: now, Version: 1}
		if mutate != nil {
			mutate(it)
		}
		return tx.InsertItem(it)
	})
	return seq
}

func countKeys(keys []string, prefix string) int {
	n := 0
	for _, k := range keys {
		if len(k) >= len(prefix) && k[:len(prefix)] == prefix {
			n++
		}
	}
	return n
}

func errorsJoin(errs []error) error { return errors.Join(errs...) }

func i64(v int64) *int64 { return &v }
