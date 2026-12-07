package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/artifacts"
	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/platform"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// ---- P13 测试环境：真实 store（P01）、真实状态机与视图（P03），同波次的其他包用替身 ----

var p13T0 = time.Date(2026, 11, 2, 2, 0, 0, 0, time.UTC) // 10:00 北京时间

// p13Undo 是 core.Undo 的替身（P08 同波实现）：记录调用，按序号发 token。
type p13Undo struct {
	mu       sync.Mutex
	n        int
	recorded []core.UndoAction
	inverses []protocol.Object
	applied  []string
}

func (u *p13Undo) Snapshot(_ context.Context, _ store.WriteTx, a core.UndoAction, seqs ...int64) (*core.UndoDraft, error) {
	return &core.UndoDraft{Action: a, Seqs: seqs}, nil
}

func (u *p13Undo) Record(_ context.Context, _ store.WriteTx, d *core.UndoDraft) (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.n++
	u.recorded = append(u.recorded, d.Action)
	return fmt.Sprintf("undo-%d", u.n), nil
}

func (u *p13Undo) RecordInverse(_ context.Context, _ store.WriteTx, a core.UndoAction, inv protocol.Object) (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.n++
	u.recorded = append(u.recorded, a)
	u.inverses = append(u.inverses, inv)
	return fmt.Sprintf("inv-%d", u.n), nil
}

func (u *p13Undo) Apply(_ context.Context, _ store.WriteTx, _ core.Principal, token string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if token == "expired" {
		return protocol.NewError(protocol.CodeUndoExpired, "")
	}
	u.applied = append(u.applied, token)
	return nil
}

// p13Arts 是成果服务（P09）的替身：实现 core.ArtifactHooks 与 AM-011 的可选接口 DeletePendingFiles。
type p13Arts struct {
	mu      sync.Mutex
	calls   int
	service *artifacts.Service
}

func (a *p13Arts) Attach(context.Context, store.WriteTx, *store.Item, string, []string) ([]*store.Artifact, error) {
	return nil, nil
}
func (a *p13Arts) DropUnattached(context.Context, store.WriteTx, *store.Item, int64) error {
	return nil
}
func (a *p13Arts) RestoreOrphaned(context.Context, store.WriteTx, *store.Item, int64) error {
	return nil
}
func (a *p13Arts) DeletePendingFiles(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls++
	return a.service.DeletePendingFiles(ctx)
}

// replayMutator 在基本执行器外加一层按 request_id 的结果缓存，模拟 P08 的幂等重放（§5.6）。
type replayMutator struct {
	inner core.Mutator
	cache map[string]json.RawMessage
}

func (m *replayMutator) Mutate(ctx context.Context, p core.Principal, info *protocol.MethodInfo, requestID string, raw json.RawMessage, fn core.MutationFunc) (json.RawMessage, error) {
	if b, ok := m.cache[requestID]; ok && requestID != "" {
		return b, nil
	}
	b, err := m.inner.Mutate(ctx, p, info, requestID, raw, fn)
	if err == nil && requestID != "" {
		m.cache[requestID] = b
	}
	return b, err
}

func p13Snooze(now time.Time, loc *time.Location, opt protocol.SnoozeOption) (*time.Time, string, error) {
	u := now.Add(10 * time.Minute)
	return &u, "10 分钟后提醒 · " + u.In(loc).Format("15:04"), nil
}

type p13Env struct {
	t       *testing.T
	st      store.Store
	c       *core.Core
	clk     *core.FakeClock
	undo    *p13Undo
	cfg     config.Static
	sock    string
	dataDir string
	ids     map[string]string
	srv     Server
	ctx     context.Context
}

func newP13(t *testing.T, mut func(*config.Static)) *p13Env {
	t.Helper()
	base := t.TempDir()
	sockDir := shortSockDir(t)
	dataDir := filepath.Join(base, "data")
	t.Setenv(config.EnvDataDir, dataDir)
	t.Setenv(config.EnvSocket, filepath.Join(sockDir, "run", "s.sock"))
	t.Setenv(config.EnvConfigDir, filepath.Join(base, "config"))
	cfg := config.Defaults()
	cfg.Paths = config.Paths{DataDir: dataDir, Socket: filepath.Join(sockDir, "run", "s.sock"),
		UIToken: filepath.Join(dataDir, config.UITokenFile)}
	cfg.RatePerClientRPS, cfg.RateBurst = 1_000_000, 1_000_000
	if mut != nil {
		mut(&cfg)
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.Paths.UIToken, []byte(uiToken), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, err := store.Open(ctx, store.Options{Path: filepath.Join(dataDir, "loopback.db"), BackupDir: filepath.Join(dataDir, "backups")})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	e := &p13Env{t: t, st: st, clk: core.NewFakeClock(p13T0, nil), undo: &p13Undo{}, cfg: cfg, sock: cfg.Paths.Socket,
		dataDir: dataDir, ids: map[string]string{}, ctx: ctx}
	e.c = core.New(core.Deps{Store: st, Config: cfg, Clock: e.clk, Version: "0.1.0-test", Snooze: p13Snooze})
	e.c.Undo = e.undo
	e.write(func(tx store.WriteTx) error {
		for _, n := range []string{"alpha", "beta"} {
			id := "cli_" + strings.ToUpper(n)
			e.ids[n] = id
			now := p13T0
			if err := tx.InsertClient(&store.Client{ID: id, Kind: protocol.ClientAgent, Name: n,
				DisplayName: strings.ToUpper(n[:1]) + n[1:], Letter: strings.ToUpper(n[:1]), State: protocol.ClientApproved,
				TokenHash: "tokhash-" + n, CredentialGen: 1, CreatedAt: now, ApprovedAt: &now}); err != nil {
				return err
			}
		}
		for _, s := range []*store.Source{
			{ID: protocol.SourceIDFeishu, Type: protocol.SourceTypeFeishu, DisplayName: "飞书", Letter: "飞",
				Status: protocol.SourceUnconfigured, StatusSince: p13T0,
				Config: protocol.Object{"app_id": "cli_a1", "app_secret": "SECRET-VALUE-1", "pairing_code": "PAIR-778899", "bot_name": "回环"}},
			{ID: protocol.SourceIDManual, Type: protocol.SourceTypeManual, DisplayName: "手动记录", Letter: "M", Status: protocol.SourceOK, StatusSince: p13T0},
		} {
			if err := tx.UpsertSource(s); err != nil {
				return err
			}
		}
		return nil
	})

	reg := NewRegistry()
	RegisterCommon(reg)
	RegisterItems(reg)
	RegisterTasks(reg)
	RegisterSubscribe(reg)
	RegisterResearch(reg)
	peers := &fakePeers{uid: platform.SelfUID(), pid: appPID, bundles: map[int32]string{appPID: config.UIBundleIDDefault}}
	opts := Options{Config: cfg, Core: e.c, Registry: reg, Peers: peers,
		ReadUIToken:   func() (string, error) { b, err := os.ReadFile(cfg.Paths.UIToken); return string(b), err },
		ServerVersion: "0.1.0-test", InstanceID: "inst_01TEST", StartedAt: time.Now()}
	srv, err := NewServerWith(opts, ServerExtras{})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := Listen(e.sock, false)
	if err != nil {
		t.Fatal(err)
	}
	e.srv = srv
	done := make(chan error, 1)
	go func() { done <- srv.Serve(context.Background(), ln) }()
	t.Cleanup(func() {
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("serve did not return")
		}
		st.Close()
	})
	return e
}

func (e *p13Env) write(fn func(tx store.WriteTx) error) store.Commit {
	e.t.Helper()
	c, err := e.st.Write(e.ctx, fn)
	if err != nil {
		e.t.Fatalf("write: %v", err)
	}
	return c
}

func (e *p13Env) dial() *client {
	e.t.Helper()
	h := &harness{t: e.t, sock: e.sock}
	return h.dial()
}

// ui 在新连接上以 UI 身份调用一个方法。
func (e *p13Env) ui(m protocol.Method, params any) protocol.Response {
	e.t.Helper()
	conn := e.dial()
	defer conn.c.Close()
	return conn.call(uiToken, m, params)
}

func (e *p13Env) mustOK(m protocol.Method, params any, out any) {
	e.t.Helper()
	r := e.ui(m, params)
	if !r.OK {
		e.t.Fatalf("%s: %+v", m, r.Error)
	}
	if out != nil {
		if err := json.Unmarshal(r.Result, out); err != nil {
			e.t.Fatalf("%s: decode %s: %v", m, r.Result, err)
		}
	}
}

func (e *p13Env) create(title string, to protocol.AssignTo) int64 {
	e.t.Helper()
	var res protocol.ItemsCreateResult
	e.mustOK(protocol.MethodItemsCreate, protocol.ItemsCreateParams{Title: title, AssignTo: to}, &res)
	seq, err := protocol.ParseItemID(res.ItemID)
	if err != nil {
		e.t.Fatal(err)
	}
	return seq
}

func (e *p13Env) item(seq int64) *store.Item {
	e.t.Helper()
	var it *store.Item
	if err := e.st.Read(e.ctx, func(tx store.ReadTx) error { var err error; it, err = tx.Item(seq); return err }); err != nil {
		e.t.Fatal(err)
	}
	return it
}

// sourceItem 直接经状态机生成一条来源事项（T1），summary 可以很长，用于分片测试。
func (e *p13Env) sourceItem(title, summary string) int64 {
	e.t.Helper()
	var seq int64
	src := protocol.SourceIDManual
	e.write(func(tx store.WriteTx) error {
		it, err := e.c.Transitions.CreateFromSource(e.ctx, tx, core.NewSourceItem{Kind: protocol.KindTask, Title: title, Summary: summary,
			Origin: protocol.Origin{SourceID: &src, SourceType: protocol.SourceTypeManual, ChannelLabel: "手动记录",
				Trust: protocol.TrustOwner, ContentTrust: protocol.ContentTrustOwner, ReceivedAt: protocol.NewTime(e.clk.Now())},
			Reason: "test", Actor: core.ActorSystem, CreatedTitle: "测试"})
		if err != nil {
			return err
		}
		seq = it.Seq
		return nil
	})
	return seq
}

func ptr[T any](v T) *T { return &v }

// ---- items.* ----

func TestP13_ItemsGetAndValidation(t *testing.T) {
	e := newP13(t, nil)
	seq := e.create("写周报", protocol.AssignTo{Kind: protocol.AssignToSelf})

	var got protocol.ItemsGetResult
	e.mustOK(protocol.MethodItemsGet, protocol.ItemsGetParams{ItemID: protocol.FormatItemID(seq)}, &got)
	if got.Item.Title != "写周报" || got.Item.State != protocol.StateTodo || got.Item.Timeline == nil || len(*got.Item.Timeline) == 0 {
		t.Fatalf("items.get: %+v", got.Item)
	}
	mustCode(t, e.ui(protocol.MethodItemsGet, protocol.ItemsGetParams{ItemID: "task_999"}), protocol.CodeNotFound)
	r := e.ui(protocol.MethodItemsGet, protocol.ItemsGetParams{ItemID: "nope"})
	mustCode(t, r, protocol.CodeBadRequest)
	if r.Error.Details[protocol.DetailField] != "item_id" {
		t.Fatalf("field: %+v", r.Error)
	}
	// 智能体身份不能调用 UI 方法（§6.3），在 rpc 层就被拦下。
	mustCode(t, e.dial().call("", protocol.MethodItemsGet, protocol.ItemsGetParams{ItemID: "task_1"}), protocol.CodeUnauthenticated)
}

func TestP13_UndoableActionsReturnToken(t *testing.T) {
	e := newP13(t, nil)
	seq := e.create("交给 alpha", protocol.AssignTo{Kind: protocol.AssignToPool})
	it := e.item(seq)

	var res protocol.UndoResult
	e.mustOK(protocol.MethodItemsAssign, map[string]any{"item_id": protocol.FormatItemID(seq), "client_id": e.ids["alpha"],
		"expected_version": it.Version}, &res)
	if res.UndoToken == "" || res.Cursor == 0 {
		t.Fatalf("assign result: %+v", res)
	}
	if a := e.item(seq).AssigneeClientID; a == nil || *a != e.ids["alpha"] {
		t.Fatalf("assignee: %v", a)
	}
	// 版本过期：VERSION_CONFLICT；缺 expected_version：BAD_REQUEST(field=expected_version)，在事务之前拦下。
	mustCode(t, e.ui(protocol.MethodItemsTakeOver, map[string]any{"item_id": protocol.FormatItemID(seq), "expected_version": it.Version}),
		protocol.CodeVersionConflict)
	r := e.ui(protocol.MethodItemsTakeOver, map[string]any{"item_id": protocol.FormatItemID(seq)})
	mustCode(t, r, protocol.CodeBadRequest)
	if r.Error.Details[protocol.DetailField] != "expected_version" {
		t.Fatalf("field: %+v", r.Error)
	}
	e.mustOK(protocol.MethodItemsTakeOver, map[string]any{"item_id": protocol.FormatItemID(seq), "expected_version": e.item(seq).Version}, &res)
	if st := e.item(seq).State; st != protocol.StateTodo {
		t.Fatalf("take_over: %s", st)
	}
	e.mustOK(protocol.MethodItemsSnooze, map[string]any{"item_id": protocol.FormatItemID(seq), "option": "10m",
		"expected_version": e.item(seq).Version}, &res)
	e.mustOK(protocol.MethodItemsWake, map[string]any{"item_id": protocol.FormatItemID(seq), "expected_version": e.item(seq).Version}, &res)
	e.mustOK(protocol.MethodItemsAccept, map[string]any{"item_id": protocol.FormatItemID(seq), "expected_version": e.item(seq).Version}, &res)
	if st := e.item(seq).State; st != protocol.StateDone {
		t.Fatalf("accept: %s", st)
	}
	var mr protocol.MutationResult
	r = e.ui(protocol.MethodItemsReopen, map[string]any{"item_id": protocol.FormatItemID(seq), "expected_version": e.item(seq).Version})
	if !r.OK || strings.Contains(string(r.Result), "undo_token") {
		t.Fatalf("reopen: %+v %s", r.Error, r.Result)
	}
	_ = json.Unmarshal(r.Result, &mr)
	if mr.Cursor == 0 {
		t.Fatalf("reopen cursor: %s", r.Result)
	}
	// todo 不能标为不需要处理（T24 只接受 pending、in_progress、waiting_input）。
	mustCode(t, e.ui(protocol.MethodItemsDismiss, map[string]any{"item_id": protocol.FormatItemID(seq), "expected_version": e.item(seq).Version}),
		protocol.CodeInvalidState)
	pool := e.create("不需要", protocol.AssignTo{Kind: protocol.AssignToPool})
	e.mustOK(protocol.MethodItemsDismiss, map[string]any{"item_id": protocol.FormatItemID(pool), "expected_version": e.item(pool).Version}, nil)
	want := []core.UndoAction{core.UndoAssign, core.UndoTakeOver, core.UndoSnooze, core.UndoWake, core.UndoAccept, core.UndoDismiss}
	if fmt.Sprint(e.undo.recorded) != fmt.Sprint(want) {
		t.Fatalf("recorded %v, want %v", e.undo.recorded, want)
	}
	// 不存在的事项：NOT_FOUND，不登记撤销。
	mustCode(t, e.ui(protocol.MethodItemsAccept, map[string]any{"item_id": "task_777", "expected_version": 1}), protocol.CodeNotFound)
	if len(e.undo.recorded) != len(want) {
		t.Fatalf("undo recorded for a failed action: %v", e.undo.recorded)
	}

	// items.undo 交给 core.Undo.Apply，返回 {cursor}。
	r = e.ui(protocol.MethodItemsUndo, map[string]any{"undo_token": "undo-1"})
	if !r.OK || !strings.Contains(string(r.Result), `"cursor"`) || len(e.undo.applied) != 1 {
		t.Fatalf("undo: %+v %s %v", r.Error, r.Result, e.undo.applied)
	}
	mustCode(t, e.ui(protocol.MethodItemsUndo, map[string]any{"undo_token": "expired"}), protocol.CodeUndoExpired)
	mustCode(t, e.ui(protocol.MethodItemsUndo, map[string]any{"undo_token": ""}), protocol.CodeBadRequest)
}

func TestP13_AnswerRejectAndCreateValidation(t *testing.T) {
	e := newP13(t, nil)
	r := e.ui(protocol.MethodItemsCreate, protocol.ItemsCreateParams{Title: "", AssignTo: protocol.AssignTo{Kind: protocol.AssignToSelf}})
	mustCode(t, r, protocol.CodeBadRequest)
	if r.Error.Details[protocol.DetailField] != "title" {
		t.Fatalf("field: %+v", r.Error)
	}
	seq := e.create("问答", protocol.AssignTo{Kind: protocol.AssignToSelf})
	r = e.ui(protocol.MethodItemsAnswer, map[string]any{"item_id": protocol.FormatItemID(seq), "text": "好", "expected_version": e.item(seq).Version})
	mustCode(t, r, protocol.CodeInvalidState)
	r = e.ui(protocol.MethodItemsReject, map[string]any{"item_id": protocol.FormatItemID(seq), "feedback": "", "expected_version": 1})
	mustCode(t, r, protocol.CodeBadRequest)
	if r.Error.Details[protocol.DetailField] != "feedback" {
		t.Fatalf("field: %+v", r.Error)
	}
}

func TestP13_ArchivePagination(t *testing.T) {
	e := newP13(t, nil)
	var seqs []int64
	for i := range 5 {
		seq := e.create(fmt.Sprintf("归档 %d", i), protocol.AssignTo{Kind: protocol.AssignToSelf})
		e.clk.Advance(time.Second)
		e.mustOK(protocol.MethodItemsAccept, map[string]any{"item_id": protocol.FormatItemID(seq), "expected_version": e.item(seq).Version}, nil)
		seqs = append(seqs, seq)
	}
	e.create("未闭环", protocol.AssignTo{Kind: protocol.AssignToSelf})
	var page protocol.ItemsArchiveResult
	e.mustOK(protocol.MethodItemsArchive, map[string]any{"limit": 2}, &page)
	if len(page.Items) != 2 || page.Next == nil || page.Items[0].ID != protocol.FormatItemID(seqs[4]) {
		t.Fatalf("page 1: %+v", page)
	}
	var all []string
	for _, it := range page.Items {
		all = append(all, it.ID)
	}
	for page.Next != nil {
		next := page.Next
		page = protocol.ItemsArchiveResult{}
		e.mustOK(protocol.MethodItemsArchive, map[string]any{"limit": 2, "before": next}, &page)
		for _, it := range page.Items {
			all = append(all, it.ID)
		}
	}
	if len(all) != 5 || all[4] != protocol.FormatItemID(seqs[0]) {
		t.Fatalf("archive order: %v", all)
	}
	r := e.ui(protocol.MethodItemsArchive, map[string]any{"limit": 201})
	mustCode(t, r, protocol.CodeBadRequest)
}

// ---- routes、service、settings、log ----

func TestP13_RoutesServiceSettings(t *testing.T) {
	e := newP13(t, nil)
	var res protocol.UndoResult
	e.mustOK(protocol.MethodRoutesAdd, protocol.RouteParams{SourceID: protocol.SourceIDManual, ClientID: e.ids["alpha"]}, &res)
	if res.UndoToken == "" {
		t.Fatalf("routes.add: %+v", res)
	}
	// 再加一次：不重复，仍返回撤销 token。
	e.mustOK(protocol.MethodRoutesAdd, protocol.RouteParams{SourceID: protocol.SourceIDManual, ClientID: e.ids["alpha"]}, &res)
	var routes []protocol.Route
	_ = e.st.Read(e.ctx, func(tx store.ReadTx) error { var err error; routes, err = tx.Routes(); return err })
	if len(routes) != 1 {
		t.Fatalf("routes: %v", routes)
	}
	mustCode(t, e.ui(protocol.MethodRoutesAdd, protocol.RouteParams{SourceID: "src_nope", ClientID: e.ids["alpha"]}), protocol.CodeNotFound)
	mustCode(t, e.ui(protocol.MethodRoutesAdd, protocol.RouteParams{SourceID: protocol.SourceIDManual, ClientID: "cli_nope"}), protocol.CodeNotFound)
	mustCode(t, e.ui(protocol.MethodRoutesAdd, protocol.RouteParams{SourceID: protocol.SourceIDManual}), protocol.CodeBadRequest)
	e.mustOK(protocol.MethodRoutesRemove, protocol.RouteParams{SourceID: protocol.SourceIDManual, ClientID: e.ids["alpha"]}, &res)
	_ = e.st.Read(e.ctx, func(tx store.ReadTx) error { var err error; routes, err = tx.Routes(); return err })
	if len(routes) != 0 {
		t.Fatalf("routes after remove: %v", routes)
	}
	inv := e.undo.inverses[len(e.undo.inverses)-1]
	if inv["source_id"] != protocol.SourceIDManual || inv["client_id"] != e.ids["alpha"] {
		t.Fatalf("inverse: %v", inv)
	}

	// service.set_accepting：写入设置，撤销描述带原值。
	e.mustOK(protocol.MethodServiceSetAccepting, map[string]any{"accepting": false}, &res)
	if res.UndoToken == "" || !reflect.DeepEqual(e.undo.inverses[len(e.undo.inverses)-1], protocol.Object{"accepting": true, "applied": false}) {
		t.Fatalf("set_accepting: %+v %v", res, e.undo.inverses)
	}
	e.mustOK(protocol.MethodServiceSetAccepting, map[string]any{"accepting": false}, &res)
	if got := e.undo.inverses[len(e.undo.inverses)-1]; !reflect.DeepEqual(got, protocol.Object{"accepting": false, "applied": false, "noop": true}) {
		t.Fatalf("noop inverse %v", got)
	}
	mustCode(t, e.ui(protocol.MethodServiceSetAccepting, map[string]any{}), protocol.CodeBadRequest)

	var sg protocol.SettingsResult
	e.mustOK(protocol.MethodSettingsGet, map[string]any{}, &sg)
	if sg.Settings[protocol.SettingServiceAccepting] != false || sg.Settings[protocol.SettingPrivacyRetention] != "30d" {
		t.Fatalf("settings.get: %v", sg.Settings)
	}
	var sp protocol.SettingsPatchResult
	e.mustOK(protocol.MethodSettingsPatch, map[string]any{"changes": map[string]any{"privacy.retention": "7d", "notify.offline_alert_minutes": 45}}, &sp)
	if sp.Settings[protocol.SettingPrivacyRetention] != "7d" || sp.Cursor == 0 {
		t.Fatalf("settings.patch: %+v", sp)
	}
	r := e.ui(protocol.MethodSettingsPatch, map[string]any{"changes": map[string]any{"privacy.retention": "1y", "rules.mention": false}})
	mustCode(t, r, protocol.CodeBadRequest)
	if r.Error.Details[protocol.DetailField] != "privacy.retention" {
		t.Fatalf("field: %+v", r.Error)
	}
	r = e.ui(protocol.MethodSettingsPatch, map[string]any{"changes": map[string]any{"rules.require_review": false}})
	mustCode(t, r, protocol.CodeBadRequest)
	e.mustOK(protocol.MethodSettingsGet, map[string]any{}, &sg)
	if sg.Settings[protocol.SettingRulesMention] != true {
		t.Fatalf("rejected patch was partially applied: %v", sg.Settings)
	}

	var lt protocol.LogTailResult
	e.mustOK(protocol.MethodLogTail, map[string]any{"limit": 2}, &lt)
	if len(lt.Lines) != 2 || lt.Lines[1].Text != "本地任务服务已暂停领取" {
		t.Fatalf("log.tail: %+v", lt.Lines)
	}
	mustCode(t, e.ui(protocol.MethodLogTail, map[string]any{"limit": 0}), protocol.CodeBadRequest)
	mustCode(t, e.ui(protocol.MethodDebugTestItem, map[string]any{"source_id": "src_nope"}), protocol.CodeNotFound)
}

// ---- D-04 导出 ----

func exportAll(t *testing.T, e *p13Env) (string, []int) {
	t.Helper()
	var buf strings.Builder
	var lines []int
	c := e.dial()
	var cursor *string
	for i := 0; ; i++ {
		if i > 10000 {
			t.Fatal("export did not finish")
		}
		params := map[string]any{}
		if cursor != nil {
			params["cursor"] = *cursor
		}
		c.seq++
		id := fmt.Sprintf("c-%d", c.seq)
		b, _ := json.Marshal(map[string]any{"v": 1, "id": id, "method": "data.export", "token": uiToken, "params": params})
		c.send(string(b))
		line := c.readLine()
		lines = append(lines, len(line)-1)
		var resp protocol.Response
		if err := protocol.DecodeWire(line, &resp); err != nil || !resp.OK {
			t.Fatalf("export: %v %s", err, line)
		}
		var res protocol.DataExportResult
		if err := json.Unmarshal(resp.Result, &res); err != nil {
			t.Fatal(err)
		}
		buf.WriteString(res.Chunk)
		if res.Next == nil {
			return buf.String(), lines
		}
		cursor = res.Next
	}
}

func dirListing(t *testing.T, root string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.HasPrefix(filepath.Base(p), "loopback.db") {
			out[p] = true
		}
		return nil
	})
	return out
}

func TestD04_ExportChunksReassemble(t *testing.T) {
	e := newP13(t, func(c *config.Static) { c.RPCMaxLineBytes = 65536 })
	long := strings.Repeat("长摘要<&>\"\\\n", 40)
	for i := range 60 {
		e.sourceItem(fmt.Sprintf("导出事项 %d", i), long)
	}
	seq := e.create("已完成", protocol.AssignTo{Kind: protocol.AssignToSelf})
	e.mustOK(protocol.MethodItemsAccept, map[string]any{"item_id": protocol.FormatItemID(seq), "expected_version": e.item(seq).Version}, nil)
	e.mustOK(protocol.MethodRoutesAdd, protocol.RouteParams{SourceID: protocol.SourceIDManual, ClientID: e.ids["beta"]}, nil)
	before := dirListing(t, e.dataDir)

	text, lines := exportAll(t, e)
	if len(lines) < 3 {
		t.Fatalf("expected several chunks under a 64 KiB line limit, got %d", len(lines))
	}
	for i, n := range lines {
		if n > 65536 {
			t.Fatalf("chunk %d line is %d bytes", i, n)
		}
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatalf("reassembled export is not JSON: %v", err)
	}
	if doc["format"] != "loopback-export" || doc["version"] != float64(3) {
		t.Fatalf("format: %v %v", doc["format"], doc["version"])
	}
	for _, k := range []string{"exported_at", "items", "clients", "sources", "routes", "settings"} {
		if _, ok := doc[k]; !ok {
			t.Fatalf("missing %q", k)
		}
	}
	items := doc["items"].([]any)
	if len(items) != 61 {
		t.Fatalf("items: %d", len(items))
	}
	first := items[0].(map[string]any)
	for _, k := range []string{"timeline", "exchanges", "submissions"} {
		if _, ok := first[k]; !ok {
			t.Fatalf("item missing %q: %v", k, first)
		}
	}
	if first["summary"] != core.NormalizeTruncate(long, core.MaxSummary, false) {
		t.Fatalf("summary not preserved: %q", first["summary"])
	}
	clients := doc["clients"].([]any)
	if len(clients) != 2 {
		t.Fatalf("clients: %v", clients)
	}
	for _, c := range clients {
		m := c.(map[string]any)
		if len(m) != 4 || m["name"] == nil || m["kind"] == nil || m["state"] == nil || m["display_name"] == nil {
			t.Fatalf("client entry: %v", m)
		}
	}
	for _, secret := range []string{"SECRET-VALUE-1", "PAIR-778899", "tokhash-alpha", "app_secret", "pairing_code", uiToken} {
		if strings.Contains(text, secret) {
			t.Fatalf("export leaks %q", secret)
		}
	}
	if !strings.Contains(text, `"bot_name":"回环"`) {
		t.Fatalf("non-secret source config should be exported")
	}
	// 服务不写用户选择的路径：导出前后数据目录里没有新文件（数据库文件除外）。
	after := dirListing(t, e.dataDir)
	for p := range after {
		if !before[p] {
			t.Fatalf("export wrote a file: %s", p)
		}
	}
	// 游标失效、格式不对：BAD_REQUEST(field=cursor)。
	r := e.ui(protocol.MethodDataExport, map[string]any{"cursor": "bogus:12"})
	mustCode(t, r, protocol.CodeBadRequest)
	if r.Error.Details[protocol.DetailField] != "cursor" {
		t.Fatalf("field: %+v", r.Error)
	}
}

// ---- D-05 清除全部数据 ----

func TestD05_ClearAllData(t *testing.T) {
	e := newP13(t, nil)
	const secretTitle = "绝密标题QZX9"
	var lastSeq int64
	for i := range 3 {
		lastSeq = e.create(fmt.Sprintf("%s-%d", secretTitle, i), protocol.AssignTo{Kind: protocol.AssignToSelf})
	}
	e.write(func(tx store.WriteTx) error {
		return tx.InsertClient(&store.Client{ID: "cli_PEND", Kind: protocol.ClientAgent, Name: "newbie", DisplayName: "Newbie",
			Letter: "N", State: protocol.ClientPending, TokenHash: "tokhash-pend", CreatedAt: p13T0})
	})
	e.mustOK(protocol.MethodRoutesAdd, protocol.RouteParams{SourceID: protocol.SourceIDManual, ClientID: e.ids["alpha"]}, nil)
	e.mustOK(protocol.MethodSettingsPatch, map[string]any{"changes": map[string]any{"privacy.retention": "90d"}}, nil)
	backups := filepath.Join(e.dataDir, "backups")
	if err := os.MkdirAll(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backups, "loopback-v2-20261101T000000.000Z.db"), []byte(secretTitle), 0o600); err != nil {
		t.Fatal(err)
	}
	logDir := platform.LogDir(e.dataDir)
	_ = os.MkdirAll(logDir, 0o700)
	logPath := filepath.Join(logDir, platform.LogFileName)
	_ = os.WriteFile(logPath, []byte(`{"msg":"`+secretTitle+`"}`+"\n"), 0o600)
	_ = os.WriteFile(logPath+".1", []byte(secretTitle), 0o600)
	art := filepath.Join(e.dataDir, "artifacts", "task_001", "r1")
	_ = os.MkdirAll(art, 0o700)
	_ = os.WriteFile(filepath.Join(art, "art_1-x.txt"), []byte(secretTitle), 0o400)
	hourAgo := time.Now().Add(-time.Hour)
	for _, p := range []string{filepath.Join(art, "art_1-x.txt"), art, filepath.Dir(art)} {
		_ = os.Chtimes(p, hourAgo, hourAgo)
	}

	arts := &p13Arts{service: artifacts.New(e.c, e.dataDir)}
	e.c.Artifacts = arts
	// confirm 不对：BAD_REQUEST(field=confirm)，什么都不删，也不调用成果服务的提交后删除（AM-011）。
	r := e.ui(protocol.MethodDataClear, map[string]any{"confirm": "clear"})
	mustCode(t, r, protocol.CodeBadRequest)
	if r.Error.Details[protocol.DetailField] != "confirm" {
		t.Fatalf("field: %+v", r.Error)
	}
	if arts.calls != 0 {
		t.Fatalf("DeletePendingFiles called for a rejected clear")
	}

	e.c.Mutator = &replayMutator{inner: e.c.Mutator, cache: map[string]json.RawMessage{}}
	var res protocol.MutationResult
	e.mustOK(protocol.MethodDataClear, map[string]any{"confirm": "CLEAR", "request_id": "clear-1"}, &res)
	if res.Cursor == 0 {
		t.Fatalf("data.clear cursor: %+v", res)
	}
	if arts.calls != 1 {
		t.Fatalf("DeletePendingFiles calls = %d, want 1 after the commit", arts.calls)
	}
	// 清除之后、同一 request_id 重放之前写入的新文件，不会被重放删掉（§5.6）。
	newFile := filepath.Join(e.dataDir, "artifacts", "task_900", "r1", "art_9-new.txt")
	_ = os.MkdirAll(filepath.Dir(newFile), 0o700)
	_ = os.WriteFile(newFile, []byte("new"), 0o400)
	var replay protocol.MutationResult
	e.mustOK(protocol.MethodDataClear, map[string]any{"confirm": "CLEAR", "request_id": "clear-1"}, &replay)
	if replay.Cursor != res.Cursor || arts.calls != 1 {
		t.Fatalf("replayed clear re-ran the post-commit cleanup: %+v calls=%d", replay, arts.calls)
	}
	err := e.st.Read(e.ctx, func(tx store.ReadTx) error {
		items, err := tx.ListItems(store.ItemQuery{})
		if err != nil {
			return err
		}
		// 只剩为 pending 客户端重新产生的接入提醒。
		if len(items) != 1 || items[0].Kind != protocol.KindAlert || items[0].Alert == nil ||
			items[0].Alert.Code != protocol.AlertClientApproval || items[0].Alert.SubjectID != "cli_PEND" {
			return fmt.Errorf("items after clear: %+v", items)
		}
		if items[0].Seq <= lastSeq {
			return fmt.Errorf("item seq reset: %d <= %d", items[0].Seq, lastSeq)
		}
		clients, err := tx.ListClients(store.ClientQuery{})
		if err != nil || len(clients) != 3 {
			return fmt.Errorf("clients: %v %v", clients, err)
		}
		sources, err := tx.ListSources()
		if err != nil || len(sources) != 2 {
			return fmt.Errorf("sources: %v %v", sources, err)
		}
		routes, err := tx.Routes()
		if err != nil || len(routes) != 1 {
			return fmt.Errorf("routes: %v %v", routes, err)
		}
		s, err := core.EffectiveSettings(tx)
		if err != nil || s[protocol.SettingPrivacyRetention] != "90d" {
			return fmt.Errorf("settings: %v %v", s, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// 序号继续递增。
	if seq := e.create("清除之后", protocol.AssignTo{Kind: protocol.AssignToSelf}); seq <= lastSeq+1 {
		t.Fatalf("new seq %d should continue after %d", seq, lastSeq+1)
	}
	// 备份、日志、成果文件被清空。
	if ents, _ := os.ReadDir(backups); len(ents) != 0 {
		t.Fatalf("backups not removed: %v", ents)
	}
	if b, _ := os.ReadFile(logPath); len(b) != 0 {
		t.Fatalf("log not truncated: %q", b)
	}
	if _, err := os.Stat(logPath + ".1"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rotated log not removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.dataDir, "artifacts", "task_001")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old artifacts not removed: %v", err)
	}
	if _, err := os.Stat(newFile); err != nil {
		t.Fatalf("file written after the clear was removed: %v", err)
	}
	// 数据目录里全文检索不到旧标题（含数据库、WAL）。
	_ = filepath.WalkDir(e.dataDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, rerr := os.ReadFile(p)
		if rerr == nil && bytes.Contains(b, []byte(secretTitle)) {
			t.Errorf("old title still present in %s", p)
		}
		return nil
	})
}

func TestP13ClearLogBoundaries(t *testing.T) {
	dir := t.TempDir()
	logs := platform.LogDir(dir)
	if err := os.MkdirAll(logs, 0700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "keep")
	for _, p := range []string{other, filepath.Join(logs, platform.LogFileName+".notes")} {
		if err := os.WriteFile(p, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(other, filepath.Join(logs, platform.LogFileName)); err != nil {
		t.Fatal(err)
	}
	if err := truncateLogs(dir); err == nil {
		t.Fatal("expected a symlink error")
	}
	for _, p := range []string{other, filepath.Join(logs, platform.LogFileName+".notes")} {
		if b, err := os.ReadFile(p); err != nil || string(b) != "keep" {
			t.Fatalf("modified %s: %q, %v", p, b, err)
		}
	}
}
