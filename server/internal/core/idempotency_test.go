package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// P08 测试环境：真实的 store（临时目录）+ 可注入时钟 + 记录型替身。
// P07（领取）、P09（成果）、P10（搁置时间）在本波仍是空实现，测试用本文件的替身；
// 状态机、租约、可见性与视图投影（P03）用真实实现。

var p8T0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// p8Hook 是 U-05 的注入点：写事务在业务写入之后、COMMIT 之前调用（store.Options.BeforeCommit）。
type p8Hook struct {
	mu sync.Mutex
	fn func() error
}

func (h *p8Hook) BeforeCommit() error {
	h.mu.Lock()
	fn := h.fn
	h.mu.Unlock()
	if fn == nil {
		return nil
	}
	return fn()
}

func (h *p8Hook) set(fn func() error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fn = fn
}

// p8Notifier 是 P11 的替身。
type p8Notifier struct{}

func (p8Notifier) Intent(context.Context, store.WriteTx, Intent) error { return nil }

// p8Artifacts 是 P09 的替身：DropUnattached 把该代已提交的成果标为 orphaned；
// RestoreOrphaned 把它们恢复为 committed 并记录次数（AM-008、AM-010）。
type p8Artifacts struct {
	mu       sync.Mutex
	dropped  int
	restored int
}

func (a *p8Artifacts) Attach(_ context.Context, tx store.WriteTx, item *store.Item, clientID string, ids []string) ([]*store.Artifact, error) {
	var out []*store.Artifact
	for _, id := range ids {
		art, err := tx.Artifact(id)
		if err != nil || art.UploaderClientID != clientID || art.ClaimGen != item.ClaimGen ||
			art.State != store.ArtifactCommitted || art.ItemSeq != item.Seq {
			return nil, protocol.NewError(protocol.CodeArtifactInvalid, "")
		}
		art.State = store.ArtifactAttached
		if err := tx.UpdateArtifact(art); err != nil {
			return nil, err
		}
		out = append(out, art)
	}
	return out, nil
}

func (a *p8Artifacts) DropUnattached(_ context.Context, tx store.WriteTx, item *store.Item, gen int64) error {
	a.mu.Lock()
	a.dropped++
	a.mu.Unlock()
	arts, err := tx.ListArtifacts(store.ArtifactQuery{ItemSeq: item.Seq, ClaimGen: gen,
		States: []store.ArtifactState{store.ArtifactCommitted}})
	if err != nil {
		return err
	}
	now := p8T0
	for _, art := range arts {
		if art.ClaimGen != gen {
			continue
		}
		art.State, art.OrphanedAt = store.ArtifactOrphaned, &now
		if err := tx.UpdateArtifact(art); err != nil {
			return err
		}
	}
	return nil
}

func (a *p8Artifacts) RestoreOrphaned(_ context.Context, tx store.WriteTx, item *store.Item, gen int64) error {
	a.mu.Lock()
	a.restored++
	a.mu.Unlock()
	arts, err := tx.ListArtifacts(store.ArtifactQuery{ItemSeq: item.Seq, ClaimGen: gen,
		States: []store.ArtifactState{store.ArtifactOrphaned}})
	if err != nil {
		return err
	}
	for _, art := range arts {
		if art.ClaimGen != gen || art.Missing {
			continue
		}
		art.State, art.OrphanedAt = store.ArtifactCommitted, nil
		if err := tx.UpdateArtifact(art); err != nil {
			return err
		}
	}
	return nil
}

func (a *p8Artifacts) counts() (dropped, restored int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.dropped, a.restored
}

// p8Snooze 是 P10 SnoozeUntil 的替身（§5.5）。
func p8Snooze(now time.Time, loc *time.Location, opt protocol.SnoozeOption) (*time.Time, string, error) {
	var u time.Time
	var label string
	switch opt {
	case protocol.Snooze10m:
		u, label = now.Add(10*time.Minute), "10 分钟后提醒"
	case protocol.Snooze1h:
		u, label = now.Add(time.Hour), "1 小时后提醒"
	case protocol.SnoozeTonight:
		u, label = now.Add(3*time.Hour), "今晚 20:00 提醒"
	case protocol.SnoozeTomorrow:
		u, label = now.Add(20*time.Hour), "明天 09:00 提醒"
	default:
		return nil, "", protocol.BadRequest("option", "")
	}
	u = u.UTC()
	return &u, label, nil
}

type p8Env struct {
	t    testing.TB
	st   store.Store
	c    *Core
	clk  *FakeClock
	hook *p8Hook
	arts *p8Artifacts
	ids  map[string]string
	ctx  context.Context
}

func newP8(t testing.TB) *p8Env {
	t.Helper()
	dir := t.TempDir()
	ctx := context.Background()
	e := &p8Env{t: t, clk: NewFakeClock(p8T0, nil), hook: &p8Hook{}, arts: &p8Artifacts{},
		ids: map[string]string{}, ctx: ctx}
	st, err := store.Open(ctx, store.Options{Path: filepath.Join(dir, "loopback.db"),
		BackupDir: filepath.Join(dir, "backups"), BeforeCommit: e.hook.BeforeCommit})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	e.st = st
	e.c = New(Deps{Store: st, Config: config.Defaults(), Clock: e.clk, Version: "test",
		Notifier: p8Notifier{}, Artifacts: e.arts, Snooze: p8Snooze})
	e.write(func(tx store.WriteTx) error {
		for _, n := range []string{"alpha", "beta"} {
			id := "cli_" + strings.ToUpper(n)
			e.ids[n] = id
			now := p8T0
			if err := tx.InsertClient(&store.Client{ID: id, Kind: protocol.ClientAgent, Name: n,
				DisplayName: strings.ToUpper(n[:1]) + n[1:], Letter: strings.ToUpper(n[:1]),
				State: protocol.ClientApproved, TokenHash: "h-" + n, CredentialGen: 1,
				CreatedAt: now, ApprovedAt: &now}); err != nil {
				return err
			}
		}
		src := "cli_SRC"
		e.ids["src"] = src
		if err := tx.InsertClient(&store.Client{ID: src, Kind: protocol.ClientSource, Name: "src",
			DisplayName: "脚本", Letter: "S", State: protocol.ClientApproved, TokenHash: "h-src",
			CreatedAt: p8T0}); err != nil {
			return err
		}
		for _, s := range []*store.Source{
			{ID: protocol.SourceIDFeishu, Type: protocol.SourceTypeFeishu, DisplayName: "飞书", Letter: "飞",
				Status: protocol.SourceUnconfigured, StatusSince: p8T0},
			{ID: protocol.SourceIDManual, Type: protocol.SourceTypeManual, DisplayName: "手动记录", Letter: "M",
				Status: protocol.SourceOK, StatusSince: p8T0},
			{ID: protocol.SourceIDCLIPrefix + src, Type: protocol.SourceTypeCLI, DisplayName: "脚本", Letter: "S",
				Status: protocol.SourceOK, StatusSince: p8T0},
		} {
			if err := tx.UpsertSource(s); err != nil {
				return err
			}
		}
		return nil
	})
	return e
}

func (e *p8Env) write(fn func(tx store.WriteTx) error) store.Commit {
	e.t.Helper()
	c, err := e.st.Write(e.ctx, fn)
	if err != nil {
		e.t.Fatalf("write: %v", err)
	}
	return c
}

func (e *p8Env) try(fn func(tx store.WriteTx) error) error {
	_, err := e.st.Write(e.ctx, fn)
	return err
}

func (e *p8Env) read(fn func(tx store.ReadTx) error) {
	e.t.Helper()
	if err := e.st.Read(e.ctx, fn); err != nil {
		e.t.Fatalf("read: %v", err)
	}
}

func (e *p8Env) item(seq int64) *store.Item {
	e.t.Helper()
	var it *store.Item
	e.read(func(tx store.ReadTx) error { var err error; it, err = tx.Item(seq); return err })
	return it
}

func (e *p8Env) countItems() int {
	var n int
	e.read(func(tx store.ReadTx) error {
		items, err := tx.ListItems(store.ItemQuery{})
		n = len(items)
		return err
	})
	return n
}

func (e *p8Env) ui() Principal { return Principal{Role: protocol.RoleUI} }

func (e *p8Env) agent(n string) Principal {
	e.t.Helper()
	var cl *store.Client
	e.read(func(tx store.ReadTx) error { var err error; cl, err = tx.Client(e.ids[n]); return err })
	return Principal{Role: protocol.RoleAgent, Client: cl}
}

func (e *p8Env) source() Principal {
	e.t.Helper()
	var cl *store.Client
	e.read(func(tx store.ReadTx) error { var err error; cl, err = tx.Client(e.ids["src"]); return err })
	return Principal{Role: protocol.RoleSource, Client: cl}
}

// create 建一个待领取（pool）或「我自己」（self）的事项。
func (e *p8Env) create(kind protocol.AssignToKind) int64 {
	e.t.Helper()
	var seq int64
	e.write(func(tx store.WriteTx) error {
		nr, err := e.c.Transitions.CreateManual(e.ctx, tx, e.ui(), &protocol.ItemsCreateParams{
			Title: "写周报", AssignTo: protocol.AssignTo{Kind: kind}})
		if err != nil {
			return err
		}
		seq = nr.Seq
		return nil
	})
	return seq
}

// pushWait 建一个「等待对方」的事项（T25，供 T19 使用）。
func (e *p8Env) pushWait() int64 {
	e.t.Helper()
	var seq int64
	src := protocol.SourceIDCLIPrefix + e.ids["src"]
	e.write(func(tx store.WriteTx) error {
		in := NewSourceItem{Kind: protocol.KindWait, Title: "等待回复", RefKey: "r-wait",
			WaitOnLabel: p8sp("老王"),
			Origin: protocol.Origin{SourceID: &src, SourceType: protocol.SourceTypeCLI, ChannelLabel: "脚本",
				Trust: protocol.TrustThirdParty, ContentTrust: protocol.ContentTrustThirdParty},
			Reason: "cli_push", Actor: e.source().Actor()}
		it, err := e.c.Transitions.CreateFromSource(e.ctx, tx, in)
		if err != nil {
			return err
		}
		seq = it.Seq
		return nil
	})
	return seq
}

// claim 模拟 P07 的 ClaimOnce：可见性 → 资格 → ApplyClaim。
func (e *p8Env) claim(seq int64, who string) string {
	e.t.Helper()
	var lease string
	e.write(func(tx store.WriteTx) error {
		p := e.agent(who)
		it, err := e.c.Visibility.GetVisible(e.ctx, tx, p, p8id(seq), "")
		if err != nil {
			return err
		}
		ok, err := EligibleByRule(tx, it, p.Client)
		if err != nil {
			return err
		}
		if !ok {
			return errNotEligible()
		}
		lease, err = e.c.ApplyClaim(e.ctx, tx, p, it, nil)
		return err
	})
	return lease
}

func (e *p8Env) submit(seq int64, who, lease string) {
	e.t.Helper()
	p := e.agent(who)
	e.write(func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Submit(e.ctx, tx, p, &protocol.TasksSubmitParams{
			TaskID: p8id(seq), Lease: lease, Summary: "做完了"})
		return err
	})
}

// addArtifact 插入一条属于当前代、已提交的成果（U-01、AM-010 的恢复检查）。
func (e *p8Env) addArtifact(seq int64, clientID string) string {
	e.t.Helper()
	id := "art_P08"
	e.write(func(tx store.WriteTx) error {
		it, err := tx.Item(seq)
		if err != nil {
			return err
		}
		return tx.InsertArtifact(&store.Artifact{ID: id, ItemSeq: seq, Round: it.Round, ClaimGen: it.ClaimGen,
			UploaderClientID: clientID, Name: "out.txt", Size: 3, SHA256: "abc", UTI: "public.text",
			OpenPolicy: protocol.OpenRevealOnly, StoredPath: "/tmp/out.txt", State: store.ArtifactCommitted,
			CreatedAt: p8T0})
	})
	return id
}

func (e *p8Env) artifact(id string) *store.Artifact {
	e.t.Helper()
	var art *store.Artifact
	e.read(func(tx store.ReadTx) error { var err error; art, err = tx.Artifact(id); return err })
	return art
}

func (e *p8Env) timeline(seq int64) []store.TimelineEvent {
	e.t.Helper()
	var evs []store.TimelineEvent
	e.read(func(tx store.ReadTx) error { var err error; evs, err = tx.Timeline(seq); return err })
	return evs
}

func (e *p8Env) submissions(seq int64) []store.Submission {
	e.t.Helper()
	var subs []store.Submission
	e.read(func(tx store.ReadTx) error { var err error; subs, err = tx.Submissions(seq, 0); return err })
	return subs
}

func (e *p8Env) activeLease(seq int64) *store.Lease {
	e.t.Helper()
	var l *store.Lease
	e.read(func(tx store.ReadTx) error {
		var err error
		l, err = tx.ActiveLease(seq)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	})
	return l
}

func (e *p8Env) leaseByHash(seq int64, hash string) *store.Lease {
	e.t.Helper()
	var l *store.Lease
	e.read(func(tx store.ReadTx) error { var err error; l, err = tx.LeaseByHash(seq, hash); return err })
	return l
}

func (e *p8Env) agentEvents(seq int64, clientID string) []store.AgentEvent {
	e.t.Helper()
	var evs []store.AgentEvent
	e.read(func(tx store.ReadTx) error {
		var err error
		evs, err = tx.AgentEvents(seq, clientID, 0)
		return err
	})
	return evs
}

func p8i64(v int64) *int64  { return &v }
func p8sp(s string) *string { return &s }
func p8id(seq int64) string { return protocol.FormatItemID(seq) }

// createFn 是 items.create 的业务函数：建事项并返回结果（供 U-05、U-06 统计执行次数）。
func (e *p8Env) createFn(calls *int32) MutationFunc {
	return func(ctx context.Context, tx store.WriteTx) (any, error) {
		atomic.AddInt32(calls, 1)
		it, err := e.c.Transitions.CreateManual(ctx, tx, e.ui(), &protocol.ItemsCreateParams{
			Title: "写周报", AssignTo: protocol.AssignTo{Kind: protocol.AssignToSelf}})
		if err != nil {
			return nil, err
		}
		return &protocol.ItemsCreateResult{ItemID: protocol.Id(it.ID())}, nil
	}
}

// ---- U-05：幂等记录与业务在同一事务 ----

func TestU05_IdempotencySameTransaction(t *testing.T) {
	e := newP8(t)
	const reqID = "req-create-1"
	raw := json.RawMessage(`{"title":"写周报","assign_to":{"kind":"self"}}`)
	info := protocol.LookupMethod(protocol.MethodItemsCreate)
	var calls int32
	fn := e.createFn(&calls)

	// 业务写入之后、提交之前崩溃：整个事务回滚，业务效果与幂等记录都不存在。
	e.hook.set(func() error { return errors.New("injected crash before commit") })
	if _, err := e.c.Mutator.Mutate(e.ctx, e.ui(), info, reqID, raw, fn); err == nil ||
		!strings.Contains(err.Error(), "injected crash") {
		t.Fatalf("注入崩溃后 err = %v", err)
	}
	if n := e.countItems(); n != 0 {
		t.Fatalf("回滚后事项数 = %d，want 0", n)
	}

	// 重放同一个 request_id：重新执行一次（上一次没有留下任何痕迹）。
	e.hook.set(nil)
	out, err := e.c.Mutator.Mutate(e.ctx, e.ui(), info, reqID, raw, fn)
	if err != nil {
		t.Fatalf("重放：%v", err)
	}
	if n := e.countItems(); n != 1 {
		t.Fatalf("重放后事项数 = %d，want 1", n)
	}
	if calls != 2 {
		t.Fatalf("业务执行次数 = %d，want 2（第一次被回滚）", calls)
	}

	// 再次重放：直接返回已存结果，不再执行业务。
	out2, err := e.c.Mutator.Mutate(e.ctx, e.ui(), info, reqID, raw, fn)
	if err != nil {
		t.Fatalf("二次重放：%v", err)
	}
	if calls != 2 {
		t.Fatalf("二次重放又执行了业务，执行次数 = %d", calls)
	}
	if string(out) != string(out2) {
		t.Fatalf("重放结果不一致：%s vs %s", out, out2)
	}
	if n := e.countItems(); n != 1 {
		t.Fatalf("二次重放后事项数 = %d，want 1", n)
	}
}

func TestU05_ConcurrentSameKey(t *testing.T) {
	e := newP8(t)
	const reqID = "req-concurrent"
	raw := json.RawMessage(`{"title":"写周报","assign_to":{"kind":"self"}}`)
	info := protocol.LookupMethod(protocol.MethodItemsCreate)
	var calls int32
	fn := e.createFn(&calls)

	const n = 2
	var wg sync.WaitGroup
	outs := make([]string, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res, err := e.c.Mutator.Mutate(e.ctx, e.ui(), info, reqID, raw, fn)
			outs[i], errs[i] = string(res), err
		}(i)
	}
	wg.Wait()
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("并发请求 %d：%v", i, errs[i])
		}
	}
	if outs[0] != outs[1] {
		t.Fatalf("并发结果不一致：%s vs %s", outs[0], outs[1])
	}
	if calls != 1 {
		t.Fatalf("业务执行次数 = %d，want 1", calls)
	}
	if n := e.countItems(); n != 1 {
		t.Fatalf("事项数 = %d，want 1", n)
	}
}

// ---- U-06：retryable 错误不缓存 ----

func TestU06_RetryableErrorNotCached(t *testing.T) {
	e := newP8(t)
	const reqID = "req-paused"
	raw := json.RawMessage(`{"title":"写周报","assign_to":{"kind":"self"}}`)
	info := protocol.LookupMethod(protocol.MethodItemsCreate)
	var calls int32
	var paused bool
	fn := func(ctx context.Context, tx store.WriteTx) (any, error) {
		atomic.AddInt32(&calls, 1)
		if !paused {
			return nil, protocol.NewError(protocol.CodeServicePaused, "")
		}
		return e.createFn(&calls)(ctx, tx) // 第二次已恢复，正常建事项
	}

	if _, err := e.c.Mutator.Mutate(e.ctx, e.ui(), info, reqID, raw, fn); codeOf(err) != protocol.CodeServicePaused {
		t.Fatalf("第一次 err = %v，want SERVICE_PAUSED", err)
	}
	if n := e.countItems(); n != 0 {
		t.Fatalf("可重试错误后事项数 = %d，want 0", n)
	}

	paused = true
	out, err := e.c.Mutator.Mutate(e.ctx, e.ui(), info, reqID, raw, fn)
	if err != nil {
		t.Fatalf("恢复后重发：%v", err)
	}
	if !strings.Contains(string(out), "item_id") {
		t.Fatalf("恢复后结果 = %s", out)
	}
	if n := e.countItems(); n != 1 {
		t.Fatalf("恢复后事项数 = %d，want 1", n)
	}
}

func TestU06_NonRetryableErrorCached(t *testing.T) {
	e := newP8(t)
	const reqID = "req-notfound"
	raw := json.RawMessage(`{"title":"写周报","assign_to":{"kind":"self"}}`)
	info := protocol.LookupMethod(protocol.MethodItemsCreate)
	var calls int32
	fn := func(ctx context.Context, tx store.WriteTx) (any, error) {
		if _, err := e.createFn(&calls)(ctx, tx); err != nil {
			return nil, err
		}
		return nil, protocol.NewError(protocol.CodeNotFound, "")
	}
	for i := 0; i < 2; i++ {
		if _, err := e.c.Mutator.Mutate(e.ctx, e.ui(), info, reqID, raw, fn); codeOf(err) != protocol.CodeNotFound {
			t.Fatalf("第 %d 次 err = %v，want NOT_FOUND", i+1, err)
		}
	}
	if got := e.countItems(); got != 0 {
		t.Fatalf("cached error committed %d items", got)
	}
	if calls != 1 {
		t.Fatalf("不可重试错误被重放时又执行了业务，执行次数 = %d", calls)
	}
}

// ---- W-08：submit 重放 ----

func TestW08_SubmitReplay(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToPool)
	lease := e.claim(seq, "alpha")
	p := e.agent("alpha")
	info := protocol.LookupMethod(protocol.MethodTasksSubmit)
	raw := json.RawMessage(fmt.Sprintf(`{"task_id":%q,"lease":%q,"summary":"做完了"}`, p8id(seq), lease))
	fn := func(ctx context.Context, tx store.WriteTx) (any, error) {
		it, err := e.c.Transitions.Submit(ctx, tx, p, &protocol.TasksSubmitParams{
			TaskID: p8id(seq), Lease: lease, Summary: "做完了"})
		if err != nil {
			return nil, err
		}
		v, err := e.c.Views.TaskView(ctx, tx, it, p)
		if err != nil {
			return nil, err
		}
		return &protocol.TaskResult{Task: v}, nil
	}
	out1, err := e.c.Mutator.Mutate(e.ctx, p, info, "req-submit", raw, fn)
	if err != nil {
		t.Fatalf("第一次提交：%v", err)
	}
	out2, err := e.c.Mutator.Mutate(e.ctx, p, info, "req-submit", raw, fn)
	if err != nil {
		t.Fatalf("重放提交：%v", err)
	}
	if string(out1) != string(out2) {
		t.Fatalf("重放结果不一致：\n%s\n%s", out1, out2)
	}
	if n := len(e.submissions(seq)); n != 1 {
		t.Fatalf("提交次数 = %d，want 1", n)
	}

	// 同一个 request_id、参数不同：BAD_REQUEST(field=request_id)，且不再执行业务。
	raw2 := json.RawMessage(fmt.Sprintf(`{"task_id":%q,"lease":%q,"summary":"另一份"}`, p8id(seq), lease))
	_, err = e.c.Mutator.Mutate(e.ctx, p, info, "req-submit", raw2, fn)
	wantCode(t, err, protocol.CodeBadRequest)
	if f := idemErrorField(err); f != "request_id" {
		t.Fatalf("details.field = %q，want request_id", f)
	}
	if n := len(e.submissions(seq)); n != 1 {
		t.Fatalf("冲突后提交次数 = %d，want 1", n)
	}
}

// TestU05_ClaimReplayRotatesLease 覆盖 AM-002、AM-008 的重放租约轮换：幂等记录里保存的 lease 为空，
// 重放时签发新租约、旧租约以 reissued 结束，claim_gen 与 version 不变。
func TestU05_ClaimReplayRotatesLease(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToPool)
	p := e.agent("alpha")
	info := protocol.LookupMethod(protocol.MethodTasksClaim)
	raw := json.RawMessage(fmt.Sprintf(`{"task_id":%q}`, p8id(seq)))
	fn := func(ctx context.Context, tx store.WriteTx) (any, error) {
		it, err := tx.Item(seq)
		if err != nil {
			return nil, err
		}
		lease, err := e.c.ApplyClaim(ctx, tx, p, it, nil)
		if err != nil {
			return nil, err
		}
		v, err := e.c.Views.TaskView(ctx, tx, it, p)
		if err != nil {
			return nil, err
		}
		return &protocol.TaskLeaseResult{Task: v, Lease: lease}, nil
	}
	parse := func(raw []byte) (lease, itemID string) {
		t.Helper()
		var res struct {
			Task struct {
				ID string `json:"id"`
			} `json:"task"`
			Lease string `json:"lease"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			t.Fatalf("解析结果：%v", err)
		}
		return res.Lease, res.Task.ID
	}

	out1, err := e.c.Mutator.Mutate(e.ctx, p, info, "req-claim", raw, fn)
	if err != nil {
		t.Fatalf("第一次领取：%v", err)
	}
	l1, _ := parse(out1)
	if l1 == "" {
		t.Fatal("第一次领取没有返回租约")
	}
	first := e.item(seq)
	if first.ClaimGen != 1 {
		t.Fatalf("claim_gen = %d，want 1", first.ClaimGen)
	}

	out2, err := e.c.Mutator.Mutate(e.ctx, p, info, "req-claim", raw, fn)
	if err != nil {
		t.Fatalf("重放领取：%v", err)
	}
	l2, _ := parse(out2)
	if l2 == "" || l2 == l1 {
		t.Fatalf("重放没有轮换租约：l1=%q l2=%q", l1, l2)
	}
	second := e.item(seq)
	if second.ClaimGen != first.ClaimGen {
		t.Fatalf("轮换后 claim_gen = %d，want %d", second.ClaimGen, first.ClaimGen)
	}
	if second.Version != first.Version {
		t.Fatalf("轮换后 version = %d，want %d", second.Version, first.Version)
	}
	if old := e.leaseByHash(seq, HashSecret(l1)); old == nil || old.EndReason == nil ||
		*old.EndReason != protocol.LeaseReissued {
		t.Fatalf("旧租约没有以 reissued 结束：%+v", old)
	}
	if act := e.activeLease(seq); act == nil || act.LeaseHash != HashSecret(l2) {
		t.Fatalf("新租约不是当前有效租约：%+v", act)
	}

	// 幂等记录里不保存租约明文（AM-002）。
	e.read(func(tx store.ReadTx) error {
		rec, err := tx.Idempotency(p.IdemKey(), "req-claim")
		if err != nil {
			t.Fatalf("读幂等记录：%v", err)
		}
		if strings.Contains(string(rec.Result), l1) || !strings.Contains(string(rec.Result), `"lease":""`) {
			t.Fatalf("幂等记录保存了租约明文：%s", rec.Result)
		}
		return nil
	})
}

func idemErrorField(err error) string {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		if f, ok := pe.Details[protocol.DetailField].(string); ok {
			return f
		}
	}
	return ""
}

// TestU05_ReplayAcrossRestart 覆盖“跨重启可重放”（SPEC §5.6）：幂等记录保存在数据库里，
// 服务重启后用同一个 request_id 重放，仍然返回原结果，不重复执行业务。
func TestU05_ReplayAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	path := filepath.Join(dir, "loopback.db")

	open := func() (store.Store, *Core) {
		st, err := store.Open(ctx, store.Options{Path: path, BackupDir: filepath.Join(dir, "backups")})
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		c := New(Deps{Store: st, Config: config.Defaults(), Clock: NewFakeClock(p8T0, nil), Version: "test",
			Notifier: p8Notifier{}, Artifacts: &p8Artifacts{}, Snooze: p8Snooze})
		return st, c
	}
	makeFn := func(c *Core, calls *int32) MutationFunc {
		return func(ctx context.Context, tx store.WriteTx) (any, error) {
			atomic.AddInt32(calls, 1)
			it, err := c.Transitions.CreateManual(ctx, tx, Principal{Role: protocol.RoleUI},
				&protocol.ItemsCreateParams{Title: "写周报", AssignTo: protocol.AssignTo{Kind: protocol.AssignToSelf}})
			if err != nil {
				return nil, err
			}
			return &protocol.ItemsCreateResult{ItemID: protocol.Id(it.ID())}, nil
		}
	}
	raw := json.RawMessage(`{"title":"写周报","assign_to":{"kind":"self"}}`)
	info := protocol.LookupMethod(protocol.MethodItemsCreate)

	st1, c1 := open()
	var calls int32
	out1, err := c1.Mutator.Mutate(ctx, Principal{Role: protocol.RoleUI}, info, "req-restart", raw, makeFn(c1, &calls))
	if err != nil {
		t.Fatalf("第一次请求：%v", err)
	}
	if err := st1.Close(); err != nil {
		t.Fatalf("关闭数据库：%v", err)
	}

	st2, c2 := open()
	defer st2.Close()
	out2, err := c2.Mutator.Mutate(ctx, Principal{Role: protocol.RoleUI}, info, "req-restart", raw, makeFn(c2, &calls))
	if err != nil {
		t.Fatalf("重启后重放：%v", err)
	}
	if string(out1) != string(out2) {
		t.Fatalf("重启后重放结果不一致：%s vs %s", out1, out2)
	}
	if calls != 1 {
		t.Fatalf("重启后重放又执行了业务，执行次数 = %d", calls)
	}
}

// TestU05_ConcurrentClaimSameKey 覆盖 AM-012：同一个 request_id 的两个并发请求里，
// 后执行的那个在自己的写事务里看到前一个已经写好的幂等记录，于是重放而不重复执行业务；
// 发放租约的方法（claim）按 AM-002 轮换租约：结果里的事项相同，租约换成新的。
func TestU05_ConcurrentClaimSameKey(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToPool)
	p := e.agent("alpha")
	info := protocol.LookupMethod(protocol.MethodTasksClaim)
	raw := json.RawMessage(fmt.Sprintf(`{"task_id":%q}`, p8id(seq)))
	var runs int32
	fn := func(ctx context.Context, tx store.WriteTx) (any, error) {
		atomic.AddInt32(&runs, 1)
		it, err := tx.Item(seq)
		if err != nil {
			return nil, err
		}
		lease, err := e.c.ApplyClaim(ctx, tx, p, it, nil)
		if err != nil {
			return nil, err
		}
		v, err := e.c.Views.TaskView(ctx, tx, it, p)
		if err != nil {
			return nil, err
		}
		return &protocol.TaskLeaseResult{Task: v, Lease: lease}, nil
	}

	const n = 2
	var wg sync.WaitGroup
	outs := make([]string, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res, err := e.c.Mutator.Mutate(e.ctx, p, info, "req-claim-concurrent", raw, fn)
			outs[i], errs[i] = string(res), err
		}(i)
	}
	wg.Wait()
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("并发领取 %d：%v", i, errs[i])
		}
	}
	if runs != 1 {
		t.Fatalf("业务执行次数 = %d，want 1", runs)
	}

	type claimRes struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
		Lease string `json:"lease"`
	}
	var res [2]claimRes
	for i := range res {
		if err := json.Unmarshal([]byte(outs[i]), &res[i]); err != nil {
			t.Fatalf("解析结果 %d：%v", i, err)
		}
	}
	if res[0].Task.ID == "" || res[0].Task.ID != res[1].Task.ID {
		t.Fatalf("两个并发结果的事项不同：%q vs %q", res[0].Task.ID, res[1].Task.ID)
	}
	if res[0].Lease == "" || res[1].Lease == "" || res[0].Lease == res[1].Lease {
		t.Fatalf("并发重放没有轮换租约：%q vs %q", res[0].Lease, res[1].Lease)
	}
	it := e.item(seq)
	if it.ClaimGen != 1 {
		t.Fatalf("claim_gen = %d，want 1（业务只执行一次）", it.ClaimGen)
	}
	// 一个租约以 reissued 结束，另一个是当前有效租约。
	ended := 0
	for _, l := range []string{res[0].Lease, res[1].Lease} {
		rec := e.leaseByHash(seq, HashSecret(l))
		if rec != nil && rec.EndReason != nil && *rec.EndReason == protocol.LeaseReissued {
			ended++
		}
	}
	if ended != 1 {
		t.Fatalf("以 reissued 结束的租约数 = %d，want 1", ended)
	}
	if act := e.activeLease(seq); act == nil {
		t.Fatal("轮换后没有有效租约")
	}
}

// TestU05_IdempotencyKeyFormat 覆盖 AM-016：幂等记录一律按 (Principal.IdemKey(), request_id) 写入
// store.IdempotencyRecord；UI 的键为 "ui"，其余为 client_id。可缓存的错误也写在同一键下，
// Uncached 包装的错误不写任何记录。
func TestU05_IdempotencyKeyFormat(t *testing.T) {
	e := newP8(t)
	info := protocol.LookupMethod(protocol.MethodItemsCreate)
	raw := json.RawMessage(`{"title":"写周报","assign_to":{"kind":"self"}}`)

	// UI：键的 client 维度是 "ui"。
	var calls int32
	if _, err := e.c.Mutator.Mutate(e.ctx, e.ui(), info, "req-key-ui", raw, e.createFn(&calls)); err != nil {
		t.Fatalf("UI 变更：%v", err)
	}
	e.read(func(tx store.ReadTx) error {
		if _, err := tx.Idempotency("ui", "req-key-ui"); err != nil {
			t.Fatalf("按 (\"ui\", request_id) 读不到幂等记录：%v", err)
		}
		if _, err := tx.Idempotency("", "req-key-ui"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("空键下不应有记录：%v", err)
		}
		return nil
	})

	// 智能体：键是该客户端的 client_id（用 tasks.claim 验证）。
	seq := e.create(protocol.AssignToPool)
	p := e.agent("alpha")
	claimInfo := protocol.LookupMethod(protocol.MethodTasksClaim)
	claimRaw := json.RawMessage(fmt.Sprintf(`{"task_id":%q}`, p8id(seq)))
	claimFn := func(ctx context.Context, tx store.WriteTx) (any, error) {
		it, err := tx.Item(seq)
		if err != nil {
			return nil, err
		}
		lease, err := e.c.ApplyClaim(ctx, tx, p, it, nil)
		if err != nil {
			return nil, err
		}
		v, err := e.c.Views.TaskView(ctx, tx, it, p)
		if err != nil {
			return nil, err
		}
		return &protocol.TaskLeaseResult{Task: v, Lease: lease}, nil
	}
	if _, err := e.c.Mutator.Mutate(e.ctx, p, claimInfo, "req-key-agent", claimRaw, claimFn); err != nil {
		t.Fatalf("智能体领取：%v", err)
	}
	e.read(func(tx store.ReadTx) error {
		if _, err := tx.Idempotency(p.IdemKey(), "req-key-agent"); err != nil {
			t.Fatalf("按 (client_id, request_id) 读不到幂等记录：%v", err)
		}
		if _, err := tx.Idempotency("ui", "req-key-agent"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("UI 键下不应有智能体的记录：%v", err)
		}
		return nil
	})

	// 可缓存的错误（retryable=false）也写在同一键下。
	cachedFn := func(context.Context, store.WriteTx) (any, error) {
		return nil, protocol.NewError(protocol.CodeNotFound, "")
	}
	if _, err := e.c.Mutator.Mutate(e.ctx, e.ui(), info, "req-key-cached", raw, cachedFn); codeOf(err) != protocol.CodeNotFound {
		t.Fatalf("缓存错误 err = %v", err)
	}
	e.read(func(tx store.ReadTx) error {
		rec, err := tx.Idempotency("ui", "req-key-cached")
		if err != nil {
			t.Fatalf("错误没有写在 (\"ui\", request_id) 下：%v", err)
		}
		if !rec.IsError {
			t.Fatal("缓存记录没有标记为错误")
		}
		return nil
	})

	// Uncached 包装的错误不写记录。
	uncachedFn := func(context.Context, store.WriteTx) (any, error) {
		return nil, Uncached(protocol.NewError(protocol.CodeNoTaskAvailable, ""))
	}
	if _, err := e.c.Mutator.Mutate(e.ctx, e.ui(), info, "req-key-uncached", raw, uncachedFn); codeOf(err) != protocol.CodeNoTaskAvailable {
		t.Fatalf("Uncached err = %v", err)
	}
	e.read(func(tx store.ReadTx) error {
		if _, err := tx.Idempotency("ui", "req-key-uncached"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("Uncached 错误不应写幂等记录：%v", err)
		}
		return nil
	})
}

func TestP08OneTimeCodeNeverCached(t *testing.T) {
	e := newP8(t)
	for _, method := range []protocol.Method{protocol.MethodClientsReissue, protocol.MethodFeishuPairingCode} {
		var calls int
		fn := func(context.Context, store.WriteTx) (any, error) {
			calls++
			return &protocol.CodeResult{Code: fmt.Sprint(calls)}, nil
		}
		info := protocol.LookupMethod(method)
		for i := 0; i < 2; i++ {
			if _, err := e.c.Mutator.Mutate(e.ctx, e.ui(), info, "once", nil, fn); err != nil {
				t.Fatal(err)
			}
		}
		if calls != 2 {
			t.Fatalf("%s repeated code", method)
		}
		e.read(func(tx store.ReadTx) error {
			_, err := tx.Idempotency("ui", "once")
			if !errors.Is(err, store.ErrNotFound) {
				t.Errorf("%s code cache lookup: %v", method, err)
			}
			return nil
		})
	}
}
