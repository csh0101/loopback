package notify

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// ---- P11 测试环境：真实 store（临时目录）+ core.FakeClock + Pusher 替身（P13 同波，不得调用）----

// p11Loc 是测试用的本地时区（UTC+8，没有夏令时）。
var p11Loc = time.FixedZone("UTC+8", 8*3600)

// p11Local 返回 2026-12-01 起第 day 天本地时间 hh:mm:ss。
func p11Local(day, hh, mm, ss int) time.Time {
	return time.Date(2026, 12, 1+day, hh, mm, ss, 0, p11Loc)
}

type p11Push struct {
	n   protocol.Notify
	seq int64
}

// p11Pusher 是 Pusher 的替身：online 为 false 时表示没有 UI 订阅（返回 false）。
type p11Pusher struct {
	mu     sync.Mutex
	online bool
	got    []p11Push
}

func (f *p11Pusher) PushNotify(n protocol.Notify, seq int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.online {
		return false
	}
	f.got = append(f.got, p11Push{n, seq})
	return true
}

func (f *p11Pusher) setOnline(v bool) { f.mu.Lock(); f.online = v; f.mu.Unlock() }

// take 返回并清空已推送的通知。
func (f *p11Pusher) take() []p11Push {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.got
	f.got = nil
	return out
}

type p11Env struct {
	t   testing.TB
	ctx context.Context
	st  store.Store
	clk *core.FakeClock
	cfg config.Static
	c   *core.Core
	pol *Policy
	pu  *p11Pusher
}

func newP11Env(t testing.TB, start time.Time) *p11Env {
	t.Helper()
	dir := t.TempDir()
	ctx := context.Background()
	st, err := store.Open(ctx, store.Options{Path: filepath.Join(dir, "loopback.db"), BackupDir: filepath.Join(dir, "backups")})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := config.Defaults()
	cfg.Paths.DataDir = dir
	e := &p11Env{t: t, ctx: ctx, st: st, clk: core.NewFakeClock(start, p11Loc), cfg: cfg, pu: &p11Pusher{}}
	e.restart()
	return e
}

// restart 模拟服务重启：重新构造 core 与策略（内存里的队列丢失，只剩数据库）。
func (e *p11Env) restart() {
	e.c = core.New(core.Deps{Store: e.st, Config: e.cfg, Clock: e.clk, Version: "test"})
	e.pol = New(e.c)
	e.c.Notifier = e.pol
	e.c.AddCommitListener(e.pol)
	e.pol.SetPusher(e.pu)
}

func (e *p11Env) write(fn func(tx store.WriteTx) error) store.Commit {
	e.t.Helper()
	c, err := e.st.Write(e.ctx, fn)
	if err != nil {
		e.t.Fatalf("write: %v", err)
	}
	return c
}

func (e *p11Env) read(fn func(tx store.ReadTx) error) {
	e.t.Helper()
	if err := e.st.Read(e.ctx, fn); err != nil {
		e.t.Fatalf("read: %v", err)
	}
}

func (e *p11Env) set(key string, v any) {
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

// newItem 直接插入一条事项。
func (e *p11Env) newItem(state protocol.State, title string) int64 {
	e.t.Helper()
	var seq int64
	e.write(func(tx store.WriteTx) error {
		var err error
		if seq, err = tx.NextItemSeq(); err != nil {
			return err
		}
		now := e.clk.Now()
		src := protocol.SourceIDManual
		return tx.InsertItem(&store.Item{Seq: seq, Kind: protocol.KindTask, State: state, Title: title,
			Origin: protocol.Origin{SourceID: &src, SourceType: protocol.SourceTypeManual, ChannelLabel: "手动记录",
				Trust: protocol.TrustOwner, ContentTrust: protocol.ContentTrustOwner, ReceivedAt: protocol.NewTime(now)},
			Round: 1, CreatedAt: now, UpdatedAt: now, StateEnteredAt: now, GroupEnteredAt: now, Version: 1})
	})
	return seq
}

func (e *p11Env) setState(seq int64, st protocol.State) {
	e.t.Helper()
	e.write(func(tx store.WriteTx) error {
		it, err := tx.Item(seq)
		if err != nil {
			return err
		}
		it.State = st
		it.Version++
		return tx.UpdateItem(it)
	})
}

func (e *p11Env) item(seq int64) *store.Item {
	e.t.Helper()
	var it *store.Item
	e.read(func(tx store.ReadTx) error { var err error; it, err = tx.Item(seq); return err })
	return it
}

// intent 在一个业务事务里登记意图，返回该事务的 cursor。
func (e *p11Env) intent(cat protocol.NotifyCategory, seq int64, key, title string) int64 {
	e.t.Helper()
	var sp *int64
	if seq > 0 {
		sp = &seq
	}
	return e.write(func(tx store.WriteTx) error {
		return e.pol.Intent(e.ctx, tx, core.Intent{Category: cat, ItemSeq: sp, CollapseKey: key, Title: title, Body: "正文"})
	}).Cursor
}

// flush 同步执行推送队列（等价于 Run 消费一轮）。
func (e *p11Env) flush() { e.pol.drain(e.ctx) }

// tick 在一个写事务里执行一次 Policy.Tick（计时器每个周期的 notify 步骤），然后推送。
func (e *p11Env) tick() {
	e.t.Helper()
	e.write(func(tx store.WriteTx) error { return e.pol.Tick(e.ctx, tx, e.clk.Now()) })
	e.flush()
}

func (e *p11Env) at(t time.Time) { e.clk.SetWall(t) }

func (e *p11Env) connect() {
	e.t.Helper()
	e.pu.setOnline(true)
	if err := e.pol.OnUIConnect(e.ctx); err != nil {
		e.t.Fatalf("OnUIConnect: %v", err)
	}
	e.flush()
}

func (e *p11Env) ack(ids ...string) {
	e.t.Helper()
	e.write(func(tx store.WriteTx) error { return e.pol.Ack(e.ctx, tx, ids) })
}

// intents 返回全部意图，按 collapse_key 索引。
func (e *p11Env) intents() map[string]*store.NotifyIntent {
	e.t.Helper()
	out := map[string]*store.NotifyIntent{}
	e.read(func(tx store.ReadTx) error {
		ns, err := tx.ListNotifyIntents(store.NotifyQuery{})
		for _, n := range ns {
			out[n.CollapseKey] = n
		}
		return err
	})
	return out
}

func (e *p11Env) state(key string) store.IntentState {
	e.t.Helper()
	n, ok := e.intents()[key]
	if !ok {
		return ""
	}
	return n.State
}

// summaries 返回全部 summary 意图（按创建顺序）。
func (e *p11Env) summaries() []*store.NotifyIntent {
	e.t.Helper()
	var out []*store.NotifyIntent
	e.read(func(tx store.ReadTx) error {
		ns, err := tx.ListNotifyIntents(store.NotifyQuery{})
		for _, n := range ns {
			if n.Category == protocol.NotifySummary {
				out = append(out, n)
			}
		}
		return err
	})
	return out
}

func (e *p11Env) meta(key string) string {
	e.t.Helper()
	var v string
	e.read(func(tx store.ReadTx) error { var err error; v, _, err = tx.Meta(key); return err })
	return v
}

func p11Titles(ps []p11Push) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.n.Title)
	}
	return out
}
