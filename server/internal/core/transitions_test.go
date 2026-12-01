package core

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// ---- P03 测试环境：真实的 store（临时目录）+ 可注入时钟 + 记录型注入依赖 ----

var p3T0 = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

// p3Notifier 记录通知意图（P11 的替身）。
type p3Notifier struct{ got []Intent }

func (n *p3Notifier) Intent(_ context.Context, _ store.WriteTx, in Intent) error {
	n.got = append(n.got, in)
	return nil
}

func (n *p3Notifier) keys() []string {
	var out []string
	for _, i := range n.got {
		out = append(out, i.Category+"|"+i.CollapseKey)
	}
	return out
}

// p3Artifacts 是 P09 的替身：Attach 按 §18.5 校验；DropUnattached 把该代 committed 的成果标为 orphaned（P00-21）。
type p3Artifacts struct{ drops []string }

func (a *p3Artifacts) Attach(_ context.Context, tx store.WriteTx, item *store.Item, clientID string, ids []string) ([]*store.Artifact, error) {
	var out []*store.Artifact
	for _, id := range ids {
		art, err := tx.Artifact(id)
		if err != nil || art.UploaderClientID != clientID || art.ClaimGen != item.ClaimGen || art.State != store.ArtifactCommitted ||
			art.ItemSeq != item.Seq {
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

func (a *p3Artifacts) DropUnattached(_ context.Context, tx store.WriteTx, item *store.Item, gen int64) error {
	a.drops = append(a.drops, fmt.Sprintf("%d@%d", item.Seq, gen))
	arts, err := tx.ListArtifacts(store.ArtifactQuery{ItemSeq: item.Seq, ClaimGen: gen,
		States: []store.ArtifactState{store.ArtifactCommitted}})
	if err != nil {
		return err
	}
	for _, art := range arts {
		if art.ClaimGen != gen {
			continue
		}
		art.State = store.ArtifactOrphaned
		if err := tx.UpdateArtifact(art); err != nil {
			return err
		}
	}
	return nil
}

func (a *p3Artifacts) RestoreOrphaned(_ context.Context, tx store.WriteTx, item *store.Item, gen int64) error {
	arts, err := tx.ListArtifacts(store.ArtifactQuery{ItemSeq: item.Seq, ClaimGen: gen, States: []store.ArtifactState{store.ArtifactOrphaned}})
	if err != nil {
		return err
	}
	for _, art := range arts {
		if art.ClaimGen == gen && !art.Missing {
			art.State = store.ArtifactCommitted
			if err := tx.UpdateArtifact(art); err != nil {
				return err
			}
		}
	}
	return nil
}

// p3Snooze 是 P10 SnoozeUntil 的替身（§5.5）：本地时区，19:50 之后不提供 tonight。
func p3Snooze(now time.Time, loc *time.Location, opt protocol.SnoozeOption) (*time.Time, string, error) {
	l := now.In(loc)
	var u time.Time
	var label string
	switch opt {
	case protocol.Snooze10m:
		u = now.Add(10 * time.Minute)
		label = "10 分钟后提醒 · " + u.In(loc).Format("15:04")
	case protocol.Snooze1h:
		u = now.Add(time.Hour)
		label = "1 小时后提醒 · " + u.In(loc).Format("15:04")
	case protocol.SnoozeTonight:
		if l.Hour() > 19 || (l.Hour() == 19 && l.Minute() >= 50) {
			return nil, "", protocol.BadRequest("option", "已过 19:50")
		}
		u = time.Date(l.Year(), l.Month(), l.Day(), 20, 0, 0, 0, loc)
		label = "今晚 20:00 提醒"
	case protocol.SnoozeTomorrow:
		u = time.Date(l.Year(), l.Month(), l.Day()+1, 9, 0, 0, 0, loc)
		label = "明天 09:00 提醒"
	default:
		return nil, "", protocol.BadRequest("option", "")
	}
	u = u.UTC()
	return &u, label, nil
}

type p3Env struct {
	t     testing.TB
	st    store.Store
	c     *Core
	clk   *FakeClock
	notes *p3Notifier
	arts  *p3Artifacts
	ids   map[string]string // 名字 → client_id
	ctx   context.Context
}

func newP3(t testing.TB) *p3Env {
	t.Helper()
	dir := t.TempDir()

	ctx := context.Background()
	st, err := store.Open(ctx, store.Options{Path: filepath.Join(dir, "loopback.db"), BackupDir: filepath.Join(dir, "backups")})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	e := &p3Env{t: t, st: st, clk: NewFakeClock(p3T0, nil), notes: &p3Notifier{}, arts: &p3Artifacts{},
		ids: map[string]string{}, ctx: ctx}
	e.c = New(Deps{Store: st, Config: config.Defaults(), Clock: e.clk, Version: "test", Notifier: e.notes,
		Artifacts: e.arts, Snooze: p3Snooze})
	e.write(func(tx store.WriteTx) error {
		for _, n := range []string{"alpha", "beta", "gamma"} {
			id := "cli_" + strings.ToUpper(n)
			e.ids[n] = id
			now := p3T0
			if err := tx.InsertClient(&store.Client{ID: id, Kind: protocol.ClientAgent, Name: n,
				DisplayName: strings.ToUpper(n[:1]) + n[1:], Letter: strings.ToUpper(n[:1]), State: protocol.ClientApproved,
				TokenHash: "h-" + n, CredentialGen: 1, CreatedAt: now, ApprovedAt: &now}); err != nil {
				return err
			}
		}
		id := "cli_SRC"
		e.ids["src"] = id
		if err := tx.InsertClient(&store.Client{ID: id, Kind: protocol.ClientSource, Name: "src", DisplayName: "脚本",
			Letter: "S", State: protocol.ClientApproved, TokenHash: "h-src", CreatedAt: p3T0}); err != nil {
			return err
		}
		for _, s := range []*store.Source{
			{ID: protocol.SourceIDFeishu, Type: protocol.SourceTypeFeishu, DisplayName: "飞书", Letter: "飞", Status: protocol.SourceUnconfigured, StatusSince: p3T0},
			{ID: protocol.SourceIDManual, Type: protocol.SourceTypeManual, DisplayName: "手动记录", Letter: "M", Status: protocol.SourceOK, StatusSince: p3T0},
			{ID: protocol.SourceIDCLIPrefix + id, Type: protocol.SourceTypeCLI, DisplayName: "脚本", Letter: "S", Status: protocol.SourceOK, StatusSince: p3T0},
		} {
			if err := tx.UpsertSource(s); err != nil {
				return err
			}
		}
		return nil
	})
	return e
}

func (e *p3Env) write(fn func(tx store.WriteTx) error) store.Commit {
	e.t.Helper()
	c, err := e.st.Write(e.ctx, fn)
	if err != nil {
		e.t.Fatalf("write: %v", err)
	}
	return c
}

func (e *p3Env) try(fn func(tx store.WriteTx) error) error {
	_, err := e.st.Write(e.ctx, fn)
	return err
}

func (e *p3Env) read(fn func(tx store.ReadTx) error) {
	e.t.Helper()
	if err := e.st.Read(e.ctx, fn); err != nil {
		e.t.Fatalf("read: %v", err)
	}
}

func (e *p3Env) item(seq int64) *store.Item {
	e.t.Helper()
	var it *store.Item
	e.read(func(tx store.ReadTx) error { var err error; it, err = tx.Item(seq); return err })
	return it
}

func (e *p3Env) ui() Principal { return Principal{Role: protocol.RoleUI} }

func (e *p3Env) agent(n string) Principal {
	e.t.Helper()
	var cl *store.Client
	e.read(func(tx store.ReadTx) error { var err error; cl, err = tx.Client(e.ids[n]); return err })
	return Principal{Role: protocol.RoleAgent, Client: cl}
}

func (e *p3Env) source() Principal {
	e.t.Helper()
	var cl *store.Client
	e.read(func(tx store.ReadTx) error { var err error; cl, err = tx.Client(e.ids["src"]); return err })
	return Principal{Role: protocol.RoleSource, Client: cl}
}

func codeOf(err error) protocol.ErrorCode {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	if err == nil {
		return ""
	}
	return "GO:" + protocol.ErrorCode(err.Error())
}

func reasonOf(err error) string {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		if r, ok := pe.Details[protocol.DetailReason].(string); ok {
			return r
		}
	}
	return ""
}

func wantCode(t testing.TB, err error, want protocol.ErrorCode) {
	t.Helper()
	if codeOf(err) != want {
		t.Fatalf("err = %v, want %s", err, want)
	}
}

func i64(v int64) *int64  { return &v }
func sp(s string) *string { return &s }

func id(seq int64) string { return protocol.FormatItemID(seq) }

// 便捷动作：每个都在独立写事务里执行。

func (e *p3Env) create(kind protocol.AssignToKind, to string) int64 {
	e.t.Helper()
	var seq int64
	e.write(func(tx store.WriteTx) error {
		in := &protocol.ItemsCreateParams{Title: "写周报", AssignTo: protocol.AssignTo{Kind: kind}}
		if to != "" {
			in.AssignTo.ClientID = sp(e.ids[to])
		}
		it, err := e.c.Transitions.CreateManual(e.ctx, tx, e.ui(), in)
		if err != nil {
			return err
		}
		seq = it.Seq
		return nil
	})
	return seq
}

func (e *p3Env) push(kind protocol.Kind, ref string, assign *string) (int64, error) {
	var seq int64
	src := protocol.SourceIDCLIPrefix + e.ids["src"]
	err := e.try(func(tx store.WriteTx) error {
		in := NewSourceItem{Kind: kind, Title: "部署失败\n详情见附件", Summary: "第二行", RefKey: ref, AssigneeID: assign,
			Origin: protocol.Origin{SourceID: &src, SourceType: protocol.SourceTypeCLI, ChannelLabel: "脚本",
				SenderLabel: sp("某人"), Trust: protocol.TrustThirdParty, ContentTrust: protocol.ContentTrustThirdParty},
			Reason: "cli_push", Actor: e.source().Actor()}
		if kind == protocol.KindWait {
			in.WaitOnLabel = sp("老王")
		}
		it, err := e.c.Transitions.CreateFromSource(e.ctx, tx, in)
		if err != nil {
			return err
		}
		seq = it.Seq
		return nil
	})
	return seq, err
}

// claim 模拟 P07 的 ClaimOnce：可见性 → 资格 → ApplyClaim。
func (e *p3Env) claimErr(seq int64, who string) (string, error) {
	var lease string
	err := e.try(func(tx store.WriteTx) error {
		p := e.agent(who)
		it, err := e.c.Visibility.GetVisible(e.ctx, tx, p, id(seq), "")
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
	return lease, err
}

func (e *p3Env) claim(seq int64, who string) string {
	e.t.Helper()
	l, err := e.claimErr(seq, who)
	if err != nil {
		e.t.Fatalf("claim %d by %s: %v", seq, who, err)
	}
	return l
}

func (e *p3Env) takeover(seq int64, who string) (string, error) {
	var lease string
	err := e.try(func(tx store.WriteTx) error {
		p := e.agent(who)
		it, err := e.c.Visibility.GetVisible(e.ctx, tx, p, id(seq), "")
		if err != nil {
			return err
		}
		lease, err = e.c.ApplyTakeover(e.ctx, tx, p, it, nil)
		return err
	})
	return lease, err
}

func (e *p3Env) do(fn func(tx store.WriteTx) (*store.Item, error)) error {
	return e.try(func(tx store.WriteTx) error { _, err := fn(tx); return err })
}

func (e *p3Env) must(fn func(tx store.WriteTx) (*store.Item, error)) {
	e.t.Helper()
	if err := e.do(fn); err != nil {
		e.t.Fatalf("must: %v", err)
	}
}

func (e *p3Env) ask(seq int64, who, lease string) error {
	return e.do(func(tx store.WriteTx) (*store.Item, error) {
		return e.c.Transitions.Ask(e.ctx, tx, e.agent(who), &protocol.TasksAskParams{TaskID: id(seq), Lease: lease,
			Question: "要用哪个分支？请确认一下目标分支名称和发布窗口时间，以及回滚方案", Choices: &protocol.List[string]{"main", "dev"}})
	})
}

func (e *p3Env) submit(seq int64, who, lease string, arts ...string) error {
	return e.do(func(tx store.WriteTx) (*store.Item, error) {
		in := &protocol.TasksSubmitParams{TaskID: id(seq), Lease: lease, Summary: "已完成"}
		if len(arts) > 0 {
			l := protocol.List[string](arts)
			in.ArtifactIDs = &l
		}
		return e.c.Transitions.Submit(e.ctx, tx, e.agent(who), in)
	})
}

func (e *p3Env) release(seq int64, who, lease, reason string) error {
	return e.do(func(tx store.WriteTx) (*store.Item, error) {
		in := &protocol.TasksReleaseParams{TaskID: id(seq), Lease: lease}
		if reason != "" {
			in.Reason = sp(reason)
		}
		return e.c.Transitions.AgentRelease(e.ctx, tx, e.agent(who), in)
	})
}

func (e *p3Env) update(seq int64, who, lease, title string) error {
	return e.do(func(tx store.WriteTx) (*store.Item, error) {
		return e.c.Transitions.Update(e.ctx, tx, e.agent(who), &protocol.TasksUpdateParams{TaskID: id(seq), Lease: lease, Title: sp(title)})
	})
}

func (e *p3Env) plan(seq int64, who, lease string, steps ...string) error {
	return e.do(func(tx store.WriteTx) (*store.Item, error) {
		return e.c.Transitions.Plan(e.ctx, tx, e.agent(who), &protocol.TasksPlanParams{TaskID: id(seq), Lease: lease, Steps: steps})
	})
}

func (e *p3Env) progress(seq int64, who, lease string, step *int, done bool, text string) error {
	return e.do(func(tx store.WriteTx) (*store.Item, error) {
		in := &protocol.TasksProgressParams{TaskID: id(seq), Lease: lease, Step: step}
		if done {
			in.Done = new(bool)
			*in.Done = true
		}
		if text != "" {
			in.Text = sp(text)
		}
		return e.c.Transitions.Progress(e.ctx, tx, e.agent(who), in)
	})
}

// uiAct 用当前 version 执行一个 ItemActionParams 类的 UI 动作。
func (e *p3Env) uiAct(seq int64, f func(context.Context, store.WriteTx, Principal, *protocol.ItemActionParams) (*store.Item, error)) error {
	v := e.item(seq).Version
	return e.do(func(tx store.WriteTx) (*store.Item, error) {
		return f(e.ctx, tx, e.ui(), &protocol.ItemActionParams{ItemID: id(seq), ExpectedVersion: i64(v)})
	})
}

func (e *p3Env) answer(seq int64) error {
	v := e.item(seq).Version
	return e.do(func(tx store.WriteTx) (*store.Item, error) {
		return e.c.Transitions.Answer(e.ctx, tx, e.ui(), &protocol.ItemsAnswerParams{ItemID: id(seq), Text: "用 main", ExpectedVersion: i64(v)})
	})
}

func (e *p3Env) reject(seq int64, fb string) error {
	v := e.item(seq).Version
	return e.do(func(tx store.WriteTx) (*store.Item, error) {
		return e.c.Transitions.Reject(e.ctx, tx, e.ui(), &protocol.ItemsRejectParams{ItemID: id(seq), Feedback: fb, ExpectedVersion: i64(v)})
	})
}

func (e *p3Env) snooze(seq int64, opt protocol.SnoozeOption) error {
	v := e.item(seq).Version
	return e.do(func(tx store.WriteTx) (*store.Item, error) {
		return e.c.Transitions.Snooze(e.ctx, tx, e.ui(), &protocol.ItemsSnoozeParams{ItemID: id(seq), Option: opt, ExpectedVersion: i64(v)})
	})
}

func (e *p3Env) assign(seq int64, to string) error {
	v := e.item(seq).Version
	return e.do(func(tx store.WriteTx) (*store.Item, error) {
		in := &protocol.ItemsAssignParams{ItemID: id(seq), ClientID: protocol.Null[string](), ExpectedVersion: i64(v)}
		if to != "" {
			in.ClientID = protocol.Some(e.ids[to])
		}
		return e.c.Transitions.Assign(e.ctx, tx, e.ui(), in)
	})
}

func (e *p3Env) timeline(seq int64) []store.TimelineEvent {
	var out []store.TimelineEvent
	e.read(func(tx store.ReadTx) error { var err error; out, err = tx.Timeline(seq); return err })
	return out
}

func (e *p3Env) tlTypes(seq int64) []protocol.TimelineType {
	var out []protocol.TimelineType
	for _, ev := range e.timeline(seq) {
		out = append(out, ev.Type)
	}
	return out
}

func (e *p3Env) lastTL(seq int64) store.TimelineEvent {
	tl := e.timeline(seq)
	return tl[len(tl)-1]
}

func (e *p3Env) events(seq int64, who string) []protocol.WaitReason {
	var out []protocol.WaitReason
	e.read(func(tx store.ReadTx) error {
		evs, err := tx.AgentEvents(seq, e.ids[who], 0)
		for _, ev := range evs {
			out = append(out, ev.Reason)
		}
		return err
	})
	return out
}

func (e *p3Env) activeLease(seq int64) *store.Lease {
	var l *store.Lease
	e.read(func(tx store.ReadTx) error {
		var err error
		l, err = tx.ActiveLease(seq)
		if errors.Is(err, store.ErrNotFound) {
			l, err = nil, nil
		}
		return err
	})
	return l
}

func (e *p3Env) leaseByToken(seq int64, tok string) *store.Lease {
	var l *store.Lease
	e.read(func(tx store.ReadTx) error { var err error; l, err = tx.LeaseByHash(seq, HashSecret(tok)); return err })
	return l
}

func (e *p3Env) setSetting(key string, v any) {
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

func (e *p3Env) addArtifact(seq int64, who string, artID string) {
	it := e.item(seq)
	e.write(func(tx store.WriteTx) error {
		return tx.InsertArtifact(&store.Artifact{ID: artID, ItemSeq: seq, Round: it.Round, ClaimGen: it.ClaimGen,
			UploaderClientID: e.ids[who], Name: "a.txt", Size: 3, SHA256: "00", UTI: "public.plain-text",
			OpenPolicy: protocol.OpenPreview, StoredPath: "/tmp/none-" + artID, State: store.ArtifactCommitted, CreatedAt: p3T0})
	})
}

func (e *p3Env) artifactState(artID string) store.ArtifactState {
	var a *store.Artifact
	e.read(func(tx store.ReadTx) error { var err error; a, err = tx.Artifact(artID); return err })
	return a.State
}

func eqTypes(t testing.TB, got []protocol.TimelineType, want ...protocol.TimelineType) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("timeline types = %v, want %v", got, want)
	}
}

func ptrEq(p *string, s string) bool {
	if s == "" {
		return p == nil
	}
	return p != nil && *p == s
}

// checkHolder 断言 holder、executor、assignee（名字为空表示 nil）。
func (e *p3Env) checkHolder(it *store.Item, holder, executor, assignee string) {
	e.t.Helper()
	m := func(n string) string {
		if n == "" {
			return ""
		}
		return e.ids[n]
	}
	if !ptrEq(it.HolderClientID, m(holder)) || !ptrEq(it.ExecutorClientID, m(executor)) || !ptrEq(it.AssigneeClientID, m(assignee)) {
		e.t.Fatalf("holder/executor/assignee = %v/%v/%v, want %q/%q/%q", deref(it.HolderClientID), deref(it.ExecutorClientID),
			deref(it.AssigneeClientID), holder, executor, assignee)
	}
}

func deref(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

// ---- S-01 至 S-25：每条转换一个测试（§19.2） ----

func TestS01_SourceTaskQueued(t *testing.T) {
	e := newP3(t)
	seq, err := e.push(protocol.KindTask, "r1", nil)
	if err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StatePending || it.Kind != protocol.KindTask || it.Version != 1 || it.Round != 1 ||
		it.Origin.Trust != protocol.TrustThirdParty || it.Title != "部署失败" || it.Summary != "第二行" {
		t.Fatalf("item = %+v", it)
	}
	e.checkHolder(it, "", "", "")
	tl := e.timeline(seq)
	eqTypes(t, e.tlTypes(seq), protocol.TLItemCreated, protocol.TLItemQueued)
	if tl[0].Text != "收到脚本消息" || tl[0].Data[protocol.TimelineDataReason] != "cli_push" || tl[1].Text != "进入待领取" ||
		tl[0].Actor != "source:src_cli_"+e.ids["src"] {
		t.Fatalf("timeline = %+v", tl)
	}
	// 同 (source, ref) 再投递：返回已有事项（§5.6 自然幂等）。
	again, err := e.push(protocol.KindTask, "r1", nil)
	if err != nil || again != seq {
		t.Fatalf("dedupe = %d %v", again, err)
	}
	// 命令行来源可以带指派；指派对象必须是已批准的智能体。
	s2, err := e.push(protocol.KindTask, "r2", sp(e.ids["alpha"]))
	if err != nil {
		t.Fatal(err)
	}
	e.checkHolder(e.item(s2), "", "", "alpha")
	_, err = e.push(protocol.KindTask, "r3", sp(e.ids["src"]))
	wantCode(t, err, protocol.CodeNotEligible)
	// privacy.store_summary=false 时摘要为空（§9.5.3）。
	e.setSetting(protocol.SettingPrivacyStoreSummary, false)
	s4, _ := e.push(protocol.KindTask, "r4", nil)
	if e.item(s4).Summary != "" {
		t.Fatal("summary stored despite privacy.store_summary=false")
	}
}

func TestS01b_SourceSelfTodo(t *testing.T) {
	e := newP3(t)
	seq, err := e.push(protocol.KindSelf, "s1", nil)
	if err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StateTodo || it.Kind != protocol.KindSelf {
		t.Fatalf("item = %+v", it)
	}
	eqTypes(t, e.tlTypes(seq), protocol.TLItemCreated)
	if e.timeline(seq)[0].Text != "收到脚本事项" {
		t.Fatal(e.timeline(seq)[0].Text)
	}
}

func TestS02_ManualSelf(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToSelf, "")
	it := e.item(seq)
	if it.State != protocol.StateTodo || it.Kind != protocol.KindSelf || it.Origin.Trust != protocol.TrustOwner ||
		it.Origin.ContentTrust != protocol.ContentTrustOwner || it.Origin.ChannelLabel != "手动记录" || it.Version != 1 ||
		!ptrEq(it.Origin.SourceID, protocol.SourceIDManual) {
		t.Fatalf("item = %+v", it)
	}
	tl := e.timeline(seq)
	eqTypes(t, e.tlTypes(seq), protocol.TLItemCreated)
	if tl[0].Text != "手动记录" || tl[0].Actor != ActorUser {
		t.Fatalf("tl = %+v", tl)
	}
	// 只有 ui 能快速记录；标题必填。
	err := e.do(func(tx store.WriteTx) (*store.Item, error) {
		return e.c.Transitions.CreateManual(e.ctx, tx, e.agent("alpha"), &protocol.ItemsCreateParams{Title: "x", AssignTo: protocol.AssignTo{Kind: "self"}})
	})
	wantCode(t, err, protocol.CodeForbidden)
	err = e.do(func(tx store.WriteTx) (*store.Item, error) {
		return e.c.Transitions.CreateManual(e.ctx, tx, e.ui(), &protocol.ItemsCreateParams{Title: " \n ", AssignTo: protocol.AssignTo{Kind: "self"}})
	})
	wantCode(t, err, protocol.CodeBadRequest)
}

func TestS03_ManualAssignToAgent(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToAgent, "alpha")
	it := e.item(seq)
	if it.State != protocol.StatePending || it.Kind != protocol.KindTask {
		t.Fatalf("item = %+v", it)
	}
	e.checkHolder(it, "", "", "alpha")
	tl := e.timeline(seq)
	eqTypes(t, e.tlTypes(seq), protocol.TLItemCreated, protocol.TLItemAssigned)
	if tl[1].Text != "交给 Alpha" {
		t.Fatal(tl[1].Text)
	}
	// 目标必须是已批准的智能体。
	err := e.do(func(tx store.WriteTx) (*store.Item, error) {
		return e.c.Transitions.CreateManual(e.ctx, tx, e.ui(), &protocol.ItemsCreateParams{Title: "x",
			AssignTo: protocol.AssignTo{Kind: protocol.AssignToAgent, ClientID: sp(e.ids["src"])}})
	})
	wantCode(t, err, protocol.CodeNotEligible)
}

func TestS03b_ManualPool(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	it := e.item(seq)
	if it.State != protocol.StatePending || it.AssigneeClientID != nil {
		t.Fatalf("item = %+v", it)
	}
	eqTypes(t, e.tlTypes(seq), protocol.TLItemCreated, protocol.TLItemQueued)
}

func TestS04_AssignAndUnassign(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	if err := e.assign(seq, "beta"); err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	e.checkHolder(it, "", "", "beta")
	if it.Version != 2 || e.lastTL(seq).Text != "指派给 Beta" || e.lastTL(seq).Type != protocol.TLItemAssigned {
		t.Fatalf("v=%d tl=%+v", it.Version, e.lastTL(seq))
	}
	if err := e.assign(seq, ""); err != nil {
		t.Fatal(err)
	}
	it = e.item(seq)
	e.checkHolder(it, "", "", "")
	if it.Version != 3 || e.lastTL(seq).Type != protocol.TLItemUnassigned || e.lastTL(seq).Text != "取消指派" {
		t.Fatalf("v=%d tl=%+v", it.Version, e.lastTL(seq))
	}
	wantCode(t, e.assign(seq, "src"), protocol.CodeNotEligible)
	e.claim(seq, "alpha")
	wantCode(t, e.assign(seq, "beta"), protocol.CodeInvalidState)
}

func TestS05_TakeOverMakesSelf(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToAgent, "alpha")
	if err := e.uiAct(seq, e.c.Transitions.TakeOver); err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StateTodo || it.Kind != protocol.KindSelf || it.Version != 2 {
		t.Fatalf("item = %+v", it)
	}
	e.checkHolder(it, "", "", "")
	if e.lastTL(seq).Type != protocol.TLItemTakenOver || e.lastTL(seq).Text != "你决定自己处理" {
		t.Fatal(e.lastTL(seq))
	}
}

func TestS06_ClaimIssuesLease(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	lease := e.claim(seq, "alpha")
	if len(lease) != 43 { // 32 字节 base64url 无填充
		t.Fatalf("lease len = %d", len(lease))
	}
	it := e.item(seq)
	if it.State != protocol.StateInProgress || it.ClaimGen != 1 || it.Version != 2 || it.LeaseHash == nil ||
		*it.LeaseHash != HashSecret(lease) {
		t.Fatalf("item = %+v", it)
	}
	e.checkHolder(it, "alpha", "alpha", "")
	l := e.activeLease(seq)
	if l == nil || l.ClientID != e.ids["alpha"] || l.ClaimGen != 1 || l.LeaseHash == lease {
		t.Fatalf("lease = %+v", l)
	}
	if tl := e.lastTL(seq); tl.Type != protocol.TLTaskClaimed || tl.Text != "Alpha 领取任务" || tl.Actor != "agent:"+e.ids["alpha"] {
		t.Fatalf("tl = %+v", tl)
	}
	// 返工：「X 领取返工（第 N 轮）」，进入新一轮清空计划。
	if err := e.plan(seq, "alpha", lease, "a", "b"); err != nil {
		t.Fatal(err)
	}
	if err := e.submit(seq, "alpha", lease); err != nil {
		t.Fatal(err)
	}
	if err := e.reject(seq, "再改改"); err != nil {
		t.Fatal(err)
	}
	l2 := e.claim(seq, "alpha")
	it = e.item(seq)
	if it.ClaimGen != 2 || len(it.Plan) != 0 || e.lastTL(seq).Text != "Alpha 领取返工（第 2 轮）" {
		t.Fatalf("rework item = %+v tl=%s", it, e.lastTL(seq).Text)
	}
	// 同一轮释放后再领取：保留计划。
	if err := e.plan(seq, "alpha", l2, "x"); err != nil {
		t.Fatal(err)
	}
	if err := e.release(seq, "alpha", l2, ""); err != nil {
		t.Fatal(err)
	}
	e.claim(seq, "beta")
	if len(e.item(seq).Plan) != 1 {
		t.Fatal("plan cleared within the same round")
	}
}

func TestS06b_TakeoverNewSession(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	old := e.claim(seq, "alpha")
	e.addArtifact(seq, "alpha", "art_old")
	v := e.item(seq).Version
	nl, err := e.takeover(seq, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StateInProgress || it.ClaimGen != 2 || it.Version != v+1 || *it.LeaseHash != HashSecret(nl) {
		t.Fatalf("item = %+v", it)
	}
	e.checkHolder(it, "alpha", "alpha", "")
	if r := e.leaseByToken(seq, old); r.EndReason == nil || *r.EndReason != protocol.LeaseTakenOver {
		t.Fatalf("old lease = %+v", r)
	}
	if tl := e.lastTL(seq); tl.Type != protocol.TLTaskTakenOver || tl.Text != "Alpha 在新会话中接手" {
		t.Fatal(tl)
	}
	if !slices.Equal(e.events(seq, "alpha"), []protocol.WaitReason{protocol.WaitTakenOver}) {
		t.Fatal(e.events(seq, "alpha"))
	}
	if e.artifactState("art_old") != store.ArtifactOrphaned {
		t.Fatal("unattached artifact of the old generation not orphaned")
	}
	// 搁置中的 waiting_input 也能接手；awaiting_review 不能；别人不能。
	if err := e.ask(seq, "alpha", nl); err != nil {
		t.Fatal(err)
	}
	if err := e.snooze(seq, protocol.Snooze1h); err != nil {
		t.Fatal(err)
	}
	nl2, err := e.takeover(seq, "alpha")
	if err != nil || e.item(seq).State != protocol.StateSnoozed {
		t.Fatalf("takeover snoozed: %v", err)
	}
	_, err = e.takeover(seq, "beta")
	wantCode(t, err, protocol.CodeNotFound) // beta 看不到别人持有的事项（§5.11）
	if err := e.submit(seq, "alpha", nl2); err != nil {
		t.Fatal(err)
	}
	_, err = e.takeover(seq, "alpha")
	wantCode(t, err, protocol.CodeInvalidState)
}

func TestS07_TrackSelfRegistration(t *testing.T) {
	e := newP3(t)
	var seq int64
	var lease string
	err := e.try(func(tx store.WriteTx) error {
		it, l, err := e.c.Transitions.Track(e.ctx, tx, e.agent("alpha"), &protocol.TasksTrackParams{Title: "重构登录", Summary: sp("拆分模块")})
		if err == nil {
			seq, lease = it.Seq, l
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StateInProgress || !it.Tracked || it.Origin.Trust != protocol.TrustAgent || it.Origin.SourceID != nil ||
		it.Origin.ChannelLabel != "Alpha 自登记" || it.ClaimGen != 1 || *it.LeaseHash != HashSecret(lease) || it.Version != 1 {
		t.Fatalf("item = %+v", it)
	}
	e.checkHolder(it, "alpha", "alpha", "")
	eqTypes(t, e.tlTypes(seq), protocol.TLTaskTracked)
	if e.lastTL(seq).Text != "Alpha 登记了一个任务" {
		t.Fatal(e.lastTL(seq).Text)
	}
	track := func() error {
		return e.try(func(tx store.WriteTx) error {
			_, _, err := e.c.Transitions.Track(e.ctx, tx, e.agent("alpha"), &protocol.TasksTrackParams{Title: "t"})
			return err
		})
	}
	e.setSetting(protocol.SettingRulesTrackAgentTasks, false)
	wantCode(t, track(), protocol.CodeRuleDisabled)
	e.setSetting(protocol.SettingServiceAccepting, false)
	wantCode(t, track(), protocol.CodeServicePaused) // 第 8 级先于第 9 级
	// resume 校验（§8.3）
	e.setSetting(protocol.SettingServiceAccepting, true)
	e.setSetting(protocol.SettingRulesTrackAgentTasks, true)
	err = e.try(func(tx store.WriteTx) error {
		_, _, err := e.c.Transitions.Track(e.ctx, tx, e.agent("alpha"), &protocol.TasksTrackParams{Title: "t",
			Resume: &protocol.Resume{Template: protocol.ResumeClaudeCode, SessionID: "a;rm -rf", Cwd: sp(t.TempDir())}})
		return err
	})
	wantCode(t, err, protocol.CodeBadRequest)
}

func TestS08_PlanAndProgressOnlyBumpProgressRev(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	lease := e.claim(seq, "alpha")
	v := e.item(seq).Version
	if err := e.plan(seq, "alpha", lease, "读代码", "改代码", "跑测试"); err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.Version != v || it.ProgressRev != 1 || len(it.Plan) != 3 || it.Plan[2].Index != 2 || it.Plan[0].Status != protocol.StepTodo {
		t.Fatalf("item = %+v", it)
	}
	if e.lastTL(seq).Type != protocol.TLTaskPlanSet {
		t.Fatal(e.lastTL(seq))
	}
	n := len(e.timeline(seq))
	if err := e.plan(seq, "alpha", lease, "读代码", "改代码", "跑测试", "提交"); err != nil {
		t.Fatal(err)
	}
	if len(e.timeline(seq)) != n || e.item(seq).ProgressRev != 2 {
		t.Fatal("re-plan should not append timeline")
	}
	one := 1
	if err := e.progress(seq, "alpha", lease, &one, false, "第一步完成"); err != nil {
		t.Fatal(err)
	}
	it = e.item(seq)
	if it.Version != v || it.ProgressRev != 3 || it.Plan[0].Status != protocol.StepDone || it.Plan[1].Status != protocol.StepDoing ||
		it.Plan[2].Status != protocol.StepTodo || it.ProgressText != "第一步完成" || it.ProgressAt == nil {
		t.Fatalf("item = %+v", it)
	}
	if tl := e.lastTL(seq); tl.Type != protocol.TLTaskStepDone || tl.Text != "完成步骤：读代码" {
		t.Fatal(tl)
	}
	if err := e.progress(seq, "alpha", lease, nil, true, ""); err != nil {
		t.Fatal(err)
	}
	it = e.item(seq)
	for _, s := range it.Plan {
		if s.Status != protocol.StepDone {
			t.Fatalf("plan = %+v", it.Plan)
		}
	}
	if got := len(e.timeline(seq)); got != n+1+3 {
		t.Fatalf("timeline len = %d", got)
	}
	nine := 9
	wantCode(t, e.progress(seq, "alpha", lease, &nine, false, ""), protocol.CodeBadRequest)
	wantCode(t, e.plan(seq, "alpha", lease), protocol.CodeBadRequest)
	many := make([]string, 21)
	for i := range many {
		many[i] = "s"
	}
	wantCode(t, e.plan(seq, "alpha", lease, many...), protocol.CodeBadRequest)
	if e.item(seq).Version != v {
		t.Fatal("version changed by progress")
	}
}

func TestS09_UpdateTitle(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	lease := e.claim(seq, "alpha")
	v := e.item(seq).Version
	if err := e.update(seq, "alpha", lease, "新的\n标题"); err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.Title != "新的 标题" || it.Version != v+1 || e.lastTL(seq).Type != protocol.TLTaskUpdated || e.lastTL(seq).Text != "Alpha 更新了标题" {
		t.Fatalf("item = %+v tl=%+v", it, e.lastTL(seq))
	}
	// 内容不变时不写。
	if err := e.update(seq, "alpha", lease, "新的 标题"); err != nil || e.item(seq).Version != v+1 {
		t.Fatalf("noop update: %v v=%d", err, e.item(seq).Version)
	}
	wantCode(t, e.do(func(tx store.WriteTx) (*store.Item, error) {
		return e.c.Transitions.Update(e.ctx, tx, e.agent("alpha"), &protocol.TasksUpdateParams{TaskID: id(seq), Lease: lease})
	}), protocol.CodeBadRequest)
}

func TestS10_AskWaitsForInput(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	lease := e.claim(seq, "alpha")
	if err := e.ask(seq, "alpha", lease); err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StateWaitingInput || it.Version != 3 {
		t.Fatalf("item = %+v", it)
	}
	e.checkHolder(it, "alpha", "alpha", "")
	if e.activeLease(seq) == nil {
		t.Fatal("lease ended by ask")
	}
	tl := e.lastTL(seq)
	q := "要用哪个分支？请确认一下目标分支名称和发布窗口时间，以及回滚方案"
	if tl.Type != protocol.TLTaskAsked || tl.Text != "Alpha 等待你补充："+TruncateRunes(q, 30) || runeLen(TruncateRunes(q, 30)) != 30 {
		t.Fatalf("tl = %q", tl.Text)
	}
	if !slices.Contains(e.notes.keys(), "input|input:"+id(seq)+":1") || e.notes.got[len(e.notes.got)-1].Title != "Alpha 需要你补充信息" {
		t.Fatal(e.notes.keys())
	}
	wantCode(t, e.ask(seq, "alpha", lease), protocol.CodeInvalidState)
}

func TestS11_AnswerResumes(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	lease := e.claim(seq, "alpha")
	_ = e.ask(seq, "alpha", lease)
	if err := e.answer(seq); err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StateInProgress || it.Version != 4 || e.lastTL(seq).Type != protocol.TLTaskAnswered ||
		e.lastTL(seq).Text != "你补充了信息" {
		t.Fatalf("item = %+v", it)
	}
	if !slices.Equal(e.events(seq, "alpha"), []protocol.WaitReason{protocol.WaitAnswered}) {
		t.Fatal(e.events(seq, "alpha"))
	}
	var exs []store.Exchange
	e.read(func(tx store.ReadTx) error { var err error; exs, err = tx.Exchanges(seq, 1); return err })
	if len(exs) != 1 || exs[0].Answer == nil || *exs[0].Answer != "用 main" || exs[0].AnsweredAt == nil {
		t.Fatalf("exchanges = %+v", exs)
	}
	wantCode(t, e.answer(seq), protocol.CodeInvalidState)
	// 再问一次：编号递增。
	if err := e.ask(seq, "alpha", lease); err != nil || !slices.Contains(e.notes.keys(), "input|input:"+id(seq)+":2") {
		t.Fatalf("second ask: %v %v", err, e.notes.keys())
	}
}

func TestS12_SubmitAwaitsReview(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	lease := e.claim(seq, "alpha")
	_ = e.ask(seq, "alpha", lease)
	e.addArtifact(seq, "alpha", "art_1")
	if err := e.submit(seq, "alpha", lease, "art_1", "art_1"); err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StateAwaitingReview || it.LeaseHash != nil {
		t.Fatalf("item = %+v", it)
	}
	e.checkHolder(it, "alpha", "alpha", "")
	if r := e.leaseByToken(seq, lease); r.EndReason == nil || *r.EndReason != protocol.LeaseSubmitted {
		t.Fatal("lease not ended submitted")
	}
	tl := e.timeline(seq)
	if tl[len(tl)-2].Type != protocol.TLTaskSubmitted || tl[len(tl)-2].Text != "Alpha 提交成果" ||
		tl[len(tl)-1].Type != protocol.TLItemAwaitingReview || tl[len(tl)-1].Text != "等待用户验收" {
		t.Fatalf("tl = %+v", tl[len(tl)-2:])
	}
	var subs []store.Submission
	var exs []store.Exchange
	e.read(func(tx store.ReadTx) error {
		subs, _ = tx.Submissions(seq, 0)
		exs, _ = tx.Exchanges(seq, 0)
		return nil
	})
	if len(subs) != 1 || !slices.Equal(subs[0].ArtifactIDs, []string{"art_1"}) || subs[0].SubmittedBy != e.ids["alpha"] {
		t.Fatalf("subs = %+v", subs)
	}
	if len(exs) != 1 || !exs[0].Withdrawn {
		t.Fatalf("open exchange not withdrawn: %+v", exs)
	}
	if e.artifactState("art_1") != store.ArtifactAttached {
		t.Fatal("artifact not attached")
	}
	if !slices.Contains(e.notes.keys(), "review|review:"+id(seq)+":1") {
		t.Fatal(e.notes.keys())
	}
	// 提交后租约以 submitted 结束：持有者方法得到 TASK_NOT_HELD。
	err := e.submit(seq, "alpha", lease)
	wantCode(t, err, protocol.CodeTaskNotHeld)
	if reasonOf(err) != "submitted" {
		t.Fatal(reasonOf(err))
	}
}

func TestS13_AgentReleaseBackToPool(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToAgent, "alpha")
	lease := e.claim(seq, "alpha")
	e.addArtifact(seq, "alpha", "art_x")
	if err := e.release(seq, "alpha", lease, "缺少权限"); err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StatePending || it.LeaseHash != nil || it.Version != 3 {
		t.Fatalf("item = %+v", it)
	}
	e.checkHolder(it, "", "", "")
	if r := e.leaseByToken(seq, lease); *r.EndReason != protocol.LeaseReleased {
		t.Fatal(r)
	}
	tl := e.lastTL(seq)
	if tl.Type != protocol.TLTaskReleasedByAgent || tl.Text != "Alpha 释放任务，回到待领取：缺少权限" || tl.Data["reason"] != "缺少权限" {
		t.Fatalf("tl = %+v", tl)
	}
	if !slices.Contains(e.notes.keys(), "blocked|release:"+id(seq)+":1") || e.artifactState("art_x") != store.ArtifactOrphaned {
		t.Fatal(e.notes.keys())
	}
	// 不带原因：不登记 blocked。
	l2 := e.claim(seq, "beta")
	n := len(e.notes.got)
	if err := e.release(seq, "beta", l2, ""); err != nil || len(e.notes.got) != n || e.lastTL(seq).Text != "Beta 释放任务，回到待领取" {
		t.Fatalf("release without reason: %v", err)
	}
}

func TestS14_UserReleaseNotifiesHolder(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	lease := e.claim(seq, "alpha")
	_ = e.ask(seq, "alpha", lease)
	if err := e.uiAct(seq, e.c.Transitions.UserRelease); err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StatePending {
		t.Fatal(it.State)
	}
	e.checkHolder(it, "", "", "")
	if r := e.leaseByToken(seq, lease); *r.EndReason != protocol.LeaseUserReleased {
		t.Fatal(r)
	}
	if tl := e.lastTL(seq); tl.Type != protocol.TLTaskReleasedByUser || tl.Text != "你把任务从 Alpha 收回，回到待领取" {
		t.Fatal(tl)
	}
	if !slices.Equal(e.events(seq, "alpha"), []protocol.WaitReason{protocol.WaitUserReleased}) {
		t.Fatal(e.events(seq, "alpha"))
	}
	err := e.update(seq, "alpha", lease, "x")
	wantCode(t, err, protocol.CodeTaskNotHeld)
	if reasonOf(err) != "user_released" {
		t.Fatal(reasonOf(err))
	}
	// 收回后下一位持有者可以提问（上一位的问题已撤回）。
	l2 := e.claim(seq, "beta")
	if err := e.ask(seq, "beta", l2); err != nil {
		t.Fatal(err)
	}
}

func TestS15_AcceptClosesAndOnlyUI(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	lease := e.claim(seq, "alpha")
	_ = e.submit(seq, "alpha", lease)
	// I-1：智能体与来源不能闭环。
	for _, p := range []Principal{e.agent("alpha"), e.source(), SystemPrincipal} {
		v := e.item(seq).Version
		err := e.do(func(tx store.WriteTx) (*store.Item, error) {
			return e.c.Transitions.Accept(e.ctx, tx, p, &protocol.ItemActionParams{ItemID: id(seq), ExpectedVersion: i64(v)})
		})
		wantCode(t, err, protocol.CodeForbidden)
	}
	if err := e.uiAct(seq, e.c.Transitions.Accept); err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StateDone || it.CloseReason == nil || *it.CloseReason != protocol.CloseAccepted || it.ClosedAt == nil {
		t.Fatalf("item = %+v", it)
	}
	e.checkHolder(it, "", "alpha", "")
	if tl := e.lastTL(seq); tl.Type != protocol.TLItemAccepted || tl.Text != "你确认完成，事项已闭环" {
		t.Fatal(tl)
	}
	if !slices.Equal(e.events(seq, "alpha"), []protocol.WaitReason{protocol.WaitAccepted}) {
		t.Fatal(e.events(seq, "alpha"))
	}
	// todo 也可以标记完成。
	s2 := e.create(protocol.AssignToSelf, "")
	if err := e.uiAct(s2, e.c.Transitions.Accept); err != nil || e.item(s2).State != protocol.StateDone {
		t.Fatal(err)
	}
}

func TestS16_RejectAssignsExecutor(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	lease := e.claim(seq, "alpha")
	_ = e.submit(seq, "alpha", lease)
	wantCode(t, e.reject(seq, ""), protocol.CodeBadRequest)
	wantCode(t, e.reject(seq, strings.Repeat("长", 1001)), protocol.CodeBadRequest)
	fb := "标题格式不对，请按照模板重写第三节并补充测试截图和性能数据，另外检查错别字"
	if err := e.reject(seq, fb); err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StatePending || it.Round != 2 || it.ReworkFeedback == nil || *it.ReworkFeedback != fb {
		t.Fatalf("item = %+v", it)
	}
	e.checkHolder(it, "", "alpha", "alpha")
	tl := e.lastTL(seq)
	if tl.Type != protocol.TLItemRejected || tl.Text != "你打回修改："+TruncateRunes(fb, 30) || !strings.HasSuffix(tl.Text, "…") {
		t.Fatalf("tl = %q", tl.Text)
	}
	if !slices.Equal(e.events(seq, "alpha"), []protocol.WaitReason{protocol.WaitRejected}) {
		t.Fatal(e.events(seq, "alpha"))
	}
	// 执行者不再是已批准客户端时，assignee 为空。
	s2 := e.create(protocol.AssignToPool, "")
	l2 := e.claim(s2, "beta")
	_ = e.submit(s2, "beta", l2)
	e.write(func(tx store.WriteTx) error {
		cl, _ := tx.Client(e.ids["beta"])
		cl.State = protocol.ClientRemoved
		return tx.UpdateClient(cl)
	})
	if err := e.reject(s2, "重做"); err != nil {
		t.Fatal(err)
	}
	if e.item(s2).AssigneeClientID != nil {
		t.Fatal("assignee set to removed executor")
	}
	// self 类的 todo 不能打回。
	s3 := e.create(protocol.AssignToSelf, "")
	wantCode(t, e.reject(s3, "x"), protocol.CodeInvalidState)
}

func TestS17_SnoozeKeepsHolderAndLease(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	lease := e.claim(seq, "alpha")
	_ = e.ask(seq, "alpha", lease)
	if err := e.snooze(seq, protocol.Snooze10m); err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StateSnoozed || it.Snooze == nil || it.Snooze.ResumeState != protocol.StateWaitingInput ||
		it.Snooze.Until == nil || !it.Snooze.Until.Equal(p3T0.Add(10*time.Minute)) || it.Snooze.Label != "10 分钟后提醒 · 08:10" {
		t.Fatalf("item = %+v %+v", it, it.Snooze)
	}
	e.checkHolder(it, "alpha", "alpha", "")
	if e.activeLease(seq) == nil || *it.LeaseHash != HashSecret(lease) {
		t.Fatal("lease not kept")
	}
	if tl := e.lastTL(seq); tl.Type != protocol.TLItemSnoozed || tl.Text != "搁置：10 分钟后提醒 · 08:10" || tl.Data["option"] != "10m" {
		t.Fatal(tl)
	}
	// in_progress、pending 不能搁置；19:50 之后不能选 tonight（第 5 级）。
	s2 := e.create(protocol.AssignToPool, "")
	wantCode(t, e.snooze(s2, protocol.Snooze1h), protocol.CodeInvalidState)
	s3 := e.create(protocol.AssignToSelf, "")
	e.clk.SetWall(time.Date(2026, 12, 1, 19, 55, 0, 0, time.UTC))
	wantCode(t, e.snooze(s3, protocol.SnoozeTonight), protocol.CodeBadRequest)
}

func TestS18_WakeManualAndDue(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToSelf, "")
	_ = e.snooze(seq, protocol.Snooze10m)
	if err := e.uiAct(seq, e.c.Transitions.Wake); err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StateTodo || it.Snooze != nil || e.lastTL(seq).Type != protocol.TLItemWoken || e.lastTL(seq).Text != "移回「需要你」" {
		t.Fatalf("item = %+v", it)
	}
	// 到点唤醒：没到点不动；到点后回到 resume_state 并登记 snooze_due。
	_ = e.snooze(seq, protocol.Snooze10m)
	due := func() {
		e.write(func(tx store.WriteTx) error {
			it, err := tx.Item(seq)
			if err != nil {
				return err
			}
			return e.c.Transitions.WakeDue(e.ctx, tx, it)
		})
	}
	v := e.item(seq).Version
	due()
	if e.item(seq).State != protocol.StateSnoozed || e.item(seq).Version != v {
		t.Fatal("woke before due")
	}
	e.clk.Advance(10 * time.Minute)
	due()
	it = e.item(seq)
	if it.State != protocol.StateTodo || it.Version != v+1 || e.lastTL(seq).Actor != ActorSystem {
		t.Fatalf("item = %+v", it)
	}
	key := "snooze_due|snooze:" + id(seq) + ":2026-12-01T08:10:00.000Z"
	if !slices.Contains(e.notes.keys(), key) {
		t.Fatal(e.notes.keys())
	}
	due() // 已唤醒：什么都不做
	if e.item(seq).Version != v+1 {
		t.Fatal("double wake")
	}
}

func TestS19_WakeWaitingOn(t *testing.T) {
	e := newP3(t)
	seq, _ := e.push(protocol.KindWait, "w1", nil)
	if err := e.uiAct(seq, e.c.Transitions.Wake); err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StateTodo || it.Kind != protocol.KindSelf || it.WaitOnLabel != nil || e.lastTL(seq).Type != protocol.TLItemWoken {
		t.Fatalf("item = %+v", it)
	}
}

func TestS20_ReopenThreeBranches(t *testing.T) {
	e := newP3(t)
	// 有成果 → awaiting_review，holder 恢复为 executor。
	s1 := e.create(protocol.AssignToPool, "")
	l := e.claim(s1, "alpha")
	_ = e.submit(s1, "alpha", l)
	_ = e.uiAct(s1, e.c.Transitions.Accept)
	if err := e.uiAct(s1, e.c.Transitions.Reopen); err != nil {
		t.Fatal(err)
	}
	it := e.item(s1)
	if it.State != protocol.StateAwaitingReview || it.ClosedAt != nil || it.CloseReason != nil || e.lastTL(s1).Text != "你重新打开了事项" {
		t.Fatalf("item = %+v", it)
	}
	e.checkHolder(it, "alpha", "alpha", "")
	// self → todo。
	s2 := e.create(protocol.AssignToSelf, "")
	_ = e.uiAct(s2, e.c.Transitions.Accept)
	_ = e.uiAct(s2, e.c.Transitions.Reopen)
	if e.item(s2).State != protocol.StateTodo {
		t.Fatal(e.item(s2).State)
	}
	// 不是 done 不能重新打开。
	wantCode(t, e.uiAct(s2, e.c.Transitions.Reopen), protocol.CodeInvalidState)
}

func TestS39_ReopenDismissedTaskBackToPending(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToAgent, "alpha")
	e.claim(seq, "alpha")
	if err := e.uiAct(seq, e.c.Transitions.Dismiss); err != nil {
		t.Fatal(err)
	}
	if err := e.uiAct(seq, e.c.Transitions.Reopen); err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StatePending || it.Kind != protocol.KindTask {
		t.Fatalf("item = %+v", it)
	}
	e.checkHolder(it, "", "alpha", "")
	// 来源生成的 wait 类闭环后重新打开 → todo（kind 为 self）。
	w, _ := e.push(protocol.KindWait, "w9", nil)
	_ = e.uiAct(w, e.c.Transitions.Wake)
	_ = e.uiAct(w, e.c.Transitions.Accept)
	_ = e.uiAct(w, e.c.Transitions.Reopen)
	if it := e.item(w); it.State != protocol.StateTodo || it.Kind != protocol.KindSelf {
		t.Fatalf("wait reopen = %+v", it)
	}
}

func TestS41_TextOnlySubmissionCountsAsResult(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	l := e.claim(seq, "alpha")
	_ = e.submit(seq, "alpha", l)
	_ = e.uiAct(seq, e.c.Transitions.Accept)
	_ = e.uiAct(seq, e.c.Transitions.Reopen)
	if e.item(seq).State != protocol.StateAwaitingReview {
		t.Fatal(e.item(seq).State)
	}
}

func TestS21_RaiseAlertDeduplicates(t *testing.T) {
	e := newP3(t)
	raise := func(msg string) *store.Item {
		var it *store.Item
		e.write(func(tx store.WriteTx) error {
			var err error
			it, err = e.c.Transitions.RaiseAlert(e.ctx, tx, AlertSpec{Code: protocol.AlertClientApproval, SubjectID: e.ids["gamma"],
				Title: "Gamma 请求接入", Message: msg})
			return err
		})
		return it
	}
	a := raise("智能体 · gamma")
	it := e.item(a.Seq)
	if it.Kind != protocol.KindAlert || it.State != protocol.StateAlertOpen || it.Alert == nil || it.Alert.Code != protocol.AlertClientApproval ||
		it.Title != "Gamma 请求接入" || e.lastTL(a.Seq).Type != protocol.TLAlertRaised {
		t.Fatalf("alert = %+v", it)
	}
	if !slices.Contains(e.notes.keys(), "approval|approval:"+e.ids["gamma"]) {
		t.Fatal(e.notes.keys())
	}
	b := raise("智能体 · gamma")
	if b.Seq != a.Seq || e.item(a.Seq).Version != 1 {
		t.Fatal("duplicate alert or spurious update")
	}
	c := raise("智能体 · gamma · 名字与已接入的 Gamma2 相似")
	if c.Seq != a.Seq || e.item(a.Seq).Version != 2 || e.item(a.Seq).Alert.Message != "智能体 · gamma · 名字与已接入的 Gamma2 相似" {
		t.Fatal("content not updated")
	}
	// 搁置中的提醒也算未解决（I-10）。
	_ = e.snooze(a.Seq, protocol.Snooze1h)
	if d := raise("x"); d.Seq != a.Seq {
		t.Fatal("snoozed alert duplicated")
	}
	// 来源提醒：origin 指向该来源。
	src := protocol.SourceIDCLIPrefix + e.ids["src"]
	e.write(func(tx store.WriteTx) error {
		it, err := e.c.Transitions.RaiseAlert(e.ctx, tx, AlertSpec{Code: protocol.AlertSourceAuth, SubjectID: src, Title: "脚本需要重新授权",
			Message: "命令行来源", Affected: []string{"a"}})
		if err == nil && (!ptrEq(it.Origin.SourceID, src) || it.Origin.SourceType != protocol.SourceTypeCLI) {
			t.Errorf("origin = %+v", it.Origin)
		}
		return err
	})
}

func TestS22_ResolveAlert(t *testing.T) {
	e := newP3(t)
	var seq int64
	e.write(func(tx store.WriteTx) error {
		it, err := e.c.Transitions.RaiseAlert(e.ctx, tx, AlertSpec{Code: protocol.AlertSourceError, SubjectID: protocol.SourceIDFeishu,
			Title: "飞书需要处理", Message: "读不到密钥"})
		seq = it.Seq
		return err
	})
	_ = e.snooze(seq, protocol.Snooze1h)
	e.write(func(tx store.WriteTx) error {
		return e.c.Transitions.ResolveAlert(e.ctx, tx, protocol.AlertSourceError, protocol.SourceIDFeishu, "")
	})
	it := e.item(seq)
	if it.State != protocol.StateResolved || it.Snooze != nil || e.lastTL(seq).Type != protocol.TLAlertResolved || e.lastTL(seq).Text != "已恢复" {
		t.Fatalf("item = %+v", it)
	}
	// 没有未解决的提醒时什么都不做；之后可以再产生新的（I-10）。
	e.write(func(tx store.WriteTx) error {
		return e.c.Transitions.ResolveAlert(e.ctx, tx, protocol.AlertSourceError, protocol.SourceIDFeishu, "已恢复")
	})
	e.write(func(tx store.WriteTx) error {
		it, err := e.c.Transitions.RaiseAlert(e.ctx, tx, AlertSpec{Code: protocol.AlertSourceError, SubjectID: protocol.SourceIDFeishu, Title: "再次"})
		if err == nil && it.Seq == seq {
			t.Error("resolved alert reused")
		}
		return err
	})
	// 同意接入的文案。
	e.write(func(tx store.WriteTx) error {
		_, err := e.c.Transitions.RaiseAlert(e.ctx, tx, AlertSpec{Code: protocol.AlertClientApproval, SubjectID: e.ids["src"], Title: "New 请求接入"})
		if err != nil {
			return err
		}
		return e.c.Transitions.ResolveAlert(e.ctx, tx, protocol.AlertClientApproval, e.ids["src"], "已同意接入")
	})
}

func TestS23_RemoveHolder(t *testing.T) {
	e := newP3(t)
	running := e.create(protocol.AssignToPool, "")
	l1 := e.claim(running, "alpha")
	review := e.create(protocol.AssignToPool, "")
	l2 := e.claim(review, "alpha")
	_ = e.submit(review, "alpha", l2)
	assigned := e.create(protocol.AssignToAgent, "alpha")
	other := e.create(protocol.AssignToAgent, "beta")
	vReview := e.item(review).Version
	e.write(func(tx store.WriteTx) error { return e.c.Transitions.RemoveHolder(e.ctx, tx, e.ids["alpha"]) })
	it := e.item(running)
	if it.State != protocol.StatePending || it.LeaseHash != nil {
		t.Fatalf("running = %+v", it)
	}
	e.checkHolder(it, "", "alpha", "")
	if r := e.leaseByToken(running, l1); *r.EndReason != protocol.LeaseClientRemoved {
		t.Fatal(r)
	}
	if tl := e.lastTL(running); tl.Type != protocol.TLTaskHolderRemoved || tl.Text != "Alpha 的记录已移除，任务回到待领取" {
		t.Fatal(tl)
	}
	if !slices.Equal(e.events(running, "alpha"), []protocol.WaitReason{protocol.WaitClientRemoved}) {
		t.Fatal(e.events(running, "alpha"))
	}
	if it := e.item(review); it.State != protocol.StateAwaitingReview || it.Version != vReview {
		t.Fatalf("awaiting_review changed: %+v", it)
	}
	e.checkHolder(e.item(review), "alpha", "alpha", "")
	if tl := e.lastTL(assigned); tl.Type != protocol.TLTaskHolderRemoved {
		t.Fatal(tl)
	}
	e.checkHolder(e.item(assigned), "", "", "")
	e.checkHolder(e.item(other), "", "", "beta")
}

func TestS24_DismissClosesWithLease(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	if err := e.uiAct(seq, e.c.Transitions.Dismiss); err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StateDone || *it.CloseReason != protocol.CloseDismissed || e.lastTL(seq).Text != "你标记为不需要处理" ||
		e.lastTL(seq).Type != protocol.TLItemDismissed {
		t.Fatalf("item = %+v", it)
	}
	// self 类 todo 不能“不需要处理”。
	s2 := e.create(protocol.AssignToSelf, "")
	wantCode(t, e.uiAct(s2, e.c.Transitions.Dismiss), protocol.CodeInvalidState)
}

func TestS40_DismissHeldTask(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	lease := e.claim(seq, "alpha")
	_ = e.ask(seq, "alpha", lease)
	_ = e.snooze(seq, protocol.Snooze1h)
	e.addArtifact(seq, "alpha", "art_d")
	if err := e.uiAct(seq, e.c.Transitions.Dismiss); err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StateDone || it.Snooze != nil || it.LeaseHash != nil {
		t.Fatalf("item = %+v", it)
	}
	e.checkHolder(it, "", "alpha", "")
	err := e.update(seq, "alpha", lease, "x")
	wantCode(t, err, protocol.CodeTaskNotHeld)
	if reasonOf(err) != "dismissed" {
		t.Fatal(reasonOf(err))
	}
	if e.artifactState("art_d") != store.ArtifactOrphaned || !slices.Contains(e.arts.drops, fmt.Sprintf("%d@1", seq)) {
		t.Fatal("unattached upload not dropped")
	}
	if !slices.Equal(e.events(seq, "alpha"), []protocol.WaitReason{protocol.WaitDismissed}) {
		t.Fatal(e.events(seq, "alpha"))
	}
}

func TestS25_SourceWaitItem(t *testing.T) {
	e := newP3(t)
	seq, err := e.push(protocol.KindWait, "w1", nil)
	if err != nil {
		t.Fatal(err)
	}
	it := e.item(seq)
	if it.State != protocol.StateWaitingOn || it.Kind != protocol.KindWait || !ptrEq(it.WaitOnLabel, "老王") {
		t.Fatalf("item = %+v", it)
	}
	if tl := e.lastTL(seq); tl.Type != protocol.TLItemCreated || tl.Text != "等待 老王 回复" {
		t.Fatal(tl)
	}
	err = e.try(func(tx store.WriteTx) error {
		_, err := e.c.Transitions.CreateFromSource(e.ctx, tx, NewSourceItem{Kind: protocol.KindWait, Title: "x"})
		return err
	})
	wantCode(t, err, protocol.CodeBadRequest)
}

// ---- S-33 至 S-37 ----

func TestS33_SnoozedItemOperatedByAgent(t *testing.T) {
	e := newP3(t)
	mk := func() (int64, string) {
		seq := e.create(protocol.AssignToPool, "")
		l := e.claim(seq, "alpha")
		_ = e.ask(seq, "alpha", l)
		if err := e.snooze(seq, protocol.Snooze1h); err != nil {
			t.Fatal(err)
		}
		return seq, l
	}
	// update：保持搁置，只改字段。
	s1, l1 := mk()
	if err := e.update(s1, "alpha", l1, "改个标题"); err != nil {
		t.Fatal(err)
	}
	if it := e.item(s1); it.State != protocol.StateSnoozed || it.Title != "改个标题" || it.Snooze.ResumeState != protocol.StateWaitingInput {
		t.Fatalf("update = %+v", it)
	}
	// submit：取消搁置，进入 awaiting_review。
	if err := e.submit(s1, "alpha", l1); err != nil {
		t.Fatal(err)
	}
	if it := e.item(s1); it.State != protocol.StateAwaitingReview || it.Snooze != nil {
		t.Fatalf("submit = %+v", it)
	}
	// release：取消搁置，回到 pending。
	s2, l2 := mk()
	if err := e.release(s2, "alpha", l2, ""); err != nil {
		t.Fatal(err)
	}
	if it := e.item(s2); it.State != protocol.StatePending || it.Snooze != nil {
		t.Fatalf("release = %+v", it)
	}
	// plan、progress、ask 按 waiting_input 判断：INVALID_STATE。
	s3, l3 := mk()
	wantCode(t, e.plan(s3, "alpha", l3, "a"), protocol.CodeInvalidState)
	wantCode(t, e.ask(s3, "alpha", l3), protocol.CodeInvalidState)
}

func TestS34_ReworkGoesToExecutorThenReassign(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	l := e.claim(seq, "alpha")
	_ = e.submit(seq, "alpha", l)
	_ = e.reject(seq, "补充单测")
	// 其他智能体没有资格（它看得到吗？指派给 alpha，beta 看不到 → NOT_FOUND；资格判断为 false）。
	var okA, okB bool
	e.read(func(tx store.ReadTx) error {
		it, _ := tx.Item(seq)
		okA, _ = EligibleByRule(tx, it, e.agent("alpha").Client)
		okB, _ = EligibleByRule(tx, it, e.agent("beta").Client)
		return nil
	})
	if !okA || okB {
		t.Fatalf("eligible alpha=%v beta=%v", okA, okB)
	}
	_, err := e.claimErr(seq, "beta")
	wantCode(t, err, protocol.CodeNotFound)
	// 改派给 beta：beta 拿到返工并看到打回意见与上一轮提交。
	if err := e.assign(seq, "beta"); err != nil {
		t.Fatal(err)
	}
	lb := e.claim(seq, "beta")
	var tv protocol.TaskView
	e.read(func(tx store.ReadTx) error {
		it, _ := tx.Item(seq)
		var err error
		tv, err = e.c.Views.TaskView(e.ctx, tx, it, e.agent("beta"))
		return err
	})
	if tv.ReworkFeedback == nil || *tv.ReworkFeedback != "补充单测" || tv.PreviousSubmission == nil || tv.PreviousSubmission.Round != 1 ||
		!tv.HeldByMe || tv.Round != 2 {
		t.Fatalf("task view = %+v", tv)
	}
	if e.lastTL(seq).Text != "Beta 领取返工（第 2 轮）" || lb == "" {
		t.Fatal(e.lastTL(seq).Text)
	}
}

func TestS35_RemoveHolderInAllStates(t *testing.T) {
	e := newP3(t)
	type c struct {
		name  string
		setup func() (int64, string)
		want  protocol.State
	}
	mk := func(steps ...string) func() (int64, string) {
		return func() (int64, string) {
			seq := e.create(protocol.AssignToPool, "")
			l := e.claim(seq, "alpha")
			for _, s := range steps {
				switch s {
				case "ask":
					_ = e.ask(seq, "alpha", l)
				case "snooze":
					if err := e.snooze(seq, protocol.Snooze1h); err != nil {
						t.Fatal(err)
					}
				case "submit":
					_ = e.submit(seq, "alpha", l)
				}
			}
			return seq, l
		}
	}
	cases := []c{
		{"in_progress", mk(), protocol.StatePending},
		{"waiting_input", mk("ask"), protocol.StatePending},
		{"snoozed_waiting_input", mk("ask", "snooze"), protocol.StatePending},
		{"awaiting_review", mk("submit"), protocol.StateAwaitingReview},
		{"snoozed_awaiting_review", mk("submit", "snooze"), protocol.StateSnoozed},
	}
	seqs := map[string]int64{}
	for _, cs := range cases {
		seqs[cs.name], _ = cs.setup()
	}
	e.write(func(tx store.WriteTx) error {
		cl, _ := tx.Client(e.ids["alpha"])
		cl.State = protocol.ClientRemoved
		if err := tx.UpdateClient(cl); err != nil {
			return err
		}
		return e.c.Transitions.RemoveHolder(e.ctx, tx, e.ids["alpha"])
	})
	for _, cs := range cases {
		it := e.item(seqs[cs.name])
		if it.State != cs.want {
			t.Errorf("%s: state = %s, want %s", cs.name, it.State, cs.want)
		}
		if cs.want == protocol.StatePending && (it.HolderClientID != nil || it.Snooze != nil || e.activeLease(it.Seq) != nil) {
			t.Errorf("%s: not cleared: %+v", cs.name, it)
		}
		if cs.want != protocol.StatePending && !ptrEq(it.HolderClientID, e.ids["alpha"]) {
			t.Errorf("%s: holder cleared", cs.name)
		}
	}
	// 已移除的执行者在视图里标为 removed。
	var iv protocol.ItemView
	e.read(func(tx store.ReadTx) error {
		it, _ := tx.Item(seqs["awaiting_review"])
		var err error
		iv, err = e.c.Views.ItemView(e.ctx, tx, it, false)
		return err
	})
	if iv.Executor == nil || !iv.Executor.Removed {
		t.Fatalf("executor = %+v", iv.Executor)
	}
	p3CheckInvariants(t, e, true)
}

func TestS37_VersionConflict(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	lease := e.claim(seq, "alpha")
	v := e.item(seq).Version
	// 进度更新不会让 expected_version 失效。
	_ = e.plan(seq, "alpha", lease, "a", "b")
	zero := 0
	_ = e.progress(seq, "alpha", lease, &zero, false, "进行中")
	err := e.do(func(tx store.WriteTx) (*store.Item, error) {
		return e.c.Transitions.UserRelease(e.ctx, tx, e.ui(), &protocol.ItemActionParams{ItemID: id(seq), ExpectedVersion: i64(v - 1)})
	})
	wantCode(t, err, protocol.CodeVersionConflict)
	err = e.do(func(tx store.WriteTx) (*store.Item, error) {
		return e.c.Transitions.UserRelease(e.ctx, tx, e.ui(), &protocol.ItemActionParams{ItemID: id(seq), ExpectedVersion: i64(v)})
	})
	if err != nil {
		t.Fatal(err)
	}
	// 缺少 expected_version：BAD_REQUEST。
	err = e.do(func(tx store.WriteTx) (*store.Item, error) {
		return e.c.Transitions.TakeOver(e.ctx, tx, e.ui(), &protocol.ItemActionParams{ItemID: id(seq)})
	})
	wantCode(t, err, protocol.CodeBadRequest)
}

// ---- S-42：I-5 ----

func TestS42_TimelineMatchesVersion(t *testing.T) {
	e := newP3(t)
	type snap struct {
		v, rev int64
		tl     int
	}
	get := func(seq int64) snap {
		it := e.item(seq)
		return snap{it.Version, it.ProgressRev, len(e.timeline(seq))}
	}
	progressTypes := map[protocol.TimelineType]bool{protocol.TLTaskPlanSet: true, protocol.TLTaskStepDone: true}
	check := func(seq int64, name string, act func() error) {
		t.Helper()
		before := get(seq)
		if err := act(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		after := get(seq)
		tl := e.timeline(seq)[before.tl:]
		var normal, prog int
		for _, ev := range tl {
			if progressTypes[ev.Type] {
				prog++
			} else {
				normal++
			}
		}
		switch {
		case after.v == before.v+1 && normal >= 1:
		case after.v == before.v && normal == 0:
			if prog > 0 && after.rev == before.rev {
				t.Fatalf("%s: progress timeline without progress_rev", name)
			}
		default:
			t.Fatalf("%s: version %d→%d with %d timeline events", name, before.v, after.v, normal)
		}
	}
	seq := e.create(protocol.AssignToPool, "")
	var lease string
	check(seq, "assign", func() error { return e.assign(seq, "alpha") })
	check(seq, "claim", func() error { var err error; lease, err = e.claimErr(seq, "alpha"); return err })
	check(seq, "plan", func() error { return e.plan(seq, "alpha", lease, "a", "b") })
	one := 1
	check(seq, "progress", func() error { return e.progress(seq, "alpha", lease, &one, false, "x") })
	check(seq, "progress-text", func() error { return e.progress(seq, "alpha", lease, nil, false, "y") })
	check(seq, "update", func() error { return e.update(seq, "alpha", lease, "新标题") })
	check(seq, "ask", func() error { return e.ask(seq, "alpha", lease) })
	check(seq, "snooze", func() error { return e.snooze(seq, protocol.Snooze10m) })
	check(seq, "wake", func() error { return e.uiAct(seq, e.c.Transitions.Wake) })
	check(seq, "answer", func() error { return e.answer(seq) })
	check(seq, "submit", func() error { return e.submit(seq, "alpha", lease) })
	check(seq, "reject", func() error { return e.reject(seq, "再改") })
	check(seq, "claim2", func() error { var err error; lease, err = e.claimErr(seq, "alpha"); return err })
	_, _ = e.takeover(seq, "alpha")
	check(seq, "user-release", func() error { return e.uiAct(seq, e.c.Transitions.UserRelease) })
	check(seq, "take-over", func() error { return e.uiAct(seq, e.c.Transitions.TakeOver) })
	check(seq, "accept", func() error { return e.uiAct(seq, e.c.Transitions.Accept) })
	check(seq, "reopen", func() error { return e.uiAct(seq, e.c.Transitions.Reopen) })
	// 每条非进度类时间线事件所在的事务，version 恰好加 1：按 cursor 分组核对。
	byCursor := map[int64]int{}
	for _, ev := range e.timeline(seq) {
		if !progressTypes[ev.Type] {
			byCursor[ev.Cursor]++
		}
	}
	if got, want := int64(len(byCursor)), e.item(seq).Version; got != want {
		t.Fatalf("transactions with timeline = %d, version = %d", got, want)
	}
}

// ---- S-30：方法 × 状态 ----

// p3StateCase 是 S-30 的一个起始状态（含 snoozed 的各种 resume_state）。
type p3StateCase struct {
	name  string
	build func(e *p3Env) (seq int64, lease string)
	state protocol.State
	eff   protocol.State
	kind  protocol.Kind
	held  bool // alpha 持有有效租约
}

func p3StateCases() []p3StateCase {
	task := func(steps ...string) func(e *p3Env) (int64, string) {
		return func(e *p3Env) (int64, string) {
			seq := e.create(protocol.AssignToPool, "")
			l := e.claim(seq, "alpha")
			for _, s := range steps {
				var err error
				switch s {
				case "ask":
					err = e.ask(seq, "alpha", l)
				case "submit":
					err = e.submit(seq, "alpha", l)
				case "snooze":
					err = e.snooze(seq, protocol.Snooze1h)
				case "release":
					err = e.release(seq, "alpha", l, "")
				case "accept":
					err = e.uiAct(seq, e.c.Transitions.Accept)
				}
				if err != nil {
					e.t.Fatalf("build %s: %v", s, err)
				}
			}
			return seq, l
		}
	}
	self := func(steps ...string) func(e *p3Env) (int64, string) {
		return func(e *p3Env) (int64, string) {
			seq := e.create(protocol.AssignToSelf, "")
			for _, s := range steps {
				switch s {
				case "snooze":
					_ = e.snooze(seq, protocol.Snooze1h)
				case "accept":
					_ = e.uiAct(seq, e.c.Transitions.Accept)
				}
			}
			return seq, "bogus-lease"
		}
	}
	alert := func(steps ...string) func(e *p3Env) (int64, string) {
		return func(e *p3Env) (int64, string) {
			var seq int64
			subj := e.ids["gamma"]
			e.write(func(tx store.WriteTx) error {
				it, err := e.c.Transitions.RaiseAlert(e.ctx, tx, AlertSpec{Code: protocol.AlertClientApproval, SubjectID: subj, Title: "X 请求接入"})
				if it != nil {
					seq = it.Seq
				}
				return err
			})
			for _, s := range steps {
				switch s {
				case "snooze":
					_ = e.snooze(seq, protocol.Snooze1h)
				case "resolve":
					e.write(func(tx store.WriteTx) error {
						return e.c.Transitions.ResolveAlert(e.ctx, tx, protocol.AlertClientApproval, subj, "")
					})
				}
			}
			return seq, "bogus-lease"
		}
	}
	wait := func(e *p3Env) (int64, string) {
		seq, err := e.push(protocol.KindWait, fmt.Sprintf("w%d", time.Now().UnixNano()), nil)
		if err != nil {
			e.t.Fatal(err)
		}
		return seq, "bogus-lease"
	}
	return []p3StateCase{
		{"pending", task("release"), protocol.StatePending, protocol.StatePending, protocol.KindTask, false},
		{"in_progress", task(), protocol.StateInProgress, protocol.StateInProgress, protocol.KindTask, true},
		{"waiting_input", task("ask"), protocol.StateWaitingInput, protocol.StateWaitingInput, protocol.KindTask, true},
		{"awaiting_review", task("submit"), protocol.StateAwaitingReview, protocol.StateAwaitingReview, protocol.KindTask, false},
		{"snoozed/waiting_input", task("ask", "snooze"), protocol.StateSnoozed, protocol.StateWaitingInput, protocol.KindTask, true},
		{"snoozed/awaiting_review", task("submit", "snooze"), protocol.StateSnoozed, protocol.StateAwaitingReview, protocol.KindTask, false},
		{"done/task", task("submit", "accept"), protocol.StateDone, protocol.StateDone, protocol.KindTask, false},
		{"todo", self(), protocol.StateTodo, protocol.StateTodo, protocol.KindSelf, false},
		{"snoozed/todo", self("snooze"), protocol.StateSnoozed, protocol.StateTodo, protocol.KindSelf, false},
		{"done/self", self("accept"), protocol.StateDone, protocol.StateDone, protocol.KindSelf, false},
		{"alert_open", alert(), protocol.StateAlertOpen, protocol.StateAlertOpen, protocol.KindAlert, false},
		{"snoozed/alert_open", alert("snooze"), protocol.StateSnoozed, protocol.StateAlertOpen, protocol.KindAlert, false},
		{"resolved", alert("resolve"), protocol.StateResolved, protocol.StateResolved, protocol.KindAlert, false},
		{"waiting_on", wait, protocol.StateWaitingOn, protocol.StateWaitingOn, protocol.KindWait, false},
	}
}

type p3Method struct {
	name  string
	agent bool
	// ok 判断按 §5.3 的“前置”是否允许（state 为事项当前 state，eff 为有效状态）。
	ok  func(sc p3StateCase) bool
	run func(e *p3Env, seq int64, lease string) error
}

func p3Methods() []p3Method {
	in := func(s protocol.State, set ...protocol.State) bool { return slices.Contains(set, s) }
	ui := func(name string, f func(c *Core) func(context.Context, store.WriteTx, Principal, *protocol.ItemActionParams) (*store.Item, error),
		ok func(sc p3StateCase) bool) p3Method {
		return p3Method{name: name, ok: ok, run: func(e *p3Env, seq int64, _ string) error { return e.uiAct(seq, f(e.c)) }}
	}
	return []p3Method{
		{name: "assign", ok: func(sc p3StateCase) bool { return sc.state == protocol.StatePending },
			run: func(e *p3Env, seq int64, _ string) error { return e.assign(seq, "beta") }},
		ui("take_over", func(c *Core) func(context.Context, store.WriteTx, Principal, *protocol.ItemActionParams) (*store.Item, error) {
			return c.Transitions.TakeOver
		}, func(sc p3StateCase) bool { return sc.state == protocol.StatePending }),
		{name: "answer", ok: func(sc p3StateCase) bool { return sc.state == protocol.StateWaitingInput },
			run: func(e *p3Env, seq int64, _ string) error { return e.answer(seq) }},
		ui("release", func(c *Core) func(context.Context, store.WriteTx, Principal, *protocol.ItemActionParams) (*store.Item, error) {
			return c.Transitions.UserRelease
		}, func(sc p3StateCase) bool { return in(sc.state, protocol.StateInProgress, protocol.StateWaitingInput) }),
		ui("accept", func(c *Core) func(context.Context, store.WriteTx, Principal, *protocol.ItemActionParams) (*store.Item, error) {
			return c.Transitions.Accept
		}, func(sc p3StateCase) bool { return in(sc.state, protocol.StateAwaitingReview, protocol.StateTodo) }),
		{name: "reject", ok: func(sc p3StateCase) bool {
			return sc.state == protocol.StateAwaitingReview && sc.kind == protocol.KindTask
		},
			run: func(e *p3Env, seq int64, _ string) error { return e.reject(seq, "改") }},
		{name: "snooze", ok: func(sc p3StateCase) bool {
			return in(sc.state, protocol.StateWaitingInput, protocol.StateAwaitingReview, protocol.StateTodo, protocol.StateAlertOpen)
		}, run: func(e *p3Env, seq int64, _ string) error { return e.snooze(seq, protocol.Snooze1h) }},
		ui("wake", func(c *Core) func(context.Context, store.WriteTx, Principal, *protocol.ItemActionParams) (*store.Item, error) {
			return c.Transitions.Wake
		}, func(sc p3StateCase) bool { return in(sc.state, protocol.StateSnoozed, protocol.StateWaitingOn) }),
		ui("reopen", func(c *Core) func(context.Context, store.WriteTx, Principal, *protocol.ItemActionParams) (*store.Item, error) {
			return c.Transitions.Reopen
		}, func(sc p3StateCase) bool { return sc.state == protocol.StateDone }),
		ui("dismiss", func(c *Core) func(context.Context, store.WriteTx, Principal, *protocol.ItemActionParams) (*store.Item, error) {
			return c.Transitions.Dismiss
		}, func(sc p3StateCase) bool {
			return in(sc.eff, protocol.StatePending, protocol.StateInProgress, protocol.StateWaitingInput) && sc.kind == protocol.KindTask
		}),
		{name: "tasks.plan", agent: true, ok: func(sc p3StateCase) bool { return sc.state == protocol.StateInProgress },
			run: func(e *p3Env, seq int64, l string) error { return e.plan(seq, "alpha", l, "a") }},
		{name: "tasks.progress", agent: true, ok: func(sc p3StateCase) bool { return sc.state == protocol.StateInProgress },
			run: func(e *p3Env, seq int64, l string) error { return e.progress(seq, "alpha", l, nil, false, "x") }},
		{name: "tasks.update", agent: true, ok: func(sc p3StateCase) bool {
			return in(sc.eff, protocol.StateInProgress, protocol.StateWaitingInput)
		}, run: func(e *p3Env, seq int64, l string) error { return e.update(seq, "alpha", l, "新标题") }},
		{name: "tasks.ask", agent: true, ok: func(sc p3StateCase) bool { return sc.state == protocol.StateInProgress },
			run: func(e *p3Env, seq int64, l string) error { return e.ask(seq, "alpha", l) }},
		{name: "tasks.submit", agent: true, ok: func(sc p3StateCase) bool {
			return in(sc.eff, protocol.StateInProgress, protocol.StateWaitingInput)
		}, run: func(e *p3Env, seq int64, l string) error { return e.submit(seq, "alpha", l) }},
		{name: "tasks.release", agent: true, ok: func(sc p3StateCase) bool {
			return in(sc.eff, protocol.StateInProgress, protocol.StateWaitingInput)
		}, run: func(e *p3Env, seq int64, l string) error { return e.release(seq, "alpha", l, "") }},
	}
}

func TestS30_MethodStateMatrix(t *testing.T) {
	for _, m := range p3Methods() {
		t.Run(m.name, func(t *testing.T) {
			e := newP3(t)
			for _, sc := range p3StateCases() {
				seq, lease := sc.build(e)
				if got := e.item(seq); got.State != sc.state || EffectiveState(got) != sc.eff {
					t.Fatalf("%s: built state %s/%s", sc.name, got.State, EffectiveState(got))
				}
				err := m.run(e, seq, lease)
				var want protocol.ErrorCode
				switch {
				case m.agent && sc.kind != protocol.KindTask:
					want = protocol.CodeNotFound // §5.11：self、wait、alert 对智能体不可见
				case m.agent && !sc.held:
					want = protocol.CodeTaskNotHeld // 第 10 级先于第 12 级
				case !m.ok(sc):
					want = protocol.CodeInvalidState
				}
				if codeOf(err) != want {
					t.Errorf("%s × %s: err = %v, want %q", m.name, sc.name, err, want)
				}
			}
			p3CheckInvariants(t, e, false)
		})
	}
}

// ---- S-31、S-32：I-1、I-2、I-3、I-11 的随机测试 ----

// p3CheckInvariants 检查全部事项的 I-2，以及 pending 事项的 I-3、I-11（§4.3）。
// allowRemovedHolder 为 true 时允许 awaiting_review 保留已移除的持有者（T23 的例外）。
func p3CheckInvariants(t testing.TB, e *p3Env, allowRemovedHolder bool) {
	t.Helper()
	e.read(func(tx store.ReadTx) error { return p3CheckInvariantsTx(t, tx, allowRemovedHolder) })
}

func p3CheckInvariantsTx(t testing.TB, tx store.ReadTx, allowRemovedHolder bool) error {
	t.Helper()
	items, err := tx.ListItems(store.ItemQuery{})
	if err != nil {
		return err
	}
	return p3CheckItemsTx(t, tx, items, allowRemovedHolder)
}

func p3CheckItemsTx(t testing.TB, tx store.ReadTx, items []*store.Item, allowRemovedHolder bool) error {
	t.Helper()
	agents, err := tx.ListClients(store.ClientQuery{Kinds: []protocol.ClientKind{protocol.ClientAgent}})
	if err != nil {
		return err
	}
	for _, it := range items {
		eff := EffectiveState(it)
		heldState := slices.Contains([]protocol.State{protocol.StateInProgress, protocol.StateWaitingInput, protocol.StateAwaitingReview}, eff)
		leaseState := eff == protocol.StateInProgress || eff == protocol.StateWaitingInput
		if heldState != (it.HolderClientID != nil) {
			t.Fatalf("I-2 holder: %s state=%s/%s holder=%v", it.ID(), it.State, eff, deref(it.HolderClientID))
		}
		if it.HolderClientID != nil {
			valid := slices.ContainsFunc(agents, func(a *store.Client) bool {
				return a.ID == *it.HolderClientID && (a.State == protocol.ClientApproved || allowRemovedHolder && eff == protocol.StateAwaitingReview && a.State == protocol.ClientRemoved)
			})
			if !valid {
				t.Fatalf("I-2 invalid holder %s on %s", *it.HolderClientID, it.ID())
			}
		}
		if it.HolderClientID != nil && !ptrEq(it.ExecutorClientID, *it.HolderClientID) {
			t.Fatalf("I-2 executor: %s holder=%v executor=%v", it.ID(), deref(it.HolderClientID), deref(it.ExecutorClientID))
		}
		act, err := tx.ActiveLease(it.Seq)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if leaseState {
			if act == nil || it.LeaseHash == nil || act.LeaseHash != *it.LeaseHash || act.ClientID != *it.HolderClientID ||
				act.ClaimGen != it.ClaimGen {
				t.Fatalf("I-2 lease: %s state=%s lease=%+v item.lease=%v", it.ID(), eff, act, deref(it.LeaseHash))
			}
		} else if act != nil || it.LeaseHash != nil {
			t.Fatalf("I-2 no lease: %s state=%s lease=%+v", it.ID(), eff, act)
		}
		if it.State == protocol.StatePending {
			for _, a := range agents {
				ok, err := EligibleByRule(tx, it, a)
				if err != nil {
					return err
				}
				if it.AssigneeClientID != nil && ok && a.ID != *it.AssigneeClientID {
					t.Fatalf("I-3: %s assigned to %s but eligible for %s", it.ID(), *it.AssigneeClientID, a.ID)
				}
				if it.AssigneeClientID == nil && it.Origin.Trust == protocol.TrustThirdParty && ok {
					routes, err := tx.RouteAgents(deref(it.Origin.SourceID))
					if err != nil {
						return err
					}
					if len(routes) == 0 {
						t.Fatalf("I-11: third-party %s eligible for %s without route", it.ID(), a.ID)
					}
				}
			}
		}
	}
	return nil
}

// Record every affected item, including all targets of a single RemoveHolder.
type p3StepTx struct {
	store.WriteTx
	touched map[int64]bool
}

func (tx p3StepTx) InsertItem(it *store.Item) error {
	if err := tx.WriteTx.InsertItem(it); err != nil {
		return err
	}
	tx.touched[it.Seq] = true
	return nil
}
func (tx p3StepTx) UpdateItem(it *store.Item) error {
	tx.touched[it.Seq] = true
	return tx.WriteTx.UpdateItem(it)
}

// p3Random 运行随机调用序列：智能体与来源的全部方法，加上不会闭环的 UI 动作（扩大状态覆盖）。
// 每一步在 Savepoint 里执行，失败只回滚这一步；每一步之后在同一事务内检查 I-1、I-2、I-3、I-11。
func p3Random(t testing.TB, steps int, seed int64, closing bool) {
	e := newP3(t)
	rng := rand.New(rand.NewSource(seed))
	agents := []string{"alpha", "beta", "gamma"}
	leases := map[int64][]string{} // 每个事项见过的租约（含已结束的、伪造的）
	var seqs []int64
	src := protocol.SourceIDCLIPrefix + e.ids["src"]
	refN := 0
	pick := func() (int64, bool) {
		if len(seqs) == 0 {
			return 0, false
		}
		return seqs[rng.Intn(len(seqs))], true
	}
	leaseFor := func(seq int64) string {
		ls := leases[seq]
		if len(ls) == 0 || rng.Intn(10) == 0 {
			return "forged-" + fmt.Sprint(rng.Int())
		}
		return ls[rng.Intn(len(ls))]
	}
	const batch = 250
	done := 0

	source := e.source()
	stats := map[string]int{}
	for done < steps {
		e.write(func(tx store.WriteTx) error {
			for i := 0; i < batch && done < steps; i++ {
				done++
				e.clk.Advance(time.Duration(rng.Intn(120)) * time.Second)
				who := agents[rng.Intn(len(agents))]
				var cl *store.Client
				cl, _ = tx.Client(e.ids[who])
				ap := Principal{Role: protocol.RoleAgent, Client: cl}
				nops := 22
				if closing {
					nops = 27
				}
				op := rng.Intn(nops)
				stepSeqs := map[int64]bool{}
				err := tx.Savepoint(func(inner store.WriteTx) error {
					tx := p3StepTx{inner, stepSeqs}
					seq, have := pick()
					if have {
						stepSeqs[seq] = true
					}
					switch op {
					case 0, 1: // 来源投递（task/self/wait），偶尔带指派
						refN++
						kinds := []protocol.Kind{protocol.KindTask, protocol.KindTask, protocol.KindSelf, protocol.KindWait}
						in := NewSourceItem{Kind: kinds[rng.Intn(len(kinds))], Title: "msg", RefKey: fmt.Sprint(refN),
							Origin: protocol.Origin{SourceID: &src, SourceType: protocol.SourceTypeCLI, ChannelLabel: "脚本",
								Trust: protocol.TrustThirdParty, ContentTrust: protocol.ContentTrustThirdParty}}
						if in.Kind == protocol.KindWait {
							in.WaitOnLabel = sp("某人")
						}
						if in.Kind == protocol.KindTask && rng.Intn(2) == 0 {
							in.AssigneeID = sp(e.ids[agents[rng.Intn(3)]])
						}
						it, err := e.c.Transitions.CreateFromSource(e.ctx, tx, in)
						if err == nil {
							seqs = append(seqs, it.Seq)
						}
						return err
					case 2: // 自登记
						it, l, err := e.c.Transitions.Track(e.ctx, tx, ap, &protocol.TasksTrackParams{Title: "自登记"})
						if err == nil {
							seqs = append(seqs, it.Seq)
							leases[it.Seq] = append(leases[it.Seq], l)
						}
						return err
					case 3: // 快速记录（ui，不闭环）
						kinds := []protocol.AssignToKind{protocol.AssignToPool, protocol.AssignToSelf, protocol.AssignToAgent}
						in := &protocol.ItemsCreateParams{Title: "记一下", AssignTo: protocol.AssignTo{Kind: kinds[rng.Intn(3)]}}
						if in.AssignTo.Kind == protocol.AssignToAgent {
							in.AssignTo.ClientID = sp(e.ids[agents[rng.Intn(3)]])
						}
						it, err := e.c.Transitions.CreateManual(e.ctx, tx, e.ui(), in)
						if err == nil {
							seqs = append(seqs, it.Seq)
						}
						return err
					case 4, 5: // 领取（模拟 P07）
						if !have {
							return nil
						}
						it, err := e.c.Visibility.GetVisible(e.ctx, tx, ap, id(seq), "")
						if err != nil {
							return err
						}
						if ok, _ := EligibleByRule(tx, it, cl); !ok {
							return errNotEligible()
						}
						l, err := e.c.ApplyClaim(e.ctx, tx, ap, it, nil)
						if err == nil {
							leases[seq] = append(leases[seq], l)
						}
						return err
					case 6: // 接手
						if !have {
							return nil
						}
						it, err := e.c.Visibility.GetVisible(e.ctx, tx, ap, id(seq), "")
						if err != nil {
							return err
						}
						l, err := e.c.ApplyTakeover(e.ctx, tx, ap, it, nil)
						if err == nil {
							leases[seq] = append(leases[seq], l)
						}
						return err
					case 7: // 重放轮换
						if !have {
							return nil
						}
						it, err := tx.Item(seq)
						if err != nil {
							return err
						}
						l, err := e.c.RotateLease(e.ctx, tx, ap, it)
						if err == nil {
							leases[seq] = append(leases[seq], l)
						}
						return err
					case 8:
						if !have {
							return nil
						}
						_, err := e.c.Transitions.Plan(e.ctx, tx, ap, &protocol.TasksPlanParams{TaskID: id(seq), Lease: leaseFor(seq), Steps: []string{"a", "b"}})
						return err
					case 9:
						if !have {
							return nil
						}
						st := rng.Intn(3)
						_, err := e.c.Transitions.Progress(e.ctx, tx, ap, &protocol.TasksProgressParams{TaskID: id(seq), Lease: leaseFor(seq), Step: &st})
						return err
					case 10:
						if !have {
							return nil
						}
						_, err := e.c.Transitions.Update(e.ctx, tx, ap, &protocol.TasksUpdateParams{TaskID: id(seq), Lease: leaseFor(seq), Title: sp(fmt.Sprint("t", rng.Intn(5)))})
						return err
					case 11, 12:
						if !have {
							return nil
						}
						_, err := e.c.Transitions.Ask(e.ctx, tx, ap, &protocol.TasksAskParams{TaskID: id(seq), Lease: leaseFor(seq), Question: "?"})
						return err
					case 13, 14:
						if !have {
							return nil
						}
						_, err := e.c.Transitions.Submit(e.ctx, tx, ap, &protocol.TasksSubmitParams{TaskID: id(seq), Lease: leaseFor(seq), Summary: "ok"})
						return err
					case 15:
						if !have {
							return nil
						}
						_, err := e.c.Transitions.AgentRelease(e.ctx, tx, ap, &protocol.TasksReleaseParams{TaskID: id(seq), Lease: leaseFor(seq), Reason: sp("r")})
						return err
					case 16: // 智能体或来源试图闭环（I-1）：必须失败
						if !have {
							return nil
						}
						it, _ := tx.Item(seq)
						v := it.Version
						for _, p := range []Principal{ap, source, SystemPrincipal} {
							if _, err := e.c.Transitions.Accept(e.ctx, tx, p, &protocol.ItemActionParams{ItemID: id(seq), ExpectedVersion: &v}); err == nil {
								t.Fatalf("I-1: %v closed %s", p.Role, id(seq))
							}
							if _, err := e.c.Transitions.Dismiss(e.ctx, tx, p, &protocol.ItemActionParams{ItemID: id(seq), ExpectedVersion: &v}); err == nil {
								t.Fatalf("I-1: %v dismissed %s", p.Role, id(seq))
							}
						}
						return nil
					}
					// 17–21：不闭环的 UI 动作，扩大状态覆盖；22–26（closing）：闭环、重新打开、自己处理、移除持有者。
					if !have {
						return nil
					}
					if op == 26 {
						return e.c.Transitions.RemoveHolder(e.ctx, tx, e.ids[agents[rng.Intn(3)]])
					}
					it, err := tx.Item(seq)
					if err != nil {
						return err
					}
					v := &it.Version
					act := &protocol.ItemActionParams{ItemID: id(seq), ExpectedVersion: v}
					switch op {
					case 17:
						_, err = e.c.Transitions.Answer(e.ctx, tx, e.ui(), &protocol.ItemsAnswerParams{ItemID: id(seq), Text: "a", ExpectedVersion: v})
					case 18:
						_, err = e.c.Transitions.Reject(e.ctx, tx, e.ui(), &protocol.ItemsRejectParams{ItemID: id(seq), Feedback: "f", ExpectedVersion: v})
					case 19:
						_, err = e.c.Transitions.Snooze(e.ctx, tx, e.ui(), &protocol.ItemsSnoozeParams{ItemID: id(seq), Option: protocol.Snooze10m, ExpectedVersion: v})
					case 20:
						if rng.Intn(2) == 0 {
							_, err = e.c.Transitions.Wake(e.ctx, tx, e.ui(), act)
						} else {
							_, err = e.c.Transitions.UserRelease(e.ctx, tx, e.ui(), act)
						}
					case 21:
						to := protocol.Some(e.ids[agents[rng.Intn(3)]])
						if rng.Intn(3) == 0 {
							to = protocol.Null[string]()
						}
						_, err = e.c.Transitions.Assign(e.ctx, tx, e.ui(), &protocol.ItemsAssignParams{ItemID: id(seq), ClientID: to, ExpectedVersion: v})
					case 22:
						_, err = e.c.Transitions.Accept(e.ctx, tx, e.ui(), act)
					case 23:
						_, err = e.c.Transitions.Dismiss(e.ctx, tx, e.ui(), act)
					case 24:
						_, err = e.c.Transitions.Reopen(e.ctx, tx, e.ui(), act)
					case 25:
						_, err = e.c.Transitions.TakeOver(e.ctx, tx, e.ui(), act)
					}
					return err
				})
				var pe *protocol.Error
				if err != nil && !errors.As(err, &pe) {
					t.Fatalf("step %d op %d: unexpected error %v", done, op, err)
				}
				if len(stepSeqs) > 0 {
					stats[fmt.Sprintf("op%02d:%s", op, codeOf(err))]++
				}
				// 偶尔让到点的搁置被唤醒（系统）。
				if rng.Intn(20) == 0 {
					due, err := tx.ListItems(store.ItemQuery{SnoozeDueBefore: e.clk.Now()})
					if err != nil {
						return err
					}
					for _, it := range due {
						if err := e.c.Transitions.WakeDue(e.ctx, tx, it); err != nil {
							return err
						}
						stepSeqs[it.Seq] = true
					}
				}
				// I-2、I-3、I-11：每一步检查本步触及的事项（新建的、被操作的、被唤醒的）。
				var touched []*store.Item
				for seq := range stepSeqs {
					it, err := tx.Item(seq)
					if err != nil {
						return err
					}
					if !closing && it.State == protocol.StateDone {
						t.Fatalf("I-1: step %d produced done %s", done, it.ID())
					}
					touched = append(touched, it)
				}
				if err := p3CheckItemsTx(t, tx, touched, false); err != nil {
					return err
				}

			}
			return nil
		})
	}
	p3CheckInvariants(t, e, false)
	// 覆盖面：领取、提交、提问都真的成功过。
	for _, k := range []string{"op04:", "op13:", "op11:", "op06:", "op07:"} {
		if closing {
			break // 闭环操作会让大部分事项很快离开 pending，覆盖面另由 S-31 保证
		}
		n := 0
		for s, c := range stats {
			if strings.HasPrefix(s, k) && strings.HasSuffix(s, ":") {
				n += c
			}
		}
		if n == 0 {
			t.Errorf("random test never succeeded at %s (stats %v)", k, stats)
		}
	}
}

func TestS31_S32_RandomInvariants(t *testing.T) {
	p3Random(t, 10000, 31, false)
}

// S-32 的补充：加入用户闭环、重新打开、自己处理与移除持有者（T15、T20、T5、T23、T24），只检查 I-2、I-3、I-11。
func TestS32b_RandomInvariantsWithClosing(t *testing.T) {
	p3Random(t, 2000, 32, true)
}

func TestFull_S31_S32_RandomInvariants(t *testing.T) {
	for seed := int64(1); seed <= 10; seed++ {
		t.Run(fmt.Sprintf("seed_%d", seed), func(t *testing.T) {
			t.Parallel()
			p3Random(t, 100000, seed, false)
			p3Random(t, 100000, seed+100, true)
		})
	}
}

// ---- 评审回归 ----

// 第 2 轮的第一个问题与第 1 轮的问题 collapse_key 不同（§12.2 input:<id>:<exchange seq>，seq 在事项内递增）。
func TestS10b_InputKeyUniqueAcrossRounds(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	l := e.claim(seq, "alpha")
	_ = e.ask(seq, "alpha", l)
	_ = e.answer(seq)
	_ = e.submit(seq, "alpha", l)
	_ = e.reject(seq, "改")
	l2 := e.claim(seq, "alpha")
	if err := e.ask(seq, "alpha", l2); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, k := range e.notes.keys() {
		if strings.HasPrefix(k, "input|") {
			keys = append(keys, k)
		}
	}
	if len(keys) != 2 || keys[0] == keys[1] {
		t.Fatalf("input keys = %v", keys)
	}
}

// 收回、不需要处理、移除都不撤回未回答的问题（撤销 T14、T24 后事项回到 waiting_input，问题必须仍然开着）；
// 下一位持有者提问时撤回遗留问题；视图只在等待输入时显示“当前问题”。
func TestS14b_ReleaseKeepsQuestionForUndo(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	l := e.claim(seq, "alpha")
	_ = e.ask(seq, "alpha", l)
	if err := e.uiAct(seq, e.c.Transitions.UserRelease); err != nil {
		t.Fatal(err)
	}
	var exs []store.Exchange
	e.read(func(tx store.ReadTx) error { var err error; exs, err = tx.Exchanges(seq, 0); return err })
	if len(exs) != 1 || exs[0].Withdrawn {
		t.Fatalf("exchanges = %+v", exs)
	}
	e.read(func(tx store.ReadTx) error {
		it, _ := tx.Item(seq)
		v, err := e.c.Views.ItemView(e.ctx, tx, it, false)
		if v.Question != nil {
			t.Error("pending item shows a question")
		}
		return err
	})
	l2 := e.claim(seq, "beta")
	if err := e.ask(seq, "beta", l2); err != nil {
		t.Fatal(err)
	}
	e.read(func(tx store.ReadTx) error { var err error; exs, err = tx.Exchanges(seq, 0); return err })
	if len(exs) != 2 || !exs[0].Withdrawn || exs[1].Withdrawn || exs[1].Seq != 2 {
		t.Fatalf("exchanges = %+v", exs)
	}
}

// T6b 的第 10 级先于第 12 级：看得到（凭曾经的租约）但不是持有者，且状态也不对。
func TestP03b_TakeoverNotHeldBeforeState(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	la := e.claim(seq, "alpha")
	_ = e.release(seq, "alpha", la, "")
	lb := e.claim(seq, "beta")
	_ = e.submit(seq, "beta", lb)
	err := e.try(func(tx store.WriteTx) error {
		p := e.agent("alpha")
		it, err := e.c.Visibility.GetVisible(e.ctx, tx, p, id(seq), la)
		if err != nil {
			return err
		}
		_, err = e.c.ApplyTakeover(e.ctx, tx, p, it, nil)
		return err
	})
	wantCode(t, err, protocol.CodeTaskNotHeld)
	if reasonOf(err) != "released" {
		t.Fatal(reasonOf(err))
	}
}

func TestValidate_ClaimAndSnooze(t *testing.T) {
	e := newP3(t)
	tr := true
	cases := []struct {
		p     *protocol.TasksClaimParams
		field string
	}{
		{&protocol.TasksClaimParams{}, "task_id"},
		{&protocol.TasksClaimParams{TaskID: sp("1"), Next: &tr}, "task_id"},
		{&protocol.TasksClaimParams{Next: &tr, Takeover: &tr}, "takeover"},
		{&protocol.TasksClaimParams{Next: &tr, WaitS: func() *int { v := 301; return &v }()}, "wait_s"},
		{&protocol.TasksClaimParams{TaskID: sp("1"), Resume: &protocol.Resume{Template: "vim", SessionID: "x"}}, "resume"},
		{&protocol.TasksClaimParams{TaskID: sp("1"), Resume: &protocol.Resume{Template: protocol.ResumeCindy, SessionID: "abc:1"}}, ""},
		// AM-025（§8.3）：claude-code、codex 的 session_id 作为命令行参数，不能以 - 开头；cindy 是会话链接，不受此限。
		{&protocol.TasksClaimParams{TaskID: sp("1"), Resume: &protocol.Resume{Template: protocol.ResumeClaudeCode, SessionID: "-abc", Cwd: sp("/tmp")}}, "resume"},
		{&protocol.TasksClaimParams{TaskID: sp("1"), Resume: &protocol.Resume{Template: protocol.ResumeCodex, SessionID: "-abc", Cwd: sp("/tmp")}}, "resume"},
		{&protocol.TasksClaimParams{TaskID: sp("1"), Resume: &protocol.Resume{Template: protocol.ResumeCindy, SessionID: "-abc"}}, ""},
		{&protocol.TasksClaimParams{TaskID: sp("1"), Resume: &protocol.Resume{Template: protocol.ResumeClaudeCode, SessionID: "abc-1", Cwd: sp("/tmp")}}, ""},
	}
	for i, c := range cases {
		err := ValidateTransitionParams(c.p)
		if c.field == "" {
			if err != nil {
				t.Errorf("case %d: %v", i, err)
			}
			continue
		}
		var pe *protocol.Error
		if !errors.As(err, &pe) || pe.Details[protocol.DetailField] != c.field {
			t.Errorf("case %d: err = %v, want field %s", i, err, c.field)
		}
	}
	// tasks.track 走同一个 ValidateResume：codex 的 session_id 以 - 开头同样被拒绝。
	for i, in := range []*protocol.TasksTrackParams{
		{Title: "自登记", Resume: &protocol.Resume{Template: protocol.ResumeCodex, SessionID: "-abc", Cwd: sp("/tmp")}},
		{Title: "自登记", Resume: &protocol.Resume{Template: protocol.ResumeClaudeCode, SessionID: "-abc", Cwd: sp("/tmp")}},
	} {
		err := ValidateTransitionParams(in)
		var pe *protocol.Error
		if !errors.As(err, &pe) || pe.Code != protocol.CodeBadRequest || pe.Details[protocol.DetailField] != "resume" {
			t.Errorf("track case %d: err = %v, want BAD_REQUEST field=resume", i, err)
		}
	}
	for _, in := range []*protocol.TasksTrackParams{
		{Title: "自登记", Resume: &protocol.Resume{Template: protocol.ResumeCindy, SessionID: "-abc"}},
		{Title: "自登记", Resume: &protocol.Resume{Template: protocol.ResumeCodex, SessionID: "abc-1", Cwd: sp("/tmp")}},
	} {
		if err := ValidateTransitionParams(in); err != nil {
			t.Errorf("track %+v: %v", in.Resume, err)
		}
	}
	e.clk.SetWall(time.Date(2026, 12, 1, 19, 50, 0, 0, time.UTC))
	wantCode(t, e.c.ValidateSnooze(protocol.SnoozeTonight), protocol.CodeBadRequest)
	if err := e.c.ValidateSnooze(protocol.SnoozeTomorrow); err != nil {
		t.Fatal(err)
	}
}

func TestReviewMessageSummaryLimits(t *testing.T) {
	e := newP3(t)
	msg := "�" + strings.Repeat("文", 550)
	e.write(func(tx store.WriteTx) error {
		item, err := e.c.Transitions.CreateFromSource(e.ctx, tx, NewSourceItem{Title: msg, Summary: msg, Origin: protocol.Origin{SourceType: protocol.SourceTypeFeishu}})
		if err != nil {
			return err
		}
		if item.Title != TruncateRunes(msg, 60) || item.Summary != TruncateRunes(msg, 280) {
			t.Fatalf("message bounds or content changed: %q %q", item.Title, item.Summary)
		}
		return nil
	})
}

func TestReviewReplayReasonAcrossGenerations(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	first := e.claim(seq, "alpha")
	second, err := e.takeover(seq, "alpha")
	if err != nil || first == second {
		t.Fatalf("takeover: %v", err)
	}
	if err := e.submit(seq, "alpha", second); err != nil {
		t.Fatal(err)
	}
	err = e.try(func(tx store.WriteTx) error {
		it, err := tx.Item(seq)
		if err != nil {
			return err
		}
		_, err = e.c.RotateLease(e.ctx, tx, e.agent("alpha"), it)
		return err
	})
	if reasonOf(err) != "submitted" {
		t.Fatalf("expected latest generation, got %v", err)
	}
}
