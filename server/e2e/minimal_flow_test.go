package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/rpc"
	"github.com/csh0101/loopback/server/internal/slice"
)

// conn 是测试用的 NDJSON 客户端：每个请求一行，按顺序读回一行（§6.1、§6.2）。
type conn struct {
	t   *testing.T
	c   net.Conn
	r   *bufio.Reader
	seq int
}

func dial(t *testing.T, path string) *conn {
	t.Helper()
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return &conn{t: t, c: c, r: bufio.NewReader(c)}
}

func (c *conn) raw(line []byte) protocol.Response {
	c.t.Helper()
	_ = c.c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.c.Write(append(line, '\n')); err != nil {
		c.t.Fatalf("write: %v", err)
	}
	out, err := c.r.ReadBytes('\n')
	if err != nil {
		c.t.Fatalf("read: %v", err)
	}
	var resp protocol.Response
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&resp); err != nil {
		c.t.Fatalf("bad envelope %s: %v", out, err)
	}
	if resp.V != protocol.Version {
		c.t.Fatalf("envelope v=%d", resp.V)
	}
	return resp
}

// call 发请求；成功时把 result 严格解析进 out（方法的冻结结果类型），失败时返回 *protocol.Error。
func (c *conn) call(token string, method protocol.Method, params any, out any) *protocol.Error {
	c.t.Helper()
	c.seq++
	id := fmt.Sprintf("t-%d", c.seq)
	b, err := json.Marshal(protocol.Request{V: protocol.Version, ID: id, Method: method, Token: token, Params: mustJSON(c.t, params)})
	if err != nil {
		c.t.Fatal(err)
	}
	resp := c.raw(b)
	if resp.ID != id {
		c.t.Fatalf("%s: response id %q, want %q", method, resp.ID, id)
	}
	if !resp.OK {
		if resp.Error == nil || resp.Error.Retryable != resp.Error.Code.Retryable() {
			c.t.Fatalf("%s: malformed error %+v", method, resp.Error)
		}
		return resp.Error
	}
	info := protocol.LookupMethod(method)
	typed := info.NewResult()
	if err := protocol.DecodeWire(resp.Result, typed); err != nil {
		c.t.Fatalf("%s: result does not match frozen type: %v (%s)", method, err, resp.Result)
	}
	if out != nil {
		if reflect.TypeOf(out) != reflect.TypeOf(typed) {
			c.t.Fatalf("%s: out is %T, frozen result type is %T", method, out, typed)
		}
		reflect.ValueOf(out).Elem().Set(reflect.ValueOf(typed).Elem())
	}
	return nil
}

func (c *conn) mustOK(token string, method protocol.Method, params any, out any) {
	c.t.Helper()
	if e := c.call(token, method, params, out); e != nil {
		c.t.Fatalf("%s: unexpected error %s: %s %v", method, e.Code, e.Message, e.Details)
	}
}

func (c *conn) mustErr(token string, method protocol.Method, params any, code protocol.ErrorCode) *protocol.Error {
	c.t.Helper()
	e := c.call(token, method, params, nil)
	if e == nil || e.Code != code {
		c.t.Fatalf("%s: want %s, got %+v", method, code, e)
	}
	return e
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestMinimalFlow 是附录 E 第 0b 波的最小流程：
// register(agent) → UI approve → register(source) → approve → items.push → tasks.claim → tasks.submit → items.accept。
func TestMinimalFlow(t *testing.T) {
	base := t.TempDir()
	sockDir, err := os.MkdirTemp("/tmp", "lb-e2e-") // 保持 socket 路径短于 104 字节
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	t.Setenv(config.EnvDataDir, filepath.Join(base, "data"))
	t.Setenv(config.EnvSocket, filepath.Join(sockDir, "s.sock"))
	t.Setenv(config.EnvConfigDir, filepath.Join(base, "config"))

	srv, err := slice.Start(slice.Options{DataDir: os.Getenv(config.EnvDataDir), Socket: os.Getenv(config.EnvSocket)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })

	// 方法登记表：slice 用到的每个方法都在冻结表和归属表里。
	for _, mi := range protocol.Methods {
		if _, ok := srv.Registry().Lookup(mi.Name); ok {
			if _, owned := rpc.Owners[mi.Name]; !owned {
				t.Errorf("%s has no owner in rpc.Owners", mi.Name)
			}
		}
	}
	if missing, extra := rpc.OwnersMissing(); len(missing)+len(extra) > 0 {
		t.Errorf("rpc.Owners mismatch: missing %v extra %v", missing, extra)
	}

	// §6.1：socket 0600，目录 0700。
	if st, err := os.Stat(os.Getenv(config.EnvSocket)); err != nil {
		t.Fatal(err)
	} else if st.Mode().Perm() != 0o600 || st.Mode()&os.ModeSocket == 0 {
		t.Errorf("socket mode: %v %v", st.Mode(), err)
	}
	if st, err := os.Stat(sockDir); err != nil {
		t.Fatal(err)
	} else if st.Mode().Perm() != 0o700 {
		t.Errorf("socket dir mode: %v %v", st.Mode(), err)
	}
	uiTokenBytes, err := os.ReadFile(filepath.Join(os.Getenv(config.EnvDataDir), config.UITokenFile))
	if err != nil {
		t.Fatal(err)
	}
	ui := string(uiTokenBytes)

	c := dial(t, os.Getenv(config.EnvSocket))
	var lastCursor int64
	checkCursor := func(cur int64) {
		t.Helper()
		if cur <= lastCursor {
			t.Fatalf("cursor not increasing: %d after %d", cur, lastCursor)
		}
		lastCursor = cur
	}

	// 信封层错误（§5.10 第 1 级）。
	if r := c.raw([]byte(`{not json`)); r.OK || r.Error.Code != protocol.CodeBadRequest {
		t.Fatalf("bad json: %+v", r.Error)
	}
	if r := c.raw([]byte(`{"v":2,"id":"x","method":"hello"}`)); r.OK || r.Error.Code != protocol.CodeUnsupportedVersion || r.ID != "x" {
		t.Fatalf("v=2: %+v", r)
	}
	if r := c.raw([]byte(`{"v":1,"id":"y","method":"no.such"}`)); r.OK || r.Error.Code != protocol.CodeMethodNotFound {
		t.Fatalf("unknown method: %+v", r.Error)
	}

	var hello protocol.HelloResult
	c.mustOK("", protocol.MethodHello, protocol.HelloParams{Client: protocol.HelloClient{Kind: "cli", Version: "test"}}, &hello)
	if hello.Protocol.Min > protocol.Version || hello.Protocol.Max < protocol.Version || hello.InstanceID == nil || *hello.InstanceID == "" {
		t.Fatalf("hello: %+v", hello)
	}

	// 1. 智能体注册 → pending。
	var reg protocol.ClientsRegisterResult
	c.mustOK("", protocol.MethodClientsRegister, protocol.ClientsRegisterParams{Kind: protocol.ClientAgent, Name: "cindy", DisplayName: protocol.Ptr("Cindy"), Letter: protocol.Ptr("C")}, &reg)
	if reg.CredentialGen != 1 || reg.State != protocol.ClientPending || reg.Token == "" || reg.ClientID == "" {
		t.Fatalf("register: %+v", reg)
	}
	checkCursor(reg.Cursor)
	agentTok, agentID := reg.Token, reg.ClientID
	// 名字被占用（不带 token）。
	c.mustErr("", protocol.MethodClientsRegister, protocol.ClientsRegisterParams{Kind: protocol.ClientAgent, Name: "cindy"}, protocol.CodeClientNameTaken)
	// pending 的 token 调用业务方法：CLIENT_PENDING_APPROVAL（可重试）。
	if e := c.mustErr(agentTok, protocol.MethodTasksClaim, protocol.TasksClaimParams{Next: protocol.Ptr(true)}, protocol.CodeClientPendingApproval); !e.Retryable {
		t.Fatal("CLIENT_PENDING_APPROVAL must be retryable")
	}
	// 匿名调用 UI 方法：UNAUTHENTICATED；未知 token：UNAUTHENTICATED。
	c.mustErr("", protocol.MethodClientsApprove, protocol.ClientIDParams{ClientID: agentID}, protocol.CodeUnauthenticated)
	c.mustErr("bogus", protocol.MethodTasksList, protocol.TasksListParams{}, protocol.CodeUnauthenticated)

	// 2. 测试 UI 身份同意。
	var mr protocol.MutationResult
	c.mustOK(ui, protocol.MethodClientsApprove, protocol.ClientIDParams{MutationParams: protocol.MutationParams{RequestID: "ui-1"}, ClientID: agentID}, &mr)
	checkCursor(mr.Cursor)
	// 带匹配 token 再注册：返回当前状态（幂等，§6.3）。
	c.mustOK(agentTok, protocol.MethodClientsRegister, protocol.ClientsRegisterParams{Kind: protocol.ClientAgent, Name: "cindy"}, &reg)
	if reg.State != protocol.ClientApproved || reg.Token != "" || reg.ClientID != agentID {
		t.Fatalf("re-register: %+v", reg)
	}

	// 3. 命令行来源注册并同意。
	c.mustOK("", protocol.MethodClientsRegister, protocol.ClientsRegisterParams{Kind: protocol.ClientSource, Name: "ci-bot"}, &reg)
	srcTok, srcID := reg.Token, reg.ClientID
	c.mustOK(ui, protocol.MethodClientsApprove, protocol.ClientIDParams{ClientID: srcID}, &mr)
	checkCursor(mr.Cursor)

	// 4. 投递事项（第三方，指派给 cindy）；权限矩阵：智能体不能 push。
	c.mustErr(agentTok, protocol.MethodItemsPush, protocol.ItemsPushParams{Ref: "r1", Title: "x"}, protocol.CodeForbidden)
	push := protocol.ItemsPushParams{MutationParams: protocol.MutationParams{RequestID: "op1-1"}, Ref: "build-1234",
		Title: "构建失败：main #1234", Assign: protocol.Ptr("cindy")}
	var pushed protocol.ItemsPushResult
	c.mustOK(srcTok, protocol.MethodItemsPush, push, &pushed)
	if pushed.ItemID != "task_001" || pushed.Deduplicated {
		t.Fatalf("push: %+v", pushed)
	}
	checkCursor(pushed.Cursor)
	c.mustOK(srcTok, protocol.MethodItemsPush, push, &pushed)
	if pushed.ItemID != "task_001" || !pushed.Deduplicated {
		t.Fatalf("dedupe: %+v", pushed)
	}

	// 5. 领取（编号用非规范写法 "1"，返回规范形式）。
	var claimed protocol.TaskLeaseResult
	c.mustOK(agentTok, protocol.MethodTasksClaim, protocol.TasksClaimParams{TaskID: protocol.Ptr("1")}, &claimed)
	if claimed.Task.ID != "task_001" || claimed.Task.State != protocol.StateInProgress || !claimed.Task.HeldByMe ||
		claimed.Lease == "" || claimed.Task.Assignee == nil || *claimed.Task.Assignee != "cindy" ||
		claimed.Task.Origin.Trust != protocol.TrustThirdParty || len(claimed.Task.UntrustedFields) == 0 {
		t.Fatalf("claim: %+v", claimed)
	}
	checkCursor(claimed.Cursor)
	lease := claimed.Lease
	var replay protocol.TaskLeaseResult
	c.mustOK(agentTok, protocol.MethodTasksClaim, protocol.TasksClaimParams{TaskID: protocol.Ptr("1"), Lease: &lease}, &replay)
	if replay.Lease != lease || replay.Cursor != claimed.Cursor {
		t.Fatal("same holder and lease should return original lease without changing the task")
	}

	c.mustErr(agentTok, protocol.MethodTasksClaim, protocol.TasksClaimParams{TaskID: protocol.Ptr("task_001")}, protocol.CodeTaskAlreadyClaimed)

	// 6. 提交：缺租约 → BAD_REQUEST(field=lease)；错租约 → TASK_NOT_HELD(unknown_lease)；正确 → awaiting_review。
	sub := protocol.TasksSubmitParams{TaskID: "task_001", Summary: "已修复 3 个失败的测试"}
	if e := c.mustErr(agentTok, protocol.MethodTasksSubmit, sub, protocol.CodeBadRequest); e.Details[protocol.DetailField] != "lease" {
		t.Fatalf("missing lease details: %v", e.Details)
	}
	sub.Lease = "not-my-lease"
	if e := c.mustErr(agentTok, protocol.MethodTasksSubmit, sub, protocol.CodeTaskNotHeld); e.Details[protocol.DetailReason] != string(protocol.LeaseUnknown) {
		t.Fatalf("wrong lease details: %v", e.Details)
	}
	sub.Lease = lease
	var submitted protocol.TaskResult
	c.mustOK(agentTok, protocol.MethodTasksSubmit, sub, &submitted)
	if submitted.Task.State != protocol.StateAwaitingReview {
		t.Fatalf("submit: %+v", submitted.Task)
	}
	checkCursor(submitted.Cursor)
	if e := c.mustErr(agentTok, protocol.MethodTasksSubmit, sub, protocol.CodeTaskNotHeld); e.Details[protocol.DetailReason] != string(protocol.LeaseSubmitted) {
		t.Fatalf("resubmit details: %v", e.Details)
	}

	// 7. 验收：智能体不能闭环（I-1）；过期 version → VERSION_CONFLICT；正确 version → done。
	c.mustErr(agentTok, protocol.MethodItemsAccept, protocol.ItemActionParams{ItemID: "task_001", ExpectedVersion: protocol.Ptr[int64](1)}, protocol.CodeForbidden)
	var got protocol.ItemsGetResult
	c.mustOK(ui, protocol.MethodItemsGet, protocol.ItemsGetParams{ItemID: "task_001"}, &got)
	if got.Item.State != protocol.StateAwaitingReview || got.Item.Group != protocol.GroupNeed || got.Item.Executor == nil ||
		got.Item.Executor.ID != agentID || len(got.Item.Submissions) != 1 {
		t.Fatalf("item before accept: %+v", got.Item)
	}
	c.mustErr(ui, protocol.MethodItemsAccept, protocol.ItemActionParams{ItemID: "task_001", ExpectedVersion: protocol.Ptr(got.Item.Version - 1)}, protocol.CodeVersionConflict)
	if e := c.mustErr(ui, protocol.MethodItemsAccept, protocol.ItemActionParams{ItemID: "task_001"}, protocol.CodeBadRequest); e.Details[protocol.DetailField] != "expected_version" {
		t.Fatalf("missing expected_version: %v", e.Details)
	}
	if e := c.mustErr(ui, protocol.MethodItemsAccept, protocol.ItemActionParams{ExpectedVersion: protocol.Ptr[int64](1)}, protocol.CodeBadRequest); e.Details[protocol.DetailField] != "item_id" {
		t.Fatalf("validator: %v", e.Details)
	}
	var undo protocol.UndoResult
	c.mustOK(ui, protocol.MethodItemsAccept, protocol.ItemActionParams{MutationParams: protocol.MutationParams{RequestID: "ui-9"},
		ItemID: "task_001", ExpectedVersion: protocol.Ptr(got.Item.Version)}, &undo)
	if undo.UndoToken == "" {
		t.Fatal("accept must return undo_token")
	}
	checkCursor(undo.Cursor)
	c.mustOK(ui, protocol.MethodItemsGet, protocol.ItemsGetParams{ItemID: "task_1"}, &got)
	wantTimeline := []protocol.TimelineType{protocol.TLItemCreated, protocol.TLItemQueued, protocol.TLTaskClaimed, protocol.TLTaskSubmitted, protocol.TLItemAwaitingReview, protocol.TLItemAccepted}
	if got.Item.Timeline == nil || len(*got.Item.Timeline) != len(wantTimeline) {
		t.Fatal("missing item history")
	}
	for i, event := range *got.Item.Timeline {
		if event.Type != wantTimeline[i] || event.Seq != int64(i+1) {
			t.Fatalf("timeline event %d: %+v", i, event)
		}
	}
	if got.Item.State != protocol.StateDone || got.Item.Group != protocol.GroupDone || got.Item.CloseReason == nil ||
		*got.Item.CloseReason != protocol.CloseAccepted || got.Item.Holder != nil || got.Item.ClosedAt == nil {
		t.Fatalf("item after accept: %+v", got.Item)
	}

	// 每个错误码都有退出码映射（§7.3）。
	for _, code := range protocol.AllErrorCodes {
		if protocol.ExitCodeFor(code) == protocol.ExitOK {
			t.Errorf("%s maps to exit 0", code)
		}
	}
}

// The frozen dispatcher must preserve the outbound key even though §9.7 owns its replay,
// and it must distinguish §6.5 absent fields from legitimate false, zero and null.
func TestDispatchParameterContract(t *testing.T) {
	for _, test := range []struct {
		method protocol.Method
		raw    string
		field  string
	}{
		{protocol.MethodArtifactsBegin, `{"task_id":"1","lease":"x","name":"a","size":0,"sha256":"x"}`, "exec_bit"},
		{protocol.MethodArtifactsChunk, `{"upload_id":"u","lease":"x","data":"a"}`, "offset"},
		{protocol.MethodItemsAssign, `{"item_id":"1","expected_version":1}`, "client_id"},
		{protocol.MethodItemsAssign, `{"item_id":"1","expected_version":null,"client_id":null}`, "expected_version"},
		{protocol.MethodItemsReplySource, `{"text":"x","item_id":"1"}`, "request_id"},
		{protocol.MethodTasksList, `{"scope":null}`, "scope"},
		{protocol.MethodStatus, `null`, "params"},
	} {
		_, _, err := rpc.DecodeParams(protocol.LookupMethod(test.method), []byte(test.raw))
		if pe := rpc.ToProtocolError(err); pe == nil || pe.Code != protocol.CodeBadRequest || pe.Details["field"] != test.field {
			t.Errorf("%s %s: expected BAD_REQUEST(%s), got %v", test.method, test.raw, test.field, pe)
		}
	}
	_, rid, err := rpc.DecodeParams(protocol.LookupMethod(protocol.MethodItemsReplySource), []byte(`{"request_id":"键","REQUEST_ID":"unknown","text":"x","item_id":"1"}`))
	if err != nil || rid != "键" {
		t.Fatalf("outbound key = %q, err %v", rid, err)
	}
}
