package core

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// ---- P14 测试环境：真实 store（临时目录）+ 可注入时钟 + 记录型注入依赖 ----

var p14T0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// p14Notifier 是 P11 的替身：按 collapse_key 去重（与 store 的唯一约束一致），记录通知意图。
type p14Notifier struct {
	mu   sync.Mutex
	keys map[string]Intent
	got  []Intent
}

func newP14Notifier() *p14Notifier { return &p14Notifier{keys: map[string]Intent{}} }

func (n *p14Notifier) Intent(_ context.Context, _ store.WriteTx, in Intent) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, dup := n.keys[in.CollapseKey]; dup {
		return nil
	}
	n.keys[in.CollapseKey] = in
	n.got = append(n.got, in)
	return nil
}

func (n *p14Notifier) snapshot() []Intent {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]Intent(nil), n.got...)
}

type p14Env struct {
	t     testing.TB
	ctx   context.Context
	st    store.Store
	c     *Core
	clk   *FakeClock
	notes *p14Notifier
	ids   map[string]string
}

func p14New(t testing.TB) *p14Env {
	t.Helper()
	dir := t.TempDir()
	ctx := context.Background()
	st, err := store.Open(ctx, store.Options{Path: filepath.Join(dir, "loopback.db"), BackupDir: filepath.Join(dir, "backups")})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	e := &p14Env{t: t, ctx: ctx, st: st, clk: NewFakeClock(p14T0, nil), notes: newP14Notifier(),
		ids: map[string]string{}}
	e.c = New(Deps{Store: st, Config: config.Defaults(), Clock: e.clk, Version: "test", Notifier: e.notes})
	e.write(func(tx store.WriteTx) error {
		now := p14T0
		if err := tx.InsertClient(&store.Client{ID: "cli_ALPHA", Kind: protocol.ClientAgent, Name: "alpha",
			DisplayName: "Alpha", Letter: "A", State: protocol.ClientApproved, TokenHash: "h-alpha", CredentialGen: 1,
			CreatedAt: now, ApprovedAt: &now}); err != nil {
			return err
		}
		if err := tx.InsertClient(&store.Client{ID: "cli_SRC", Kind: protocol.ClientSource, Name: "src", DisplayName: "脚本",
			Letter: "S", State: protocol.ClientApproved, TokenHash: "h-src", CredentialGen: 1, CreatedAt: now, ApprovedAt: &now}); err != nil {
			return err
		}
		e.ids["alpha"], e.ids["src"] = "cli_ALPHA", "cli_SRC"
		return nil
	})
	return e
}

func (e *p14Env) write(fn func(tx store.WriteTx) error) store.Commit {
	e.t.Helper()
	c, err := e.st.Write(e.ctx, fn)
	if err != nil {
		e.t.Fatalf("write: %v", err)
	}
	return c
}

func (e *p14Env) try(fn func(tx store.WriteTx) error) error {
	_, err := e.st.Write(e.ctx, fn)
	return err
}

func (e *p14Env) read(fn func(tx store.ReadTx) error) {
	e.t.Helper()
	if err := e.st.Read(e.ctx, fn); err != nil {
		e.t.Fatalf("read: %v", err)
	}
}

func (e *p14Env) ui() Principal { return Principal{Role: protocol.RoleUI} }

func (e *p14Env) src() Principal {
	e.t.Helper()
	var cl *store.Client
	e.read(func(tx store.ReadTx) error { var err error; cl, err = tx.Client(e.ids["src"]); return err })
	return Principal{Role: protocol.RoleSource, Client: cl}
}

func (e *p14Env) item(seq int64) *store.Item {
	e.t.Helper()
	var it *store.Item
	e.read(func(tx store.ReadTx) error { var err error; it, err = tx.Item(seq); return err })
	return it
}

func (e *p14Env) source(id string) *store.Source {
	e.t.Helper()
	var s *store.Source
	e.read(func(tx store.ReadTx) error { var err error; s, err = tx.Source(id); return err })
	return s
}

func (e *p14Env) listItems() []*store.Item {
	e.t.Helper()
	var out []*store.Item
	e.read(func(tx store.ReadTx) error { var err error; out, err = tx.ListItems(store.ItemQuery{}); return err })
	return out
}

func (e *p14Env) timeline(seq int64) []store.TimelineEvent {
	e.t.Helper()
	var out []store.TimelineEvent
	e.read(func(tx store.ReadTx) error { var err error; out, err = tx.Timeline(seq); return err })
	return out
}

// push 在一个独立写事务里调用 Sources.Push。
func (e *p14Env) push(in *protocol.ItemsPushParams) (*protocol.ItemsPushResult, error) {
	var res *protocol.ItemsPushResult
	err := e.try(func(tx store.WriteTx) error {
		var err error
		res, err = e.c.Sources.Push(e.ctx, tx, e.src(), in)
		return err
	})
	return res, err
}

func (e *p14Env) report(status protocol.ReportStatus, msg *string) error {
	return e.try(func(tx store.WriteTx) error {
		return e.c.Sources.Report(e.ctx, tx, e.src(), &protocol.SourcesReportParams{Status: status, Message: msg})
	})
}

func (e *p14Env) pause(sourceID string, paused bool) error {
	return e.try(func(tx store.WriteTx) error {
		return e.c.Sources.Pause(e.ctx, tx, e.ui(), &protocol.SourcesPauseParams{SourceID: sourceID, Paused: &paused})
	})
}

func (e *p14Env) setStatus(sourceID string, status protocol.SourceStatus, msg string) error {
	return e.try(func(tx store.WriteTx) error {
		return e.c.Sources.SetStatus(e.ctx, tx, sourceID, status, msg)
	})
}

// p14Alerts 返回某 (code, subject) 的未解决提醒（含搁置中的）。
func (e *p14Env) p14Alerts(code protocol.AlertCode, subject string) []*store.Item {
	e.t.Helper()
	var out []*store.Item
	for _, it := range e.listItems() {
		if it.Kind == protocol.KindAlert && it.Alert != nil && it.Alert.Code == code && it.Alert.SubjectID == subject &&
			(it.State == protocol.StateAlertOpen || (it.State == protocol.StateSnoozed && it.Snooze != nil && it.Snooze.ResumeState == protocol.StateAlertOpen)) {
			out = append(out, it)
		}
	}
	return out
}

func p14Code(t testing.TB, err error) protocol.ErrorCode {
	t.Helper()
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	if err == nil {
		return ""
	}
	return "GO:" + protocol.ErrorCode(err.Error())
}

func p14Field(t testing.TB, err error) string {
	t.Helper()
	var pe *protocol.Error
	if errors.As(err, &pe) {
		if f, ok := pe.Details[protocol.DetailField].(string); ok {
			return f
		}
	}
	return ""
}

func p14WantCode(t testing.TB, err error, want protocol.ErrorCode) {
	t.Helper()
	if got := p14Code(t, err); got != want {
		t.Fatalf("err = %v, want %s", err, want)
	}
}

func p14WantField(t testing.TB, err error, want string) {
	t.Helper()
	p14WantCode(t, err, protocol.CodeBadRequest)
	if got := p14Field(t, err); got != want {
		t.Fatalf("field = %q, want %q (err = %v)", got, want, err)
	}
}

func p14Sp(s string) *string { return &s }

func p14SrcID(e *p14Env) string { return protocol.SourceIDCLIPrefix + e.ids["src"] }

// ---- R-06：items.push ----

// TestR06_ItemsPushDedupKindsAssign 覆盖 §6.5.3、§9.3、§5.3 T1/T1b/T25：去重、三种 kind、assign 校验、信任标记与时间线。
func TestR06_ItemsPushDedupKindsAssign(t *testing.T) {
	e := p14New(t)

	res, err := e.push(&protocol.ItemsPushParams{Ref: "r1", Title: "部署失败\n详情见附件", Summary: p14Sp("第二行"), ChannelLabel: p14Sp("CI")})
	if err != nil {
		t.Fatal(err)
	}
	if res.Deduplicated || res.ItemID != protocol.FormatItemID(1) {
		t.Fatalf("first push = %+v", res)
	}
	it := e.item(1)
	if it.State != protocol.StatePending || it.Kind != protocol.KindTask || it.Round != 1 ||
		it.Title != "部署失败" || it.Summary != "第二行" || it.AssigneeClientID != nil {
		t.Fatalf("item = %+v", it)
	}
	if it.Origin.Trust != protocol.TrustThirdParty || it.Origin.ContentTrust != protocol.ContentTrustThirdParty ||
		it.Origin.SourceType != protocol.SourceTypeCLI || it.Origin.ChannelLabel != "CI" ||
		it.Origin.SourceID == nil || *it.Origin.SourceID != p14SrcID(e) ||
		it.Origin.Ref == nil || it.Origin.Ref.Key == nil || *it.Origin.Ref.Key != "r1" {
		t.Fatalf("origin = %+v", it.Origin)
	}
	tl := e.timeline(1)
	if len(tl) != 2 || tl[0].Type != protocol.TLItemCreated || tl[0].Text != "收到脚本消息" ||
		tl[0].Data[protocol.TimelineDataReason] != "cli_push" || tl[1].Type != protocol.TLItemQueued ||
		tl[0].Actor != "source:"+p14SrcID(e) {
		t.Fatalf("timeline = %+v", tl)
	}
	if src := e.source(p14SrcID(e)); src == nil || src.LastEventAt == nil || src.Status != protocol.SourceOK {
		t.Fatalf("cli source = %+v", src)
	}

	// 同一 ref 再投递：返回已有事项，Deduplicated=true，不产生新事项。
	again, err := e.push(&protocol.ItemsPushParams{Ref: "r1", Title: "第二条"})
	if err != nil || !again.Deduplicated || again.ItemID != res.ItemID {
		t.Fatalf("dedupe = %+v %v", again, err)
	}
	if n := len(e.listItems()); n != 1 {
		t.Fatalf("items = %d", n)
	}
	// 不同 ref、不同来源的同一 ref 互不影响。
	if _, err := e.push(&protocol.ItemsPushParams{Ref: "r2", Title: "第二件事"}); err != nil {
		t.Fatal(err)
	}

	// kind=self 进入 todo。
	self, err := e.push(&protocol.ItemsPushParams{Ref: "s1", Title: "自登记事项", Kind: protocol.PushKindSelf})
	if err != nil {
		t.Fatal(err)
	}
	seq, _ := protocol.ParseItemID(self.ItemID)
	if it := e.item(seq); it.State != protocol.StateTodo || it.Kind != protocol.KindSelf {
		t.Fatalf("self = %+v", it)
	}
	// kind=wait 进入 waiting_on，wait_on_label 必填。
	wait, err := e.push(&protocol.ItemsPushParams{Ref: "w1", Title: "等回复", Kind: protocol.PushKindWait, WaitOnLabel: p14Sp("老王")})
	if err != nil {
		t.Fatal(err)
	}
	wseq, _ := protocol.ParseItemID(wait.ItemID)
	if it := e.item(wseq); it.State != protocol.StateWaitingOn || it.WaitOnLabel == nil || *it.WaitOnLabel != "老王" {
		t.Fatalf("wait = %+v", it)
	}
	if tl := e.timeline(wseq); len(tl) != 1 || tl[0].Text != "等待 老王 回复" {
		t.Fatalf("wait timeline = %+v", tl)
	}
	_, err = e.push(&protocol.ItemsPushParams{Ref: "w2", Title: "等回复", Kind: protocol.PushKindWait})
	p14WantField(t, err, "wait_on_label")

	// assign 按名字或 client_id 解析，必须是已批准的智能体。
	assigned, err := e.push(&protocol.ItemsPushParams{Ref: "a1", Title: "指派", Assign: p14Sp("alpha")})
	if err != nil {
		t.Fatal(err)
	}
	aseq, _ := protocol.ParseItemID(assigned.ItemID)
	if it := e.item(aseq); it.AssigneeClientID == nil || *it.AssigneeClientID != e.ids["alpha"] {
		t.Fatalf("assigned = %+v", it.AssigneeClientID)
	}
	if _, err := e.push(&protocol.ItemsPushParams{Ref: "a2", Title: "指派", Assign: p14Sp(e.ids["alpha"])}); err != nil {
		t.Fatalf("assign by client_id: %v", err)
	}
	_, err = e.push(&protocol.ItemsPushParams{Ref: "a3", Title: "指派", Assign: p14Sp("不存在")})
	p14WantCode(t, err, protocol.CodeNotEligible)
	_, err = e.push(&protocol.ItemsPushParams{Ref: "a4", Title: "指派", Assign: p14Sp("src")})
	p14WantCode(t, err, protocol.CodeNotEligible)
	// 指派只用于 task（T1）；self 带指派不可领。
	_, err = e.push(&protocol.ItemsPushParams{Ref: "a5", Title: "指派", Kind: protocol.PushKindSelf, Assign: p14Sp("alpha")})
	p14WantCode(t, err, protocol.CodeNotEligible)
}

// TestR06_ItemsPushPaused 覆盖 §9.3：暂停期间 items.push 返回 SOURCE_PAUSED，恢复后可以继续投递。
func TestR06_ItemsPushPaused(t *testing.T) {
	e := p14New(t)
	if _, err := e.push(&protocol.ItemsPushParams{Ref: "r0", Title: "先投一条"}); err != nil {
		t.Fatal(err)
	}
	if err := e.pause(p14SrcID(e), true); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if src := e.source(p14SrcID(e)); src.Status != protocol.SourcePaused {
		t.Fatalf("status = %s", src.Status)
	}
	_, err := e.push(&protocol.ItemsPushParams{Ref: "r1", Title: "暂停期间"})
	p14WantCode(t, err, protocol.CodeSourcePaused)
	// 暂停不影响已有 ref 的去重判断之外的新事项：恢复后可以投递。
	if err := e.pause(p14SrcID(e), false); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if src := e.source(p14SrcID(e)); src.Status != protocol.SourceOK {
		t.Fatalf("status = %s", src.Status)
	}
	if _, err := e.push(&protocol.ItemsPushParams{Ref: "r1", Title: "暂停期间"}); err != nil {
		t.Fatal(err)
	}
}

// TestR06_ItemsPushValidation 覆盖 §6.5.3、§4.2：ref 长度、标题、kind、url 白名单。
func TestR06_ItemsPushValidation(t *testing.T) {
	e := p14New(t)
	cases := []struct {
		name  string
		in    protocol.ItemsPushParams
		field string
	}{
		{"空 ref", protocol.ItemsPushParams{Title: "x"}, "ref"},
		{"空白 ref", protocol.ItemsPushParams{Ref: "   ", Title: "x"}, "ref"},
		{"超长 ref", protocol.ItemsPushParams{Ref: strings.Repeat("r", 129), Title: "x"}, "ref"},
		{"空标题", protocol.ItemsPushParams{Ref: "r", Title: "  \n "}, "title"},
		{"非法 kind", protocol.ItemsPushParams{Ref: "r", Title: "x", Kind: "alert"}, "kind"},
		{"非法 url", protocol.ItemsPushParams{Ref: "r", Title: "x", URL: p14Sp("ftp://example.com/a")}, "url"},
		{"脚本 url", protocol.ItemsPushParams{Ref: "r", Title: "x", URL: p14Sp("javascript:alert(1)")}, "url"},
		{"无主机 https", protocol.ItemsPushParams{Ref: "r", Title: "x", URL: p14Sp("https:///a")}, "url"},
	}
	for _, c := range cases {
		_, err := e.push(&c.in)
		p14WantField(t, err, c.field)
	}
	if n := len(e.listItems()); n != 0 {
		t.Fatalf("rejected pushes created %d items", n)
	}
	// 白名单内的 scheme 都可以。
	for i, u := range []string{"https://example.com/x", "http://example.com/x", "lark://open.feishu.cn/x", "feishu://x"} {
		if _, err := e.push(&protocol.ItemsPushParams{Ref: protocol.FormatItemID(int64(i + 1)), Title: "链接", URL: p14Sp(u)}); err != nil {
			t.Fatalf("%s: %v", u, err)
		}
	}
}

// TestR06_ItemsPushUntrustedTruncation 覆盖 §4.2、§17.6、R-03：不可信字段的正规化与截断；store_summary=false 也生效。
func TestR06_ItemsPushUntrustedTruncation(t *testing.T) {
	e := p14New(t)
	long := strings.Repeat("字", 200)
	res, err := e.push(&protocol.ItemsPushParams{Ref: "t1", Title: long + "\n第二行", Summary: p14Sp(strings.Repeat("摘", 600)),
		SenderLabel: p14Sp("  某 人 ")})
	if err != nil {
		t.Fatal(err)
	}
	seq, _ := protocol.ParseItemID(res.ItemID)
	it := e.item(seq)
	if runeLen(it.Title) != MaxTitle || !strings.HasSuffix(it.Title, "…") {
		t.Fatalf("title = %q (%d)", it.Title, runeLen(it.Title))
	}
	if strings.Contains(it.Title, "\n") || strings.Contains(it.Title, "第二行") {
		t.Fatalf("title 未切行：%q", it.Title)
	}
	if runeLen(it.Summary) != MaxSummary || !strings.HasSuffix(it.Summary, "…") {
		t.Fatalf("summary = %d", runeLen(it.Summary))
	}
	if it.Origin.SenderLabel == nil || *it.Origin.SenderLabel != "某 人" {
		t.Fatalf("sender = %+v", it.Origin.SenderLabel)
	}
	// 控制字符去掉、连续空白合并。
	r2, err := e.push(&protocol.ItemsPushParams{Ref: "t2", Title: "a\x00\x07  b\t\tc"})
	if err != nil {
		t.Fatal(err)
	}
	s2, _ := protocol.ParseItemID(r2.ItemID)
	if got := e.item(s2).Title; got != "a b c" {
		t.Fatalf("title = %q", got)
	}
	// 未给 channel_label 时用来源显示名。
	if got := e.item(s2).Origin.ChannelLabel; got != "脚本" {
		t.Fatalf("channel_label = %q", got)
	}
	// privacy.store_summary=false 对 items.push 也生效（R-03）。
	e.write(func(tx store.WriteTx) error {
		s, err := tx.Settings()
		if err != nil {
			return err
		}
		s[protocol.SettingPrivacyStoreSummary] = false
		return tx.PutSettings(s)
	})
	r3, err := e.push(&protocol.ItemsPushParams{Ref: "t3", Title: "隐私", Summary: p14Sp("不该落盘")})
	if err != nil {
		t.Fatal(err)
	}
	s3, _ := protocol.ParseItemID(r3.ItemID)
	if got := e.item(s3).Summary; got != "" {
		t.Fatalf("summary = %q", got)
	}
}

// TestP14_CliSourceAutoCreated 覆盖 §4.1.9：来源行缺失时按已批准的来源客户端补建，之后复用同一行。
func TestP14_CliSourceAutoCreated(t *testing.T) {
	e := p14New(t)
	if _, err := e.push(&protocol.ItemsPushParams{Ref: "r1", Title: "x"}); err != nil {
		t.Fatal(err)
	}
	src := e.source(p14SrcID(e))
	if src == nil || src.Type != protocol.SourceTypeCLI || src.DisplayName != "脚本" || src.Letter != "S" || src.Status != protocol.SourceOK {
		t.Fatalf("source = %+v", src)
	}
	first := src.StatusSince
	e.clk.SetWall(p14T0.Add(time.Minute))
	if _, err := e.push(&protocol.ItemsPushParams{Ref: "r2", Title: "y"}); err != nil {
		t.Fatal(err)
	}
	if got := e.source(p14SrcID(e)); !got.StatusSince.Equal(first) {
		t.Fatalf("status_since changed on normal push: %v → %v", first, got.StatusSince)
	}
}

// ---- R-07：sources.report 与提醒 ----

// TestR07_ReportAlerts 覆盖 §6.5.3、§9.6、T21/T22、§12.2：三种状态、提醒产生与解决、blocked 意图、I-10。
func TestR07_ReportAlerts(t *testing.T) {
	e := p14New(t)
	srcID := p14SrcID(e)

	// auth_failed → SOURCE_AUTH 提醒 + blocked 意图。
	if err := e.report(protocol.ReportStatusAuthFailed, p14Sp("token 过期")); err != nil {
		t.Fatal(err)
	}
	src := e.source(srcID)
	if src.Status != protocol.SourceAuthFailed || src.StatusMessage != "token 过期" {
		t.Fatalf("source = %+v", src)
	}
	alerts := e.p14Alerts(protocol.AlertSourceAuth, srcID)
	if len(alerts) != 1 {
		t.Fatalf("alerts = %d", len(alerts))
	}
	alert := alerts[0]
	if alert.Title != "脚本需要重新授权" || alert.Origin.ChannelLabel != "系统提醒" ||
		alert.Origin.SourceID == nil || *alert.Origin.SourceID != srcID || alert.Origin.SourceType != protocol.SourceTypeCLI {
		t.Fatalf("alert = %+v origin=%+v", alert, alert.Origin)
	}
	blocked := e.notes.snapshot()
	if len(blocked) != 1 || blocked[0].Category != protocol.NotifyBlocked ||
		blocked[0].CollapseKey != "source:"+srcID+":"+protocol.NewTime(src.StatusSince).String() ||
		blocked[0].Title != "脚本需要处理" || blocked[0].ItemSeq == nil || *blocked[0].ItemSeq != alert.Seq {
		t.Fatalf("blocked = %+v", blocked)
	}
	// 同一状态重复上报：不产生新提醒，也不重复通知（I-10、§12.2）。
	e.clk.SetWall(p14T0.Add(time.Minute))
	if err := e.report(protocol.ReportStatusAuthFailed, p14Sp("token 过期")); err != nil {
		t.Fatal(err)
	}
	if n := len(e.p14Alerts(protocol.AlertSourceAuth, srcID)); n != 1 {
		t.Fatalf("alerts = %d", n)
	}
	if n := len(e.notes.snapshot()); n != 1 {
		t.Fatalf("blocked = %d", n)
	}
	if got := e.source(srcID); !got.StatusSince.Equal(p14T0) {
		t.Fatalf("status_since moved without a transition: %v", got.StatusSince)
	}

	// error → SOURCE_ERROR 提醒（正文取 status_message）。
	if err := e.report(protocol.ReportStatusError, p14Sp("回调 500")); err != nil {
		t.Fatal(err)
	}
	others := e.p14Alerts(protocol.AlertSourceError, srcID)
	if len(others) != 1 || others[0].Summary != "回调 500" || others[0].Title != "脚本需要处理" {
		t.Fatalf("error alert = %+v", others)
	}
	if n := len(e.notes.snapshot()); n != 2 {
		t.Fatalf("blocked = %d", n)
	}

	// ok 解决两个提醒（T22「已恢复」），并清空状态消息。
	if err := e.report(protocol.ReportStatusOK, nil); err != nil {
		t.Fatal(err)
	}
	if n := len(e.p14Alerts(protocol.AlertSourceAuth, srcID)) + len(e.p14Alerts(protocol.AlertSourceError, srcID)); n != 0 {
		t.Fatalf("unresolved alerts = %d", n)
	}
	for _, seq := range []int64{alert.Seq, others[0].Seq} {
		it := e.item(seq)
		if it.State != protocol.StateResolved || it.ClosedAt == nil {
			t.Fatalf("alert %d = %+v", seq, it)
		}
		if tl := e.timeline(seq); tl[len(tl)-1].Type != protocol.TLAlertResolved || tl[len(tl)-1].Text != "已恢复" {
			t.Fatalf("alert timeline = %+v", tl[len(tl)-1])
		}
	}
	if src := e.source(srcID); src.Status != protocol.SourceOK || src.StatusMessage != "" {
		t.Fatalf("source = %+v", src)
	}
}

// TestP14_ReportValidation 覆盖 §6.5.3：status 取值与 message 长度。
func TestP14_ReportValidation(t *testing.T) {
	e := p14New(t)
	p14WantCode(t, e.report("weird", nil), protocol.CodeBadRequest)
	p14WantCode(t, e.report(protocol.ReportStatusOK, p14Sp(strings.Repeat("m", 201))), protocol.CodeBadRequest)
	if n := len(e.listItems()); n != 0 {
		t.Fatalf("items = %d", n)
	}
}

// TestP14_SetStatusFeishu 覆盖 §9.6、AM-008 P03-7：飞书适配器路径（secret_unavailable → SOURCE_ERROR，unconfigured 解决）。
func TestP14_SetStatusFeishu(t *testing.T) {
	e := p14New(t)
	if err := e.ensureBuiltin(); err != nil {
		t.Fatal(err)
	}
	// 读不到密钥 → SOURCE_ERROR（§9.6）。
	if err := e.setStatus(protocol.SourceIDFeishu, protocol.SourceSecretUnavailable, "读不到密钥"); err != nil {
		t.Fatal(err)
	}
	alerts := e.p14Alerts(protocol.AlertSourceError, protocol.SourceIDFeishu)
	if len(alerts) != 1 || alerts[0].Title != "飞书需要处理" || alerts[0].Summary != "读不到密钥" ||
		alerts[0].Origin.SourceType != protocol.SourceTypeFeishu {
		t.Fatalf("alerts = %+v", alerts)
	}
	blocked := e.notes.snapshot()
	if len(blocked) != 1 || blocked[0].Category != protocol.NotifyBlocked || blocked[0].Body != "读不到密钥" {
		t.Fatalf("blocked = %+v", blocked)
	}
	// 恢复为 unconfigured 时提醒自动解决（T22）。
	if err := e.setStatus(protocol.SourceIDFeishu, protocol.SourceUnconfigured, ""); err != nil {
		t.Fatal(err)
	}
	if n := len(e.p14Alerts(protocol.AlertSourceError, protocol.SourceIDFeishu)); n != 0 {
		t.Fatalf("unresolved = %d", n)
	}
	// 状态消息超过 200 字符时截断（§6.5.3 的长度上限）。
	if err := e.setStatus(protocol.SourceIDFeishu, protocol.SourceError, strings.Repeat("错", 260)); err != nil {
		t.Fatal(err)
	}
	if got := e.source(protocol.SourceIDFeishu); runeLen(got.StatusMessage) != MaxStatusMessage || !strings.HasSuffix(got.StatusMessage, "…") {
		t.Fatalf("status_message = %d", runeLen(got.StatusMessage))
	}
	// 不存在的来源返回 NOT_FOUND。
	p14WantCode(t, e.setStatus("src_nope", protocol.SourceOK, ""), protocol.CodeNotFound)
}

// TestP14_EnsureBuiltin 覆盖 §4.1.9：建出 src_manual、src_feishu 两行；重复调用与已有行都不改。
func TestP14_EnsureBuiltin(t *testing.T) {
	e := p14New(t)
	if err := e.ensureBuiltin(); err != nil {
		t.Fatal(err)
	}
	manual := e.source(protocol.SourceIDManual)
	if manual == nil || manual.Type != protocol.SourceTypeManual || manual.DisplayName != "手动记录" || manual.Letter != "M" ||
		manual.Status != protocol.SourceOK {
		t.Fatalf("manual = %+v", manual)
	}
	feishu := e.source(protocol.SourceIDFeishu)
	if feishu == nil || feishu.Type != protocol.SourceTypeFeishu || feishu.DisplayName != "飞书" || feishu.Letter != "飞" ||
		feishu.Status != protocol.SourceUnconfigured {
		t.Fatalf("feishu = %+v", feishu)
	}
	// 再调用一次：不改变已有行（状态、时间都不动）。
	e.clk.SetWall(p14T0.Add(time.Hour))
	if err := e.ensureBuiltin(); err != nil {
		t.Fatal(err)
	}
	if got := e.source(protocol.SourceIDManual); !got.StatusSince.Equal(manual.StatusSince) || got.Status != manual.Status {
		t.Fatalf("manual changed: %+v", got)
	}
	// 已有来源（例如飞书已配置）保持原样。
	if err := e.setStatus(protocol.SourceIDFeishu, protocol.SourceOK, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.ensureBuiltin(); err != nil {
		t.Fatal(err)
	}
	if got := e.source(protocol.SourceIDFeishu); got.Status != protocol.SourceOK {
		t.Fatalf("feishu overwritten: %+v", got)
	}
	// 只建两行，不产生事项或提醒。
	if n := len(e.listItems()); n != 0 {
		t.Fatalf("items = %d", n)
	}
}

func (e *p14Env) ensureBuiltin() error {
	return e.try(func(tx store.WriteTx) error { return e.c.Sources.EnsureBuiltin(e.ctx, tx) })
}

// TestR07_RemoveSourceResolvesAlerts 覆盖 §6.5.4、§9.3、§4.1.9、I-10：移除来源即移除客户端、删路由、解决提醒，已有事项保留。
func TestR07_RemoveSourceResolvesAlerts(t *testing.T) {
	e := p14New(t)
	srcID := p14SrcID(e)
	res, err := e.push(&protocol.ItemsPushParams{Ref: "r1", Title: "投递一件"})
	if err != nil {
		t.Fatal(err)
	}
	e.write(func(tx store.WriteTx) error {
		return tx.AddRoute(protocol.Route{SourceID: srcID, ClientID: e.ids["alpha"]})
	})
	if err := e.report(protocol.ReportStatusAuthFailed, p14Sp("过期")); err != nil {
		t.Fatal(err)
	}
	if err := e.report(protocol.ReportStatusError, p14Sp("500")); err != nil {
		t.Fatal(err)
	}
	var routesBefore []protocol.Route
	e.read(func(tx store.ReadTx) error { var err error; routesBefore, err = tx.Routes(); return err })
	if len(routesBefore) != 1 {
		t.Fatalf("routes before = %+v", routesBefore)
	}

	if err := e.try(func(tx store.WriteTx) error {
		return e.c.Sources.Remove(e.ctx, tx, e.ui(), &protocol.SourceIDParams{SourceID: srcID})
	}); err != nil {
		t.Fatal(err)
	}
	if e.src().Client.State != protocol.ClientRemoved {
		t.Fatal("client still active")
	}
	if src := e.source(srcID); src.Status != protocol.SourceRemoved {
		t.Fatalf("source = %+v", src)
	}
	e.read(func(tx store.ReadTx) error {
		routes, err := tx.Routes()
		if err != nil {
			return err
		}
		if len(routes) != 0 {
			t.Errorf("routes after remove = %+v", routes)
		}
		return nil
	})
	if n := len(e.p14Alerts(protocol.AlertSourceAuth, srcID)) + len(e.p14Alerts(protocol.AlertSourceError, srcID)); n != 0 {
		t.Fatalf("unresolved alerts = %d", n)
	}
	seq, _ := protocol.ParseItemID(res.ItemID)
	if it := e.item(seq); it == nil || it.State != protocol.StatePending || it.Origin.SourceID == nil || *it.Origin.SourceID != srcID {
		t.Fatalf("item after remove = %+v", it)
	}
	// 再移除一次是幂等的（来源已是 removed）。
	if err := e.try(func(tx store.WriteTx) error {
		return e.c.Sources.Remove(e.ctx, tx, e.ui(), &protocol.SourceIDParams{SourceID: srcID})
	}); err != nil {
		t.Fatalf("second remove: %v", err)
	}
}

// TestP14_RemoveSourceChecks 覆盖 §6.5.4、§6.3：只用于命令行来源；权限与来源存在性。
func TestP14_RemoveSourceChecks(t *testing.T) {
	e := p14New(t)
	remove := func(p Principal, sourceID string) error {
		return e.try(func(tx store.WriteTx) error {
			return e.c.Sources.Remove(e.ctx, tx, p, &protocol.SourceIDParams{SourceID: sourceID})
		})
	}
	if err := e.ensureBuiltin(); err != nil {
		t.Fatal(err)
	}
	p14WantCode(t, remove(e.ui(), protocol.SourceIDManual), protocol.CodeBadRequest)
	p14WantCode(t, remove(e.ui(), protocol.SourceIDFeishu), protocol.CodeBadRequest)
	p14WantCode(t, remove(e.ui(), "src_nope"), protocol.CodeNotFound)
	p14WantCode(t, remove(e.src(), p14SrcID(e)), protocol.CodeForbidden)
	p14WantCode(t, remove(e.ui(), ""), protocol.CodeBadRequest)
}

// TestP14_PauseChecks 覆盖 §6.5.4、§9.3、§9.6：暂停/恢复的状态与提醒解决；参数与权限。
func TestP14_PauseChecks(t *testing.T) {
	e := p14New(t)
	if err := e.ensureBuiltin(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.push(&protocol.ItemsPushParams{Ref: "r1", Title: "x"}); err != nil {
		t.Fatal(err)
	}
	srcID := p14SrcID(e)
	// 暂停来自 auth_failed 的来源时，提醒自动解决（§9.6：paused 是自动解决条件）。
	if err := e.report(protocol.ReportStatusAuthFailed, p14Sp("过期")); err != nil {
		t.Fatal(err)
	}
	if n := len(e.p14Alerts(protocol.AlertSourceAuth, srcID)); n != 1 {
		t.Fatalf("alerts = %d", n)
	}
	if err := e.pause(srcID, true); err != nil {
		t.Fatal(err)
	}
	if src := e.source(srcID); src.Status != protocol.SourcePaused || src.StatusMessage != "" {
		t.Fatalf("source = %+v", src)
	}
	if n := len(e.p14Alerts(protocol.AlertSourceAuth, srcID)); n != 0 {
		t.Fatalf("unresolved = %d", n)
	}
	// 参数与权限。
	p14WantCode(t, e.pause(protocol.SourceIDManual, true), protocol.CodeBadRequest)
	p14WantCode(t, e.pause("src_nope", true), protocol.CodeNotFound)
	p14WantCode(t, e.try(func(tx store.WriteTx) error {
		return e.c.Sources.Pause(e.ctx, tx, e.ui(), &protocol.SourcesPauseParams{SourceID: srcID})
	}), protocol.CodeBadRequest)
	p14WantCode(t, e.try(func(tx store.WriteTx) error {
		return e.c.Sources.Pause(e.ctx, tx, e.src(), &protocol.SourcesPauseParams{SourceID: srcID, Paused: p14BoolPtr(true)})
	}), protocol.CodeForbidden)
	// 恢复后回到 ok。
	if err := e.pause(srcID, false); err != nil {
		t.Fatal(err)
	}
	if src := e.source(srcID); src.Status != protocol.SourceOK {
		t.Fatalf("source = %+v", src)
	}
}

func p14BoolPtr(b bool) *bool { return &b }

// TestP14_PushRequiresSourceRole 覆盖 §6.3：只有来源身份能投递与上报。
func TestP14_PushRequiresSourceRole(t *testing.T) {
	e := p14New(t)
	_, err := func() (*protocol.ItemsPushResult, error) {
		var res *protocol.ItemsPushResult
		err := e.try(func(tx store.WriteTx) error {
			var err error
			res, err = e.c.Sources.Push(e.ctx, tx, e.ui(), &protocol.ItemsPushParams{Ref: "r", Title: "x"})
			return err
		})
		return res, err
	}()
	p14WantCode(t, err, protocol.CodeForbidden)
	err = e.try(func(tx store.WriteTx) error {
		return e.c.Sources.Report(e.ctx, tx, Principal{Role: protocol.RoleAgent, Client: &store.Client{ID: e.ids["alpha"]}},
			&protocol.SourcesReportParams{Status: protocol.ReportStatusOK})
	})
	p14WantCode(t, err, protocol.CodeForbidden)
}

func TestP14_ConcurrentPushAndClaim(t *testing.T) {
	e := p14New(t)
	p := e.src()
	const workers = 8
	start := make(chan struct{})
	type result struct {
		push *protocol.ItemsPushResult
		err  error
	}
	results := make(chan result, workers)
	for i := 0; i < workers; i++ {
		go func() {
			<-start
			var res *protocol.ItemsPushResult
			err := e.try(func(tx store.WriteTx) error {
				var err error
				res, err = e.c.Sources.Push(e.ctx, tx, p, &protocol.ItemsPushParams{Ref: "same", Title: "消息"})
				return err
			})
			results <- result{res, err}
		}()
	}
	close(start)
	created := 0
	for i := 0; i < workers; i++ {
		r := <-results
		if r.err != nil {
			t.Fatal(r.err)
		}
		if !r.push.Deduplicated {
			created++
		}
	}
	if created != 1 || len(e.listItems()) != 1 {
		t.Fatal("duplicate creation", created)
	}
	claim := func() error {
		return e.try(func(tx store.WriteTx) error {
			agent, err := tx.Client(e.ids["alpha"])
			if err != nil {
				return err
			}
			_, _, err = e.c.Claims.ClaimOnce(e.ctx, tx, Principal{Role: protocol.RoleAgent, Client: agent}, claimNext())
			return err
		})
	}
	p14WantCode(t, claim(), protocol.CodeNoTaskAvailable)
	e.write(func(tx store.WriteTx) error {
		return tx.AddRoute(protocol.Route{SourceID: p14SrcID(e), ClientID: e.ids["alpha"]})
	})
	if err := claim(); err != nil {
		t.Fatal(err)
	}
}

func TestP14_RemovalPaths(t *testing.T) {
	for _, path := range []string{"sources.remove", "clients.remove", "clients.reject"} {
		t.Run(path, func(t *testing.T) {
			e := p14New(t)
			src := p14SrcID(e)
			if err := e.report(protocol.ReportStatusError, p14Sp("错误")); err != nil {
				t.Fatal(err)
			}
			it := e.p14Alerts(protocol.AlertSourceError, src)[0]
			n := e.notes.snapshot()[0]
			e.write(func(tx store.WriteTx) error {
				_, err := tx.InsertNotifyIntent(&store.NotifyIntent{ID: "held", Category: n.Category, ItemSeq: n.ItemSeq, CollapseKey: n.CollapseKey, CreatedAt: p14T0, State: store.IntentHeldDigest})
				if err != nil {
					return err
				}
				return tx.AddRoute(protocol.Route{SourceID: src, ClientID: e.ids["alpha"]})
			})
			commit := e.write(func(tx store.WriteTx) error {
				switch path {
				case "sources.remove":
					return e.c.Sources.Remove(e.ctx, tx, e.ui(), &protocol.SourceIDParams{SourceID: src})
				case "clients.remove":
					return e.c.Clients.Remove(e.ctx, tx, e.ui(), e.ids["src"])
				default:
					return e.c.Clients.Reject(e.ctx, tx, e.ui(), e.ids["src"])
				}
			})
			if !commit.Changes.Sources[src] || !commit.Changes.Items[it.Seq] || e.source(src).Status != protocol.SourceRemoved {
				t.Fatal("missing removal changes", commit)
			}
			if tl := e.timeline(it.Seq); len(tl) != 2 || tl[1].Type != protocol.TLAlertResolved {
				t.Fatal(tl)
			}
			e.read(func(tx store.ReadTx) error {
				n, err := tx.NotifyIntent("held")
				if err != nil {
					return err
				}
				if n.State != store.IntentDropped {
					t.Fatal(n.State)
				}
				r, err := tx.Routes()
				if len(r) != 0 {
					t.Fatal(r)
				}
				return err
			})
			p14WantCode(t, e.report(protocol.ReportStatusOK, nil), protocol.CodeUnauthenticated)
			_, err := e.push(&protocol.ItemsPushParams{Ref: "late", Title: "late"})
			p14WantCode(t, err, protocol.CodeUnauthenticated)
		})
	}
}

func TestP14_PausedReportAndBidi(t *testing.T) {
	e := p14New(t)
	res, err := e.push(&protocol.ItemsPushParams{Ref: "r", Title: "a\u202eb", Summary: p14Sp("x\u2066y"), SenderLabel: p14Sp("a\u061cb")})
	if err != nil {
		t.Fatal(err)
	}
	seq, _ := protocol.ParseItemID(res.ItemID)
	it := e.item(seq)
	if it.Title != "ab" || it.Summary != "xy" || *it.Origin.SenderLabel != "ab" {
		t.Fatal(it)
	}
	p14WantField(t, ValidateSourcesPush(&protocol.ItemsPushParams{Ref: "r\u200e", Title: "x"}), "ref")
	p14WantField(t, ValidateSourcesPush(&protocol.ItemsPushParams{Ref: "r", Title: "x", URL: p14Sp("https://example.org/\u202e")}), "url")
	if err := e.pause(p14SrcID(e), true); err != nil {
		t.Fatal(err)
	}
	for _, status := range []protocol.ReportStatus{protocol.ReportStatusOK, protocol.ReportStatusError, protocol.ReportStatusAuthFailed} {
		if err := e.report(status, nil); err != nil {
			t.Fatal(err)
		}
	}
	if e.source(p14SrcID(e)).Status != protocol.SourcePaused || len(e.notes.snapshot()) != 0 {
		t.Fatal("report bypassed pause")
	}
}
