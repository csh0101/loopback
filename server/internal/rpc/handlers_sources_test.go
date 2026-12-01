package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// ---- P14 处理器测试：真实 store（临时目录）+ 真实 core（Sources 由本包实现） ----

func TestP14_RegisterSourcesCoversOwners(t *testing.T) {
	reg := NewRegistry()
	RegisterSources(reg)
	for _, m := range []protocol.Method{protocol.MethodItemsPush, protocol.MethodSourcesReport,
		protocol.MethodSourcesPause, protocol.MethodSourcesRemove} {
		h, ok := reg.Lookup(m)
		if !ok || h.Tx == nil || h.Validate == nil {
			t.Fatalf("%s: handler = %+v ok=%v", m, h, ok)
		}
		owner, ok := Owners[m]
		if !ok || !strings.Contains(owner, "handlers_sources.go") || !strings.Contains(owner, "P14") {
			t.Fatalf("%s owner = %q", m, owner)
		}
	}
	if missing, extra := OwnersMissing(); len(missing) != 0 || len(extra) != 0 {
		t.Fatalf("owners missing=%v extra=%v", missing, extra)
	}
}

// TestP14_ValidateFields 覆盖 SPEC §6.5.3、§6.5.4、§5.10 第 5 级：字段校验先于业务，BAD_REQUEST 指明字段。
func TestP14_ValidateFields(t *testing.T) {
	push := func(p *protocol.ItemsPushParams) error { return validateSourcesPush(nil, p) }
	report := func(p *protocol.SourcesReportParams) error { return validateSourcesReport(nil, p) }
	pause := func(p *protocol.SourcesPauseParams) error { return validateSourcesPause(nil, p) }
	remove := func(p *protocol.SourceIDParams) error { return validateSourcesRemove(nil, p) }
	sp := func(s string) *string { return &s }
	yes := true

	cases := []struct {
		name  string
		err   error
		field string
	}{
		{"push 空 ref", push(&protocol.ItemsPushParams{Title: "x"}), "ref"},
		{"push ref 超长", push(&protocol.ItemsPushParams{Ref: strings.Repeat("r", 129), Title: "x"}), "ref"},
		{"push 空标题", push(&protocol.ItemsPushParams{Ref: "r", Title: " "}), "title"},
		{"push kind", push(&protocol.ItemsPushParams{Ref: "r", Title: "x", Kind: "alert"}), "kind"},
		{"push wait", push(&protocol.ItemsPushParams{Ref: "r", Title: "x", Kind: protocol.PushKindWait}), "wait_on_label"},
		{"push url", push(&protocol.ItemsPushParams{Ref: "r", Title: "x", URL: sp("file:///etc/passwd")}), "url"},
		{"report status", report(&protocol.SourcesReportParams{Status: "bad"}), "status"},
		{"report message", report(&protocol.SourcesReportParams{Status: protocol.ReportStatusOK, Message: sp(strings.Repeat("m", 201))}), "message"},
		{"pause source", pause(&protocol.SourcesPauseParams{Paused: &yes}), "source_id"},
		{"pause paused", pause(&protocol.SourcesPauseParams{SourceID: "src_cli_x"}), "paused"},
		{"remove source", remove(&protocol.SourceIDParams{}), "source_id"},
	}
	for _, c := range cases {
		var pe *protocol.Error
		if !errors.As(c.err, &pe) || pe.Code != protocol.CodeBadRequest || pe.Details[protocol.DetailField] != c.field {
			t.Fatalf("%s: err = %v", c.name, c.err)
		}
	}
	// 合法参数不报错。
	if err := push(&protocol.ItemsPushParams{Ref: "r", Title: "标题", Kind: protocol.PushKindWait,
		WaitOnLabel: sp("老王"), URL: sp("https://example.com/x")}); err != nil {
		t.Fatalf("valid push: %v", err)
	}
	if err := report(&protocol.SourcesReportParams{Status: protocol.ReportStatusAuthFailed, Message: sp("过期")}); err != nil {
		t.Fatalf("valid report: %v", err)
	}
}

// p14Server 搭一个带真实 store 与 core 的 rpc 环境，用于走 Handler.Dispatch。
type p14Server struct {
	t       *testing.T
	ctx     context.Context
	store   store.Store
	core    *core.Core
	reg     *Registry
	src     core.Principal
	ui      core.Principal
	clients *p14RPCClients
}

func p14NewServer(t *testing.T) *p14Server {
	t.Helper()
	dir := t.TempDir()
	ctx := context.Background()
	st, err := store.Open(ctx, store.Options{Path: filepath.Join(dir, "loopback.db"), BackupDir: filepath.Join(dir, "backups")})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	c := core.New(core.Deps{Store: st, Config: config.Defaults(), Version: "test"})
	if _, err := st.Write(ctx, func(tx store.WriteTx) error {
		return tx.InsertClient(&store.Client{ID: "cli_CI", Kind: protocol.ClientSource, Name: "ci", DisplayName: "CI",
			Letter: "C", State: protocol.ClientApproved, TokenHash: "h-ci", CredentialGen: 1})
	}); err != nil {
		t.Fatal(err)
	}
	var cl *store.Client
	if err := st.Read(ctx, func(tx store.ReadTx) error { var err error; cl, err = tx.Client("cli_CI"); return err }); err != nil {
		t.Fatal(err)
	}
	clients := &p14RPCClients{}
	c.Clients = clients
	reg := NewRegistry()
	RegisterSources(reg)
	return &p14Server{t: t, ctx: ctx, store: st, core: c, reg: reg,
		src: core.Principal{Role: protocol.RoleSource, Client: cl}, ui: core.Principal{Role: protocol.RoleUI}, clients: clients}
}

func (s *p14Server) dispatch(m protocol.Method, p core.Principal, params any) (json.RawMessage, error) {
	s.t.Helper()
	info := protocol.LookupMethod(m)
	if info == nil {
		s.t.Fatalf("unknown method %s", m)
	}
	raw, err := json.Marshal(params)
	if err != nil {
		s.t.Fatal(err)
	}
	env := &Env{Core: s.core, Principal: p, Method: info, RawParams: raw}
	return s.reg.Dispatch(s.ctx, env, params, raw)
}

// TestP14_DispatchPushAndReport 覆盖 SPEC §6.5.3、§6.5.4、§5.10：按登记表走完整分发（校验 → 业务）。
func TestP14_DispatchPushAndReport(t *testing.T) {
	s := p14NewServer(t)

	out, err := s.dispatch(protocol.MethodItemsPush, s.src, &protocol.ItemsPushParams{Ref: "r1", Title: "部署失败", Summary: p14S("详情")})
	if err != nil {
		t.Fatal(err)
	}
	var res protocol.ItemsPushResult
	if err := protocol.DecodeWire(out, &res); err != nil {
		t.Fatal(err)
	}
	if res.ItemID != "task_001" || res.Deduplicated {
		t.Fatalf("result = %s", out)
	}
	var it *store.Item
	if err := s.store.Read(s.ctx, func(tx store.ReadTx) error { var err error; it, err = tx.Item(1); return err }); err != nil {
		t.Fatal(err)
	}
	if it.Origin.SourceID == nil || *it.Origin.SourceID != "src_cli_cli_CI" || it.Origin.Trust != protocol.TrustThirdParty {
		t.Fatalf("item = %+v", it)
	}

	// 同一 ref 重放：Deduplicated=true。
	out, err = s.dispatch(protocol.MethodItemsPush, s.src, &protocol.ItemsPushParams{Ref: "r1", Title: "部署失败"})
	if err != nil {
		t.Fatal(err)
	}
	if err := protocol.DecodeWire(out, &res); err != nil || !res.Deduplicated || res.ItemID != "task_001" {
		t.Fatalf("dedupe = %s %v", out, err)
	}

	// 校验先于业务：字段错误的请求不产生新事项。
	if _, err := s.dispatch(protocol.MethodItemsPush, s.src, &protocol.ItemsPushParams{Ref: "", Title: "x"}); err == nil {
		t.Fatal("empty ref accepted")
	}

	// sources.report 产生提醒。
	if _, err := s.dispatch(protocol.MethodSourcesReport, s.src, &protocol.SourcesReportParams{Status: protocol.ReportStatusAuthFailed,
		Message: p14S("token 过期")}); err != nil {
		t.Fatal(err)
	}
	var alerts []*store.Item
	if err := s.store.Read(s.ctx, func(tx store.ReadTx) error {
		var err error
		alerts, err = tx.ListItems(store.ItemQuery{Kinds: []protocol.Kind{protocol.KindAlert}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 1 || alerts[0].Alert == nil || alerts[0].Alert.Code != protocol.AlertSourceAuth {
		t.Fatalf("alerts = %+v", alerts)
	}
	// ok 解决提醒。
	if _, err := s.dispatch(protocol.MethodSourcesReport, s.src, &protocol.SourcesReportParams{Status: protocol.ReportStatusOK}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.Read(s.ctx, func(tx store.ReadTx) error {
		var err error
		alerts, err = tx.ListItems(store.ItemQuery{Kinds: []protocol.Kind{protocol.KindAlert}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 1 || alerts[0].State != protocol.StateResolved {
		t.Fatalf("alerts = %+v", alerts)
	}

	// 字段校验失败不进业务：未知状态。
	if _, err := s.dispatch(protocol.MethodSourcesReport, s.src, &protocol.SourcesReportParams{Status: "nope"}); err == nil {
		t.Fatal("bad status accepted")
	}
}

// TestP14_DispatchPauseRemove 覆盖 SPEC §6.5.4：暂停、恢复、移除来源（移除客户端）。
func TestP14_DispatchPauseRemove(t *testing.T) {
	s := p14NewServer(t)
	if _, err := s.dispatch(protocol.MethodItemsPush, s.src, &protocol.ItemsPushParams{Ref: "r1", Title: "x"}); err != nil {
		t.Fatal(err)
	}
	srcID := "src_cli_cli_CI"
	yes, no := true, false
	if _, err := s.dispatch(protocol.MethodSourcesPause, s.ui, &protocol.SourcesPauseParams{SourceID: srcID, Paused: &yes}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.dispatch(protocol.MethodItemsPush, s.src, &protocol.ItemsPushParams{Ref: "r2", Title: "x"}); err == nil {
		t.Fatal("push during pause accepted")
	} else if pe := ToProtocolError(err); pe == nil || pe.Code != protocol.CodeSourcePaused {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.dispatch(protocol.MethodSourcesPause, s.ui, &protocol.SourcesPauseParams{SourceID: srcID, Paused: &no}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.dispatch(protocol.MethodItemsPush, s.src, &protocol.ItemsPushParams{Ref: "r2", Title: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.dispatch(protocol.MethodSourcesRemove, s.ui, &protocol.SourceIDParams{SourceID: srcID}); err != nil {
		t.Fatal(err)
	}
	// 来源已是 removed，对应的客户端也被移除（P12 的 Remove；本仓库尚未合并时由 core.Sources.Remove 调用它）。
	if err := s.store.Read(s.ctx, func(tx store.ReadTx) error {
		src, err := tx.Source(srcID)
		if err != nil {
			return err
		}
		if src.Status != protocol.SourceRemoved {
			t.Errorf("status = %s", src.Status)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// 已有事项保留。
	var items []*store.Item
	if err := s.store.Read(s.ctx, func(tx store.ReadTx) error {
		var err error
		items, err = tx.ListItems(store.ItemQuery{Kinds: []protocol.Kind{protocol.KindTask}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("items = %d", len(items))
	}
}

// TestP14_DispatchForbiddenRoles 覆盖 SPEC §6.3：ui 不能投递；来源不能暂停或移除。
func TestP14_DispatchForbiddenRoles(t *testing.T) {
	s := p14NewServer(t)
	if _, err := s.dispatch(protocol.MethodItemsPush, s.ui, &protocol.ItemsPushParams{Ref: "r", Title: "x"}); err == nil {
		t.Fatal("ui push accepted")
	} else if pe := ToProtocolError(err); pe == nil || pe.Code != protocol.CodeForbidden {
		t.Fatalf("err = %v", err)
	}
	yes := true
	if _, err := s.dispatch(protocol.MethodSourcesPause, s.src, &protocol.SourcesPauseParams{SourceID: "src_cli_cli_CI", Paused: &yes}); err == nil {
		t.Fatal("source pause accepted")
	} else if pe := ToProtocolError(err); pe == nil || pe.Code != protocol.CodeForbidden {
		t.Fatalf("err = %v", err)
	}
}

// p14S 是字符串指针的简写。
func p14S(s string) *string { return &s }

// p14RPCClients 是 P12 的替身（本波尚未合并）：Remove 把客户端标为 removed，其余方法不实现。
type p14RPCClients struct{ removed []string }

func (c *p14RPCClients) Register(context.Context, store.WriteTx, string, *protocol.ClientsRegisterParams) (*protocol.ClientsRegisterResult, error) {
	return nil, protocol.ErrNotImplemented("clients.register")
}

func (c *p14RPCClients) WaitApproval(context.Context, core.Principal, *protocol.ClientsWaitApprovalParams) (*protocol.ClientsWaitApprovalResult, error) {
	return nil, protocol.ErrNotImplemented("clients.wait_approval")
}

func (c *p14RPCClients) Approve(context.Context, store.WriteTx, core.Principal, string) error {
	return protocol.ErrNotImplemented("clients.approve")
}

func (c *p14RPCClients) Reject(context.Context, store.WriteTx, core.Principal, string) error {
	return protocol.ErrNotImplemented("clients.reject")
}

func (c *p14RPCClients) Remove(_ context.Context, tx store.WriteTx, _ core.Principal, clientID string) error {
	cl, err := tx.Client(clientID)
	if err != nil {
		return err
	}
	cl.State = protocol.ClientRemoved
	if err := tx.UpdateClient(cl); err != nil {
		return err
	}
	c.removed = append(c.removed, clientID)
	return tx.RemoveRoutesOf("", clientID)
}

func (c *p14RPCClients) Reissue(context.Context, store.WriteTx, core.Principal, string) (*protocol.CodeResult, error) {
	return nil, protocol.ErrNotImplemented("clients.reissue")
}

func (c *p14RPCClients) ExpirePending(context.Context, store.WriteTx, time.Time) error { return nil }

func (c *p14RPCClients) OnCommit(store.Commit) {}
