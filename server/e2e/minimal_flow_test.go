package e2e

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/rpc"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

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

func i2Version(ui *conn, id string) *int64 { v := i2Item(ui, id).Version; return &v }
func i2Action(ui *conn, id string, m protocol.Method) protocol.UndoResult {
	ui.t.Helper()
	var r protocol.UndoResult
	ui.mustOK("", m, protocol.ItemActionParams{ItemID: id, ExpectedVersion: i2Version(ui, id)}, &r)
	return r
}
func i2Next(s *i2Sys) protocol.TaskLeaseResult {
	s.t.Helper()
	var r protocol.TaskLeaseResult
	s.ctlJSON(&r, "--agent", "worker", "tasks", "next", "--wait", "3")
	return r
}
func i2Held(s *i2Sys, r protocol.TaskLeaseResult, out any, cmd string, args ...string) {
	s.t.Helper()
	s.ctlJSON(out, append([]string{"--agent", "worker", "--lease", r.Lease, "tasks", cmd, r.Task.ID}, args...)...)
}
func i2Assigned(ui *conn, client, title string) string {
	ui.t.Helper()
	id, _ := i2Create(ui, title, protocol.AssignTo{Kind: protocol.AssignToAgent, ClientID: &client})
	return id
}
func TestE2E01Registration(t *testing.T) {
	s := i2Start(t)
	ui := s.ui()
	sub := s.subscribe()
	for _, n := range []string{"worker", "denied"} {
		p := s.ctlAsync("--json", "register", "--agent", n, "--wait", "15")
		var id string
		sub.waitFor("pending registration", func() bool {
			for _, c := range sub.clients {
				if c.Name == n {
					id = c.ID
					return true
				}
			}
			return false
		})
		m := protocol.MethodClientsApprove
		if n == "denied" {
			m = protocol.MethodClientsReject
		}
		ui.mustOK("", m, protocol.ClientIDParams{ClientID: id}, nil)
		o := p.wait(t)
		cr := s.credential(n)
		if cr.ClientID != id || cr.Token == "" {
			t.Fatal("missing credential")
		}
		if n == "denied" {
			if o.Code != 3 {
				t.Fatal("rejection exit", o.Code)
			}
			s.raw().mustErr(cr.Token, protocol.MethodTasksList, protocol.TasksListParams{}, protocol.CodeUnauthenticated)
			continue
		}
		if o.Code != 0 {
			t.Fatal(o.Stderr)
		}
		var code protocol.CodeResult
		ui.mustOK("", protocol.MethodClientsReissue, protocol.ClientIDParams{ClientID: id}, &code)
		if err := os.Remove(filepath.Join(s.d.Config, protocol.CredentialsFileName)); err != nil {
			t.Fatal(err)
		}
		s.ctlJSON(nil, "--agent", n, "register", "--code", code.Code)
		if s.credential(n).CredentialGen != cr.CredentialGen+1 {
			t.Fatal("generation did not advance")
		}
		s.raw().mustErr(cr.Token, protocol.MethodTasksList, protocol.TasksListParams{}, protocol.CodeUnauthenticated)
	}
}
func TestE2E02MinimalFlow(t *testing.T) {
	s := i2Start(t)
	ui := s.ui()
	a := s.agent(ui, "worker")
	id := i2Assigned(ui, a, "交付")
	sub := s.subscribe()
	sub.consistent(ui, id)
	r := i2Next(s)
	if r.Task.ID != id || r.Task.State != protocol.StateInProgress {
		t.Fatal("claim")
	}
	sub.consistent(ui, id)
	i2Held(s, r, nil, "plan", "--step", "第一步", "--step", "第二步")
	sub.consistent(ui, id)
	i2Held(s, r, nil, "progress", "--step", "0", "--text", "开始")
	sub.consistent(ui, id)
	if v := i2Item(ui, id); len(v.Plan) != 2 || v.Plan[0].Index != 0 || v.Plan[0].Status != protocol.StepDoing {
		t.Fatal("step zero")
	}
	var ask protocol.TaskResult
	i2Held(s, r, &ask, "ask", "--question", "颜色？")
	sub.consistent(ui, id)
	ui.mustOK("", protocol.MethodItemsAnswer, protocol.ItemsAnswerParams{ItemID: id, Text: "蓝", ExpectedVersion: i2Version(ui, id)}, nil)
	var wr protocol.TasksWaitResult
	s.ctlJSON(&wr, "--agent", "worker", "tasks", "wait", "--task", id, "--lease", r.Lease, "--after", fmt.Sprint(ask.Cursor), "--timeout", "3")
	if wr.Reason != protocol.WaitAnswered || wr.Task == nil || len(wr.Task.Exchanges) != 1 || wr.Task.Exchanges[0].Answer == nil || *wr.Task.Exchanges[0].Answer != "蓝" {
		t.Fatal("answer")
	}
	sub.consistent(ui, id)
	path := i2Artifact(s, ui, r)
	if n, err := unix.Getxattr(path, "com.apple.quarantine", nil); err != nil || n == 0 {
		t.Fatal("quarantine", err)
	}
	sub.consistent(ui, id)
	s.raw().mustErr(s.credential("worker").Token, protocol.MethodItemsAccept, protocol.ItemActionParams{ItemID: id, ExpectedVersion: i2Version(ui, id)}, protocol.CodeForbidden)
	i2Action(ui, id, protocol.MethodItemsAccept)
	sub.consistent(ui, id)
	v := i2Item(ui, id)
	tl := i2Timeline(v)
	if v.State != protocol.StateDone || len(tl) == 0 || tl[len(tl)-1] != protocol.TLItemAccepted {
		t.Fatal("accept", tl)
	}
	for _, kind := range []protocol.TimelineType{protocol.TLTaskClaimed, protocol.TLTaskPlanSet, protocol.TLTaskAsked, protocol.TLTaskAnswered, protocol.TLTaskSubmitted} {
		if !slices.Contains(tl, kind) {
			t.Fatal("timeline missing", kind)
		}
	}
}
func i2Artifact(s *i2Sys, ui *conn, r protocol.TaskLeaseResult) string {
	s.t.Helper()
	input := filepath.Join(s.d.Home, "result.txt")
	data := bytes.Repeat([]byte("chunk\n"), 2400)
	if err := os.WriteFile(input, data, 0600); err != nil {
		s.t.Fatal(err)
	}
	i2Held(s, r, nil, "submit", "--summary", "已完成", "--artifact", input)
	v := i2Item(ui, r.Task.ID)
	if v.State != protocol.StateAwaitingReview || len(v.Submissions) != 1 || len(v.Submissions[0].Artifacts) != 1 {
		s.t.Fatal("missing artifact")
	}
	var ar protocol.ItemsArtifactPathResult
	ui.mustOK("", protocol.MethodItemsArtifactPath, protocol.ItemsArtifactPathParams{ArtifactID: v.Submissions[0].Artifacts[0].ID}, &ar)
	b, err := os.ReadFile(ar.Path)
	if err != nil || !bytes.Equal(b, data) {
		s.t.Fatal("artifact bytes", err)
	}
	st, err := os.Stat(ar.Path)
	if err != nil || st.Mode().Perm() != 0400 {
		s.t.Fatal("artifact permissions", err)
	}
	return ar.Path
}
func TestE2E03Rework(t *testing.T) {
	s := i2Start(t)
	ui := s.ui()
	id := i2Assigned(ui, s.agent(ui, "worker"), "返工")
	r := i2Next(s)
	i2Held(s, r, nil, "submit", "--summary", "第一版")
	ui.mustOK("", protocol.MethodItemsReject, protocol.ItemsRejectParams{ItemID: id, Feedback: "请补测", ExpectedVersion: i2Version(ui, id)}, nil)
	r = i2Next(s)
	if r.Task.ID != id || r.Task.ReworkFeedback == nil || *r.Task.ReworkFeedback != "请补测" || r.Task.PreviousSubmission == nil || r.Task.PreviousSubmission.Summary != "第一版" {
		t.Fatal("missing rework history")
	}
	i2Held(s, r, nil, "submit", "--summary", "第二版")
	if v := i2Item(ui, id); len(v.Submissions) != 2 || v.State != protocol.StateAwaitingReview {
		t.Fatal("second round")
	}
}
func TestE2E04Undo(t *testing.T) {
	s := i2Start(t)
	ui := s.ui()
	id := i2Assigned(ui, s.agent(ui, "worker"), "撤销")
	r := i2Next(s)
	undo := func(res protocol.UndoResult) {
		ui.mustOK("", protocol.MethodItemsUndo, protocol.ItemsUndoParams{UndoToken: res.UndoToken}, nil)
	}
	// Leave a committed upload unattached so the two undo paths must distinguish it.
	data := []byte("orphan test")
	token := s.credential("worker").Token
	agent := s.raw()
	var upload protocol.ArtifactsBeginResult
	agent.mustOK(token, protocol.MethodArtifactsBegin, protocol.ArtifactsBeginParams{TaskID: id, Lease: r.Lease, Name: "orphan.txt", Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}, &upload)
	agent.mustOK(token, protocol.MethodArtifactsChunk, protocol.ArtifactsChunkParams{UploadID: upload.UploadID, Lease: r.Lease, Data: base64.StdEncoding.EncodeToString(data)}, nil)
	agent.mustOK(token, protocol.MethodArtifactsCommit, protocol.ArtifactsCommitParams{UploadID: upload.UploadID, Lease: r.Lease}, nil)
	artifactState := func() string {
		return strings.TrimSpace(string(i2Query(s, filepath.Join(s.d.Data, "loopback.db"), "SELECT state FROM artifacts")))
	}
	released := i2Action(ui, id, protocol.MethodItemsRelease)
	if artifactState() != "orphaned" {
		t.Fatal("release did not orphan artifact")
	}
	undo(released)
	if artifactState() != "committed" {
		t.Fatal("undo did not restore artifact", artifactState())
	}
	var wr protocol.TasksWaitResult
	s.ctlJSON(&wr, "--agent", "worker", "tasks", "wait", "--task", id, "--lease", r.Lease, "--after", fmt.Sprint(released.Cursor), "--timeout", "3")
	if wr.Reason != protocol.WaitRestored {
		t.Fatal(wr.Reason)
	}
	i2Held(s, r, nil, "progress", "--text", "继续")
	i2Action(ui, id, protocol.MethodItemsRelease)
	undo(i2Action(ui, id, protocol.MethodItemsDismiss))
	if v := i2Item(ui, id); v.State != protocol.StatePending || v.Holder != nil {
		t.Fatal("dismiss undo revived holder")
	}
	if artifactState() != "orphaned" {
		t.Fatal("undo of dismissal revived orphaned artifact")
	}
	var pause protocol.UndoResult
	ui.mustOK("", protocol.MethodServiceSetAccepting, protocol.ServiceSetAcceptingParams{Accepting: protocol.Ptr(false)}, &pause)
	if accept := ui.status().Accepting; accept == nil || *accept {
		t.Fatal("service not paused")
	}
	undo(pause)
	if accept := ui.status().Accepting; accept == nil || !*accept {
		t.Fatal("accepting")
	}
}
func TestE2E05Source(t *testing.T) {
	s := i2Start(t)
	ui := s.ui()
	a := s.agent(ui, "worker")
	src := protocol.SourceIDCLIPrefix + s.source(ui, "bot")
	args := []string{"--source", "bot", "items", "push", "--ref", "one", "--title", "test"}
	var first, second protocol.ItemsPushResult
	s.ctlJSON(&first, args...)
	s.ctlJSON(&second, args...)
	if !second.Deduplicated || second.ItemID != first.ItemID {
		t.Fatal("deduplication")
	}
	s.ctlFail(7, "NO_TASK_AVAILABLE", "--agent", "worker", "tasks", "next")
	ui.mustOK("", protocol.MethodRoutesAdd, protocol.RouteParams{SourceID: src, ClientID: a}, nil)
	if i2Next(s).Task.ID != first.ItemID {
		t.Fatal("routing")
	}
	sub := s.subscribe()
	for _, status := range []string{"auth_failed", "ok"} {
		s.ctlJSON(nil, "--source", "bot", "sources", "report", "--status", status)
		sub.waitFor(status, func() bool {
			if sub.sources[src].Status != status {
				return false
			}
			for _, v := range sub.items {
				if v.Alert != nil && v.Alert.Code == protocol.AlertSourceAuth && v.Alert.SubjectID == src {
					return status == "auth_failed" && v.State == protocol.StateAlertOpen || status == "ok" && v.State == protocol.StateResolved
				}
			}
			return false
		})
	}
	ui.mustOK("", protocol.MethodSourcesPause, protocol.SourcesPauseParams{SourceID: src, Paused: protocol.Ptr(true)}, nil)
	o := s.ctl("--source", "bot", "items", "push", "--ref", "two", "--title", "paused")
	if o.errCode() != "SOURCE_PAUSED" {
		t.Fatal(o.Stderr)
	}
	ui.mustOK("", protocol.MethodSourcesRemove, protocol.SourceIDParams{SourceID: src}, nil)
}
func TestE2E10Bidi(t *testing.T) {
	s := i2Start(t)
	ui := s.ui()
	var reg struct {
		ClientID string `json:"client_id"`
	}
	s.ctlJSON(&reg, "--agent", "worker", "register", "--display-name", "测\u202e试")
	sub := s.subscribe()
	sub.waitFor("display name", func() bool { return sub.clients[reg.ClientID].DisplayName == "测试" })
	id, _ := i2Create(ui, "标\u2069题", protocol.AssignTo{Kind: protocol.AssignToSelf})
	if i2Item(ui, id).Title != "标题" {
		t.Fatal("title")
	}
}

func TestMinimalFlow(t *testing.T) {
	s := i2Start(t)
	ui := s.ui()
	c := s.raw()
	if missing, extra := rpc.OwnersMissing(); len(missing)+len(extra) > 0 {
		t.Fatal("method owners", missing, extra)
	}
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
	ui.mustOK("", protocol.MethodClientsApprove, protocol.ClientIDParams{MutationParams: protocol.MutationParams{RequestID: "ui-1"}, ClientID: agentID}, &mr)
	checkCursor(mr.Cursor)
	// 带匹配 token 再注册：返回当前状态（幂等，§6.3）。
	c.mustOK(agentTok, protocol.MethodClientsRegister, protocol.ClientsRegisterParams{Kind: protocol.ClientAgent, Name: "cindy"}, &reg)
	if reg.State != protocol.ClientApproved || reg.Token != "" || reg.ClientID != agentID {
		t.Fatalf("re-register: %+v", reg)
	}

	// 3. 命令行来源注册并同意。
	c.mustOK("", protocol.MethodClientsRegister, protocol.ClientsRegisterParams{Kind: protocol.ClientSource, Name: "ci-bot"}, &reg)
	srcTok, srcID := reg.Token, reg.ClientID
	ui.mustOK("", protocol.MethodClientsApprove, protocol.ClientIDParams{ClientID: srcID}, &mr)
	checkCursor(mr.Cursor)

	// 4. 投递事项（第三方，指派给 cindy）；权限矩阵：智能体不能 push。
	c.mustErr(agentTok, protocol.MethodItemsPush, protocol.ItemsPushParams{Ref: "r1", Title: "x"}, protocol.CodeForbidden)
	push := protocol.ItemsPushParams{MutationParams: protocol.MutationParams{RequestID: "op1-1"}, Ref: "build-1234",
		Title: "构建失败：main #1234", Assign: protocol.Ptr("cindy")}
	var pushed protocol.ItemsPushResult
	c.mustOK(srcTok, protocol.MethodItemsPush, push, &pushed)
	if pushed.ItemID == "" || pushed.Deduplicated {
		t.Fatalf("push: %+v", pushed)
	}
	checkCursor(pushed.Cursor)
	id := pushed.ItemID
	short := strings.TrimLeft(strings.TrimPrefix(id, "task_"), "0")
	push.RequestID = "op1-2"
	c.mustOK(srcTok, protocol.MethodItemsPush, push, &pushed)
	if pushed.ItemID != id || !pushed.Deduplicated {
		t.Fatalf("dedupe: %+v", pushed)
	}

	// 5. 领取（编号用非规范写法 "1"，返回规范形式）。
	var claimed protocol.TaskLeaseResult
	c.mustOK(agentTok, protocol.MethodTasksClaim, protocol.TasksClaimParams{TaskID: protocol.Ptr(short)}, &claimed)
	if claimed.Task.ID != id || claimed.Task.State != protocol.StateInProgress || !claimed.Task.HeldByMe ||
		claimed.Lease == "" || claimed.Task.Assignee == nil || *claimed.Task.Assignee != "cindy" ||
		claimed.Task.Origin.Trust != protocol.TrustThirdParty || len(claimed.Task.UntrustedFields) == 0 {
		t.Fatalf("claim: %+v", claimed)
	}
	checkCursor(claimed.Cursor)
	lease := claimed.Lease
	var replay protocol.TaskLeaseResult
	c.mustOK(agentTok, protocol.MethodTasksClaim, protocol.TasksClaimParams{TaskID: protocol.Ptr(short), Lease: &lease}, &replay)
	if replay.Lease != lease || !reflect.DeepEqual(replay.Task, claimed.Task) {
		t.Fatal("same holder and lease should return original lease without changing the task")
	}

	c.mustErr(agentTok, protocol.MethodTasksClaim, protocol.TasksClaimParams{TaskID: protocol.Ptr(id)}, protocol.CodeTaskAlreadyClaimed)

	// 6. 提交：缺租约 → BAD_REQUEST(field=lease)；错租约 → TASK_NOT_HELD(unknown_lease)；正确 → awaiting_review。
	sub := protocol.TasksSubmitParams{TaskID: id, Summary: "已修复 3 个失败的测试"}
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
	c.mustErr(agentTok, protocol.MethodItemsAccept, protocol.ItemActionParams{ItemID: id, ExpectedVersion: protocol.Ptr[int64](1)}, protocol.CodeForbidden)
	var got protocol.ItemsGetResult
	ui.mustOK("", protocol.MethodItemsGet, protocol.ItemsGetParams{ItemID: id}, &got)
	if got.Item.State != protocol.StateAwaitingReview || got.Item.Group != protocol.GroupNeed || got.Item.Executor == nil ||
		got.Item.Executor.ID != agentID || len(got.Item.Submissions) != 1 {
		t.Fatalf("item before accept: %+v", got.Item)
	}
	ui.mustErr("", protocol.MethodItemsAccept, protocol.ItemActionParams{ItemID: id, ExpectedVersion: protocol.Ptr(got.Item.Version - 1)}, protocol.CodeVersionConflict)
	if e := ui.mustErr("", protocol.MethodItemsAccept, protocol.ItemActionParams{ItemID: id}, protocol.CodeBadRequest); e.Details[protocol.DetailField] != "expected_version" {
		t.Fatalf("missing expected_version: %v", e.Details)
	}
	if e := ui.mustErr("", protocol.MethodItemsAccept, protocol.ItemActionParams{ExpectedVersion: protocol.Ptr[int64](1)}, protocol.CodeBadRequest); e.Details[protocol.DetailField] != "item_id" {
		t.Fatalf("validator: %v", e.Details)
	}
	var undo protocol.UndoResult
	ui.mustOK("", protocol.MethodItemsAccept, protocol.ItemActionParams{MutationParams: protocol.MutationParams{RequestID: "ui-9"},
		ItemID: id, ExpectedVersion: protocol.Ptr(got.Item.Version)}, &undo)
	if undo.UndoToken == "" {
		t.Fatal("accept must return undo_token")
	}
	checkCursor(undo.Cursor)
	ui.mustOK("", protocol.MethodItemsGet, protocol.ItemsGetParams{ItemID: "task_" + short}, &got)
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
