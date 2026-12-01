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
	"github.com/csh0101/loopback/server/internal/notify"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

type notifyTestEnv struct {
	t   *testing.T
	ctx context.Context
	st  store.Store
	c   *core.Core
	pol *notify.Policy
	reg *Registry
	cfg config.Static
}

func newNotifyTestEnv(t *testing.T) *notifyTestEnv {
	t.Helper()
	dir := t.TempDir()
	ctx := context.Background()
	st, err := store.Open(ctx, store.Options{Path: filepath.Join(dir, "loopback.db"), BackupDir: filepath.Join(dir, "backups")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := config.Defaults()
	cfg.Paths.DataDir = dir
	// 10:00 UTC，不在默认免打扰时段内。
	c := core.New(core.Deps{Store: st, Config: cfg, Clock: core.NewFakeClock(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), time.UTC)})
	pol := notify.New(c)
	c.Notifier = pol
	reg := NewRegistry()
	RegisterNotify(reg)
	return &notifyTestEnv{t: t, ctx: ctx, st: st, c: c, pol: pol, reg: reg, cfg: cfg}
}

// call 走与服务相同的路径：解析参数 → Registry.Dispatch（Validate、Mutator）。
func (e *notifyTestEnv) call(p core.Principal, params any, services *Services) (json.RawMessage, error) {
	e.t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		e.t.Fatal(err)
	}
	info := protocol.LookupMethod(protocol.MethodNotifyAck)
	decoded, reqID, err := DecodeParams(info, raw)
	if err != nil {
		return nil, err
	}
	env := &Env{Core: e.c, Principal: p, Method: info, RequestID: reqID, Config: e.cfg, Services: services}
	return e.reg.Dispatch(e.ctx, env, decoded, raw)
}

func notifyErr(err error) (protocol.ErrorCode, string) {
	var pe *protocol.Error
	if !errors.As(err, &pe) {
		return "", ""
	}
	field, _ := pe.Details[protocol.DetailField].(string)
	return pe.Code, field
}

func (e *notifyTestEnv) intentState(id string) store.IntentState {
	e.t.Helper()
	var n *store.NotifyIntent
	if err := e.st.Read(e.ctx, func(tx store.ReadTx) error { var err error; n, err = tx.NotifyIntent(id); return err }); err != nil {
		e.t.Fatal(err)
	}
	return n.State
}

// notify.ack：权限（只有 UI，§6.3）与字段校验先于业务；成功时意图改为 acked，结果带 cursor（§6.5.4、§12.4）。
func TestNotifyAck_Handler(t *testing.T) {
	e := newNotifyTestEnv(t)
	if _, err := e.st.Write(e.ctx, func(tx store.WriteTx) error {
		return e.pol.Intent(e.ctx, tx, core.Intent{Category: protocol.NotifyApproval, CollapseKey: "approval:cli_X",
			Title: "X 请求接入回环", Body: "X"})
	}); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := e.st.Read(e.ctx, func(tx store.ReadTx) error {
		ns, err := tx.ListNotifyIntents(store.NotifyQuery{})
		if len(ns) == 1 {
			id = ns[0].ID
		}
		return err
	}); err != nil || id == "" {
		t.Fatalf("意图没有登记：%v", err)
	}
	ui := core.Principal{Role: protocol.RoleUI}
	svc := &Services{Notify: e.pol}

	// 权限：服务在分发前按方法表检查；只有 UI 可以调用。
	info := protocol.LookupMethod(protocol.MethodNotifyAck)
	if CheckPermission(info, protocol.RoleUI) != nil {
		t.Fatal("UI 不能调用 notify.ack")
	}
	for _, r := range []protocol.Role{protocol.RoleAgent, protocol.RoleSource, protocol.RoleAnonymous, protocol.RolePending} {
		if CheckPermission(info, r) == nil {
			t.Errorf("角色 %v 可以调用 notify.ack", r)
		}
	}
	// handler 兜底：非 UI 即使参数不合法，也先返回 FORBIDDEN（§5.10 第 3 级先于第 5 级）。
	agent := core.Principal{Role: protocol.RoleAgent, Client: &store.Client{ID: "cli_A"}}
	if _, err := e.call(agent, map[string]any{"ids": []string{""}}, svc); err == nil {
		t.Fatal("agent 调用成功")
	} else if code, _ := notifyErr(err); code != protocol.CodeForbidden {
		t.Fatalf("agent 调用返回 %v", err)
	}

	// 字段校验在业务之前：意图不变。
	for name, params := range map[string]any{
		"缺少 ids":     map[string]any{},
		"ids 为 null": map[string]any{"ids": nil},
		"空编号":        map[string]any{"ids": []string{id, ""}},
		"编号过长":       map[string]any{"ids": []string{strings.Repeat("x", 65)}},
		"太多编号":       map[string]any{"ids": make([]string, 1001)},
	} {
		_, err := e.call(ui, params, svc)
		code, field := notifyErr(err)
		if code != protocol.CodeBadRequest || field != "ids" {
			t.Errorf("%s：err=%v", name, err)
		}
	}
	if st := e.intentState(id); st != store.IntentPending {
		t.Fatalf("校验失败后意图 = %s", st)
	}

	// 成功：意图改为 acked，结果带 cursor；未知编号忽略；空列表合法。
	res, err := e.call(ui, map[string]any{"ids": []string{id, "ntf_UNKNOWN"}, "request_id": "req-1"}, svc)
	if err != nil {
		t.Fatalf("ack: %v", err)
	}
	var out protocol.MutationResult
	if err := json.Unmarshal(res, &out); err != nil || out.Cursor <= 0 {
		t.Fatalf("结果 %s（%v）", res, err)
	}
	if st := e.intentState(id); st != store.IntentAcked {
		t.Fatalf("ack 后意图 = %s", st)
	}
	if _, err := e.call(ui, map[string]any{"ids": []string{}}, svc); err != nil {
		t.Fatalf("空列表：%v", err)
	}
	// 没有注入通知策略：INTERNAL。
	if _, err := e.call(ui, map[string]any{"ids": []string{id}}, &Services{}); err == nil {
		t.Fatal("缺少通知策略时成功")
	} else if code, _ := notifyErr(err); code != protocol.CodeInternal {
		t.Fatalf("缺少通知策略时返回 %v", err)
	}
}

// notifyUIConnected 是订阅建立后的接缝：没有注入策略时什么都不做；有策略时执行离开期间汇总（§12.4）。
func TestNotifyAck_UIConnectedSeam(t *testing.T) {
	e := newNotifyTestEnv(t)
	if err := notifyUIConnected(e.ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := notifyUIConnected(e.ctx, &Env{}); err != nil {
		t.Fatal(err)
	}
	if err := notifyUIConnected(e.ctx, &Env{Services: &Services{Notify: e.pol}}); err != nil {
		t.Fatal(err)
	}
}
