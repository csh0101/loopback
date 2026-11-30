package rpc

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
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// ---- P07 handler 测试：真实 store（临时目录）+ core + 生产登记表（经 Dispatch，含第 5 级 Validate） ----

var p7T0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

type p7Presence struct {
	touches atomic.Int64
	waits   atomic.Int64
}

func (p *p7Presence) Touch(string) { p.touches.Add(1) }
func (p *p7Presence) BeginWait(string) func() {
	p.waits.Add(1)
	return func() { p.waits.Add(-1) }
}
func (p *p7Presence) Online(string) bool { return true }

type p7Env struct {
	t    testing.TB
	ctx  context.Context
	st   store.Store
	c    *core.Core
	pres *p7Presence
	reg  *Registry
}

func newP7(t testing.TB, agents int) *p7Env {
	t.Helper()
	dir := t.TempDir()
	ctx := context.Background()
	st, err := store.Open(ctx, store.Options{Path: filepath.Join(dir, "loopback.db"), BackupDir: filepath.Join(dir, "backups")})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	e := &p7Env{t: t, ctx: ctx, st: st, pres: &p7Presence{}, reg: NewRegistry()}
	RegisterTasks(e.reg)
	e.c = core.New(core.Deps{Store: st, Config: config.Defaults(), Clock: core.NewFakeClock(p7T0, nil), Version: "test",
		Presence: e.pres})
	e.write(func(tx store.WriteTx) error {
		for i := 0; i < agents; i++ {
			n := agentName(i)
			now := p7T0
			if err := tx.InsertClient(&store.Client{ID: "cli_" + n, Kind: protocol.ClientAgent, Name: n, DisplayName: n,
				Letter: "A", State: protocol.ClientApproved, TokenHash: "h-" + n, CredentialGen: 1, CreatedAt: now,
				ApprovedAt: &now}); err != nil {
				return err
			}
		}
		return tx.UpsertSource(&store.Source{ID: protocol.SourceIDManual, Type: protocol.SourceTypeManual,
			DisplayName: "手动记录", Letter: "M", Status: protocol.SourceOK, StatusSince: p7T0})
	})
	return e
}

func agentName(i int) string { return fmt.Sprintf("agent%02d", i) }

func (e *p7Env) write(fn func(tx store.WriteTx) error) {
	e.t.Helper()
	if _, err := e.st.Write(e.ctx, fn); err != nil {
		e.t.Fatalf("write: %v", err)
	}
}

func (e *p7Env) agent(i int) core.Principal {
	e.t.Helper()
	var cl *store.Client
	if err := e.st.Read(e.ctx, func(tx store.ReadTx) error {
		var err error
		cl, err = tx.Client("cli_" + agentName(i))
		return err
	}); err != nil {
		e.t.Fatal(err)
	}
	return core.Principal{Role: protocol.RoleAgent, Client: cl}
}

// call 按线上流程执行：DecodeParams（语法）→ Dispatch（Validate → handler）。
func (e *p7Env) call(ctx context.Context, p core.Principal, m protocol.Method, params any) (json.RawMessage, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	info := protocol.LookupMethod(m)
	ps, rid, err := DecodeParams(info, raw)
	if err != nil {
		return nil, err
	}
	env := &Env{Core: e.c, Principal: p, Method: info, RequestID: rid, Config: e.c.Config}
	return e.reg.Dispatch(ctx, env, ps, raw)
}

func decodeInto[T any](t testing.TB, raw json.RawMessage, err error) *T {
	t.Helper()
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	v := new(T)
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return v
}

func p7Code(err error) protocol.ErrorCode {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	if err == nil {
		return ""
	}
	return protocol.ErrorCode("GO:" + err.Error())
}

func p7Field(err error) string {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		if f, ok := pe.Details[protocol.DetailField].(string); ok {
			return f
		}
	}
	return ""
}

func (e *p7Env) setSetting(key string, v any) {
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

// createPool 用 UI 身份快速记录 n 件待领取事项（同一个事务）。
func (e *p7Env) createPool(n int) []string {
	e.t.Helper()
	var ids []string
	e.write(func(tx store.WriteTx) error {
		for i := 0; i < n; i++ {
			it, err := e.c.Transitions.CreateManual(e.ctx, tx, core.Principal{Role: protocol.RoleUI},
				&protocol.ItemsCreateParams{Title: fmt.Sprintf("事项 %d", i), AssignTo: protocol.AssignTo{Kind: protocol.AssignToPool}})
			if err != nil {
				return err
			}
			ids = append(ids, it.ID())
		}
		return nil
	})
	return ids
}

func boolp(b bool) *bool { return &b }
func intp(n int) *int    { return &n }
func strp(s string) *string {
	return &s
}

func (e *p7Env) claim(i int, taskID string) *protocol.TaskLeaseResult {
	e.t.Helper()
	raw, err := e.call(e.ctx, e.agent(i), protocol.MethodTasksClaim, map[string]any{"task_id": taskID})
	return decodeInto[protocol.TaskLeaseResult](e.t, raw, err)
}

// E-05：并发：50 个智能体同时 claim 同一事项，恰好一个成功；50 个同时 next --wait，新事项只被一个领走，其余继续等待。
func TestE05_ConcurrentClaims(t *testing.T) {
	const n = 50
	e := newP7(t, n)
	ids := e.createPool(1)

	var wg sync.WaitGroup
	var ok atomic.Int64
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := e.call(e.ctx, e.agent(i), protocol.MethodTasksClaim, map[string]any{"task_id": ids[0]})
			if err == nil {
				ok.Add(1)
				return
			}
			if c := p7Code(err); c != protocol.CodeTaskAlreadyClaimed && c != protocol.CodeNotFound {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("unexpected claim error: %v", err)
	}
	if ok.Load() != 1 {
		t.Fatalf("claims succeeded = %d, want 1", ok.Load())
	}

	// 50 个 next --wait：先全部挂起。
	type out struct {
		task string
		err  error
	}
	results := make(chan out, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			raw, err := e.call(e.ctx, e.agent(i), protocol.MethodTasksClaim, map[string]any{"next": true, "wait_s": 60})
			if err != nil {
				results <- out{err: err}
				return
			}
			var r protocol.TaskLeaseResult
			if err := json.Unmarshal(raw, &r); err != nil || r.Lease == "" || r.Cursor == 0 {
				results <- out{err: fmt.Errorf("bad result %s: %v", raw, err)}
				return
			}
			results <- out{task: r.Task.ID}
		}(i)
	}
	deadline := time.Now().Add(20 * time.Second)
	for core.WaiterCount(e.c.Waits) < n {
		if time.Now().After(deadline) {
			t.Fatalf("waiters = %d", core.WaiterCount(e.c.Waits))
		}
		time.Sleep(5 * time.Millisecond)
	}
	first := e.createPool(1)
	var got []out
	select {
	case o := <-results:
		got = append(got, o)
	case <-time.After(20 * time.Second):
		t.Fatal("nobody claimed the new item")
	}
	if got[0].err != nil || got[0].task != first[0] {
		t.Fatalf("first claim: %+v", got[0])
	}
	// 其余 49 个继续等待：不会再有人返回（既不重复领到，也不提前报 NO_TASK_AVAILABLE）。
	select {
	case o := <-results:
		t.Fatalf("second waiter returned: %+v", o)
	case <-time.After(500 * time.Millisecond):
	}
	for core.WaiterCount(e.c.Waits) < n-1 {
		if time.Now().After(deadline) {
			t.Fatalf("waiters after first = %d", core.WaiterCount(e.c.Waits))
		}
		time.Sleep(5 * time.Millisecond)
	}
	rest := e.createPool(n - 1)
	seen := map[string]bool{first[0]: true}
	for i := 0; i < n-1; i++ {
		select {
		case o := <-results:
			if o.err != nil {
				t.Fatalf("waiter error: %v", o.err)
			}
			if seen[o.task] {
				t.Fatalf("task %s claimed twice", o.task)
			}
			seen[o.task] = true
		case <-time.After(30 * time.Second):
			t.Fatalf("only %d of %d remaining waiters claimed", i, n-1)
		}
	}
	for _, id := range rest {
		if !seen[id] {
			t.Fatalf("task %s not claimed", id)
		}
	}
	if c := core.WaiterCount(e.c.Waits); c != 0 {
		t.Fatalf("waiters leaked: %d", c)
	}
}

// next --wait 的截止：没有可领事项时等到 wait_s 再返回 NO_TASK_AVAILABLE；wait_s=0 立即返回。
func TestE05_NextWaitDeadline(t *testing.T) {
	e := newP7(t, 1)
	start := time.Now()
	_, err := e.call(e.ctx, e.agent(0), protocol.MethodTasksClaim, map[string]any{"next": true})
	if p7Code(err) != protocol.CodeNoTaskAvailable || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("no wait: %v", err)
	}
	start = time.Now()
	_, err = e.call(e.ctx, e.agent(0), protocol.MethodTasksClaim, map[string]any{"next": true, "wait_s": 1})
	if p7Code(err) != protocol.CodeNoTaskAvailable || core.IsUncached(err) || time.Since(start) < 900*time.Millisecond {
		t.Fatalf("deadline: %v after %v", err, time.Since(start))
	}
	// 等待途中暂停：返回 SERVICE_PAUSED（可重试）。
	done := make(chan error, 1)
	go func() {
		_, err := e.call(e.ctx, e.agent(0), protocol.MethodTasksClaim, map[string]any{"next": true, "wait_s": 30})
		done <- err
	}()
	for core.WaiterCount(e.c.Waits) < 1 {
		time.Sleep(2 * time.Millisecond)
	}
	e.setSetting(protocol.SettingServiceAccepting, false)
	select {
	case err := <-done:
		if p7Code(err) != protocol.CodeServicePaused {
			t.Fatalf("paused: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pause did not end next --wait")
	}
	// 连接关闭（ctx 取消）时返回。
	e.setSetting(protocol.SettingServiceAccepting, true)
	ctx, cancel := context.WithCancel(e.ctx)
	go func() {
		_, err := e.call(ctx, e.agent(0), protocol.MethodTasksClaim, map[string]any{"next": true, "wait_s": 30})
		done <- err
	}()
	for core.WaiterCount(e.c.Waits) < 1 {
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel ignored")
	}
	if e.pres.waits.Load() != 0 {
		t.Fatal("presence wait not ended")
	}
}

// W-04：plan、progress 的步骤推进；--done；step 越界；重复报计划；超过 20 步。
func TestW04_PlanAndProgress(t *testing.T) {
	e := newP7(t, 1)
	a := e.agent(0)
	id := e.createPool(1)[0]
	cl := e.claim(0, id)
	lease := cl.Lease
	call := func(m protocol.Method, params map[string]any) (*protocol.TaskResult, error) {
		params["task_id"], params["lease"] = id, lease
		raw, err := e.call(e.ctx, a, m, params)
		if err != nil {
			return nil, err
		}
		return decodeInto[protocol.TaskResult](t, raw, nil), nil
	}
	statuses := func(r *protocol.TaskResult) string {
		var s []string
		for _, st := range r.Task.Plan {
			s = append(s, string(st.Status))
		}
		return strings.Join(s, ",")
	}
	r, err := call(protocol.MethodTasksPlan, map[string]any{"steps": []string{"读代码", "改代码", "跑测试"}})
	if err != nil || len(r.Task.Plan) != 3 || r.Task.Plan[0].Index != 0 || statuses(r) != "todo,todo,todo" || r.Cursor == 0 {
		t.Fatalf("plan: %+v %v", r, err)
	}
	// step 从 0 开始（AM-008）：step=1 → 第 0 步完成、第 1 步进行中。
	r, err = call(protocol.MethodTasksProgress, map[string]any{"step": 1, "text": "改到一半"})
	if err != nil || statuses(r) != "done,doing,todo" || r.Task.ProgressText != "改到一半" {
		t.Fatalf("progress: %+v %v", r, err)
	}
	// step 越界（计划只有 3 步）。
	_, err = call(protocol.MethodTasksProgress, map[string]any{"step": 3})
	if p7Code(err) != protocol.CodeBadRequest || p7Field(err) != "step" {
		t.Fatalf("step out of range: %v", err)
	}
	_, err = call(protocol.MethodTasksProgress, map[string]any{"step": -1})
	if p7Code(err) != protocol.CodeBadRequest || p7Field(err) != "step" {
		t.Fatalf("negative step: %v", err)
	}
	// --done。
	r, err = call(protocol.MethodTasksProgress, map[string]any{"done": true})
	if err != nil || statuses(r) != "done,done,done" {
		t.Fatalf("done: %+v %v", r, err)
	}
	// 重复报计划：整体替换，不再追加 task.plan_set。
	r, err = call(protocol.MethodTasksPlan, map[string]any{"steps": []string{"重写", "复查"}})
	if err != nil || statuses(r) != "todo,todo" {
		t.Fatalf("replan: %+v %v", r, err)
	}
	var planSet int
	_ = e.st.Read(e.ctx, func(tx store.ReadTx) error {
		seq, _ := protocol.ParseItemID(id)
		tl, err := tx.Timeline(seq)
		for _, ev := range tl {
			if ev.Type == protocol.TLTaskPlanSet {
				planSet++
			}
		}
		return err
	})
	if planSet != 1 {
		t.Fatalf("plan_set events = %d", planSet)
	}
	// 超过 20 步、0 步：第 5 级 BAD_REQUEST(field=steps)。
	many := make([]string, 21)
	for i := range many {
		many[i] = fmt.Sprintf("步骤 %d", i)
	}
	if _, err := call(protocol.MethodTasksPlan, map[string]any{"steps": many}); p7Code(err) != protocol.CodeBadRequest || p7Field(err) != "steps" {
		t.Fatalf("21 steps: %v", err)
	}
	if _, err := call(protocol.MethodTasksPlan, map[string]any{"steps": []string{}}); p7Code(err) != protocol.CodeBadRequest {
		t.Fatalf("0 steps: %v", err)
	}
	if r, err := call(protocol.MethodTasksPlan, map[string]any{"steps": many[:20]}); err != nil || len(r.Task.Plan) != 20 {
		t.Fatalf("20 steps: %v", err)
	}
	// 缺 lease → BAD_REQUEST(field=lease)；错的 lease → TASK_NOT_HELD。
	_, err = e.call(e.ctx, a, protocol.MethodTasksProgress, map[string]any{"task_id": id, "done": true})
	if p7Code(err) != protocol.CodeBadRequest || p7Field(err) != "lease" {
		t.Fatalf("no lease: %v", err)
	}
	_, err = e.call(e.ctx, a, protocol.MethodTasksProgress, map[string]any{"task_id": id, "lease": "x", "done": true})
	if p7Code(err) != protocol.CodeTaskNotHeld {
		t.Fatalf("bad lease: %v", err)
	}
	// 提问后（waiting_input）不能报进度：INVALID_STATE。
	if _, err := call(protocol.MethodTasksAsk, map[string]any{"question": "用哪个分支？"}); err != nil {
		t.Fatal(err)
	}
	if _, err := call(protocol.MethodTasksProgress, map[string]any{"text": "x"}); p7Code(err) != protocol.CodeInvalidState {
		t.Fatalf("progress in waiting_input: %v", err)
	}
	if r, err := call(protocol.MethodTasksUpdate, map[string]any{"title": "新标题"}); err != nil || r.Task.Title != "新标题" {
		t.Fatalf("update: %v", err)
	}
	if r, err := call(protocol.MethodTasksSubmit, map[string]any{"summary": "完成"}); err != nil || r.Task.State != protocol.StateAwaitingReview {
		t.Fatalf("submit: %v", err)
	}
	// 新领一件再释放。
	id2 := e.createPool(1)[0]
	cl2 := e.claim(0, id2)
	raw, err := e.call(e.ctx, a, protocol.MethodTasksRelease, map[string]any{"task_id": id2, "lease": cl2.Lease, "reason": "做不了"})
	if r := decodeInto[protocol.TaskResult](t, raw, err); r.Task.State != protocol.StatePending || r.Task.HeldByMe {
		t.Fatalf("release: %+v", r)
	}
}

// W-09：track 在规则关闭和开启时的行为；resume 注入字符时得到 BAD_REQUEST。
func TestW09_Track(t *testing.T) {
	e := newP7(t, 1)
	a := e.agent(0)
	e.setSetting(protocol.SettingRulesTrackAgentTasks, false)
	_, err := e.call(e.ctx, a, protocol.MethodTasksTrack, map[string]any{"title": "改登录页"})
	if p7Code(err) != protocol.CodeRuleDisabled {
		t.Fatalf("rule off: %v", err)
	}
	e.setSetting(protocol.SettingRulesTrackAgentTasks, true)
	raw, err := e.call(e.ctx, a, protocol.MethodTasksTrack, map[string]any{"title": "改登录页", "summary": "按设计稿",
		"resume": map[string]any{"template": "cindy", "session_id": "sess-1", "cwd": nil}})
	r := decodeInto[protocol.TaskLeaseResult](t, raw, err)
	if r.Lease == "" || r.Task.State != protocol.StateInProgress || !r.Task.HeldByMe || r.Task.Origin.Trust != protocol.TrustAgent || r.Cursor == 0 {
		t.Fatalf("track: %s", raw)
	}
	// 持有者带同一 lease 再 claim：原样返回（AM-002 P00-01）。
	raw, err = e.call(e.ctx, a, protocol.MethodTasksClaim, map[string]any{"task_id": r.Task.ID, "lease": r.Lease})
	if r2 := decodeInto[protocol.TaskLeaseResult](t, raw, err); r2.Lease != r.Lease || r2.Task.ID != r.Task.ID {
		t.Fatalf("reclaim: %s", raw)
	}
	for _, resume := range []map[string]any{
		{"template": "cindy", "session_id": "abc; rm -rf ~", "cwd": nil},
		{"template": "cindy", "session_id": "a\nb", "cwd": nil},
		{"template": "claude-code", "session_id": "s1", "cwd": "/tmp/\x1b[31m"},
		{"template": "bash", "session_id": "s1", "cwd": nil},
	} {
		_, err := e.call(e.ctx, a, protocol.MethodTasksTrack, map[string]any{"title": "x", "resume": resume})
		if p7Code(err) != protocol.CodeBadRequest || !strings.HasPrefix(p7Field(err), "resume") {
			t.Fatalf("resume %v: %v (field %q)", resume, err, p7Field(err))
		}
		_, err = e.call(e.ctx, a, protocol.MethodTasksClaim, map[string]any{"next": true, "resume": resume})
		if p7Code(err) != protocol.CodeBadRequest || !strings.HasPrefix(p7Field(err), "resume") {
			t.Fatalf("claim resume %v: %v (field %q)", resume, err, p7Field(err))
		}
	}
	// 暂停时 track 返回 SERVICE_PAUSED（先于 RULE_DISABLED，§5.10 第 8、9 级）。
	e.setSetting(protocol.SettingServiceAccepting, false)
	e.setSetting(protocol.SettingRulesTrackAgentTasks, false)
	if _, err := e.call(e.ctx, a, protocol.MethodTasksTrack, map[string]any{"title": "x"}); p7Code(err) != protocol.CodeServicePaused {
		t.Fatalf("paused: %v", err)
	}
}

// countingMutator 记录 Mutate 调用；replay=true 时模拟幂等重放（不执行业务，直接返回已存结果）。
type countingMutator struct {
	inner  core.Mutator
	calls  atomic.Int64
	replay bool
}

func (m *countingMutator) Mutate(ctx context.Context, p core.Principal, info *protocol.MethodInfo, rid string, raw json.RawMessage, fn core.MutationFunc) (json.RawMessage, error) {
	m.calls.Add(1)
	if m.replay {
		return json.RawMessage(`{"replayed":true}`), nil
	}
	return m.inner.Mutate(ctx, p, info, rid, raw, fn)
}

// 第 5 级参数校验在幂等重放（第 6 级）之前：参数错误不会走到 Mutator（§5.10、§18.2）。
func TestP07_ValidateBeforeReplay(t *testing.T) {
	e := newP7(t, 1)
	a := e.agent(0)
	m := &countingMutator{inner: e.c.Mutator, replay: true}
	e.c.Mutator = m
	bad := []struct {
		m      protocol.Method
		params map[string]any
		field  string
	}{
		{protocol.MethodTasksClaim, map[string]any{"request_id": "r1"}, "task_id"},
		{protocol.MethodTasksClaim, map[string]any{"request_id": "r1", "next": true, "task_id": "task_001"}, "task_id"},
		{protocol.MethodTasksClaim, map[string]any{"request_id": "r1", "next": true, "wait_s": 301}, "wait_s"},
		{protocol.MethodTasksClaim, map[string]any{"request_id": "r1", "task_id": "x7"}, "task_id"},
		{protocol.MethodTasksClaim, map[string]any{"request_id": "r1", "next": true, "takeover": true}, "takeover"},
		{protocol.MethodTasksPlan, map[string]any{"request_id": "r1", "task_id": "task_001", "steps": []string{"a"}}, "lease"},
		{protocol.MethodTasksProgress, map[string]any{"request_id": "r1", "task_id": "task_001", "lease": "l", "step": 20}, "step"},
		{protocol.MethodTasksUpdate, map[string]any{"request_id": "r1", "task_id": "task_001", "lease": "l"}, "title"},
		{protocol.MethodTasksAsk, map[string]any{"request_id": "r1", "task_id": "task_001", "lease": "l", "question": ""}, "question"},
		{protocol.MethodTasksSubmit, map[string]any{"request_id": "r1", "task_id": "task_001", "lease": "l", "summary": ""}, "summary"},
		{protocol.MethodTasksRelease, map[string]any{"request_id": "r1", "task_id": "task_001", "lease": "l", "reason": strings.Repeat("长", 201)}, "reason"},
		{protocol.MethodTasksTrack, map[string]any{"request_id": "r1", "title": ""}, "title"},
	}
	for _, b := range bad {
		_, err := e.call(e.ctx, a, b.m, b.params)
		if p7Code(err) != protocol.CodeBadRequest || p7Field(err) != b.field {
			t.Errorf("%s %v: %v (field %q)", b.m, b.params, err, p7Field(err))
		}
	}
	if m.calls.Load() != 0 {
		t.Fatalf("mutator called %d times before validation", m.calls.Load())
	}
	// 合法参数才进入 Mutator（这里模拟重放，直接返回已存结果）。
	raw, err := e.call(e.ctx, a, protocol.MethodTasksClaim, map[string]any{"request_id": "r1", "next": true})
	if err != nil || string(raw) != `{"replayed":true}` || m.calls.Load() != 1 {
		t.Fatalf("replay: %s %v", raw, err)
	}
	// 只读方法的校验。
	for _, b := range []struct {
		m      protocol.Method
		params map[string]any
		field  string
	}{
		{protocol.MethodTasksList, map[string]any{"scope": "everything"}, "scope"},
		{protocol.MethodTasksGet, map[string]any{"task_id": "abc"}, "task_id"},
		{protocol.MethodTasksWait, map[string]any{"task_id": "task_001"}, "lease"},
		{protocol.MethodTasksWait, map[string]any{"task_id": "task_001", "lease": "l"}, "after_cursor"}, // AM-012
		{protocol.MethodTasksWait, map[string]any{"timeout_s": 0}, "timeout_s"},
		{protocol.MethodTasksWait, map[string]any{"timeout_s": 301}, "timeout_s"},
	} {
		_, err := e.call(e.ctx, a, b.m, b.params)
		if p7Code(err) != protocol.CodeBadRequest || p7Field(err) != b.field {
			t.Errorf("%s %v: %v", b.m, b.params, err)
		}
	}
}

// tasks.list 的三种范围、tasks.get 的可见性、agents.heartbeat，以及 tasks.wait 经 handler 的返回。
func TestP07_ListGetHeartbeatWait(t *testing.T) {
	e := newP7(t, 2)
	a, b := e.agent(0), e.agent(1)
	ids := e.createPool(3)
	cl := e.claim(0, ids[1])
	list := func(p core.Principal, scope string) []string {
		t.Helper()
		params := map[string]any{}
		if scope != "" {
			params["scope"] = scope
		}
		raw, err := e.call(e.ctx, p, protocol.MethodTasksList, params)
		r := decodeInto[protocol.TasksListResult](t, raw, err)
		var out []string
		for _, tv := range r.Tasks {
			out = append(out, tv.ID)
		}
		return out
	}
	eq := func(got []string, want ...string) bool { return strings.Join(got, ",") == strings.Join(want, ",") }
	if got := list(a, ""); !eq(got, ids[0], ids[2]) {
		t.Fatalf("claimable default: %v", got)
	}
	if got := list(a, "claimable"); !eq(got, ids[0], ids[2]) {
		t.Fatalf("claimable: %v", got)
	}
	if got := list(a, "mine"); !eq(got, ids[1]) {
		t.Fatalf("mine: %v", got)
	}
	if got := list(a, "all"); !eq(got, ids[2], ids[1], ids[0]) {
		t.Fatalf("all: %v", got)
	}
	if got := list(b, "all"); !eq(got, ids[2], ids[0]) {
		t.Fatalf("b all: %v", got)
	}
	if got := list(b, "mine"); len(got) != 0 {
		t.Fatalf("b mine: %v", got)
	}
	// tasks.get：持有者可见；别人 NOT_FOUND；不存在 NOT_FOUND。
	raw, err := e.call(e.ctx, a, protocol.MethodTasksGet, map[string]any{"task_id": ids[1]})
	if g := decodeInto[protocol.TasksGetResult](t, raw, err); !g.Task.HeldByMe || g.Task.State != protocol.StateInProgress {
		t.Fatalf("get: %s", raw)
	}
	if _, err := e.call(e.ctx, b, protocol.MethodTasksGet, map[string]any{"task_id": ids[1]}); p7Code(err) != protocol.CodeNotFound {
		t.Fatalf("b get: %v", err)
	}
	if _, err := e.call(e.ctx, a, protocol.MethodTasksGet, map[string]any{"task_id": "task_999"}); p7Code(err) != protocol.CodeNotFound {
		t.Fatalf("missing: %v", err)
	}
	// heartbeat：只更新在线状态，返回服务时间，不推进 cursor。
	var before, after int64
	_ = e.st.Read(e.ctx, func(tx store.ReadTx) error { before = tx.Cursor(); return nil })
	raw, err = e.call(e.ctx, a, protocol.MethodAgentsHeartbeat, map[string]any{})
	hb := decodeInto[protocol.AgentsHeartbeatResult](t, raw, err)
	_ = e.st.Read(e.ctx, func(tx store.ReadTx) error { after = tx.Cursor(); return nil })
	if !hb.ServerTime.Equal(p7T0) || e.pres.touches.Load() != 1 || before != after {
		t.Fatalf("heartbeat: %s touches=%d cursor %d→%d", raw, e.pres.touches.Load(), before, after)
	}
	// tasks.wait 经 handler：可领 → claimable；带 task_id 超时 → timeout。
	raw, err = e.call(e.ctx, b, protocol.MethodTasksWait, map[string]any{"timeout_s": 1})
	if w := decodeInto[protocol.TasksWaitResult](t, raw, err); w.Reason != protocol.WaitClaimable || w.Task == nil || w.Task.ID != ids[0] {
		t.Fatalf("wait claimable: %s", raw)
	}
	raw, err = e.call(e.ctx, a, protocol.MethodTasksWait, map[string]any{"task_id": ids[1], "lease": cl.Lease, "after_cursor": cl.Cursor, "timeout_s": 1})
	if w := decodeInto[protocol.TasksWaitResult](t, raw, err); w.Reason != protocol.WaitTimeout || w.Task != nil {
		t.Fatalf("wait task: %s", raw)
	}
	if !strings.Contains(string(raw), `"task":null`) {
		t.Fatalf("timeout must carry task:null: %s", raw)
	}
	// 非智能体身份（防御）：FORBIDDEN。
	if _, err := e.call(e.ctx, core.Principal{Role: protocol.RoleUI}, protocol.MethodTasksList, map[string]any{}); p7Code(err) != protocol.CodeForbidden {
		t.Fatalf("ui list: %v", err)
	}
}

// 生产登记表覆盖 Owners 表里归 P07 的全部方法。
func TestP07_RegisteredOwners(t *testing.T) {
	for m, owner := range Owners {
		if !strings.HasPrefix(owner, "internal/rpc/handlers_tasks.go (P07)") {
			continue
		}
		if _, ok := Default.Lookup(m); !ok {
			t.Errorf("%s not registered", m)
		}
	}
}

// idemMutator 是 P08 的替身：在写事务里先按 (client, request_id) 查幂等记录（store 的 idempotency 表），命中则原样
// 返回已存结果或错误；Uncached 错误回滚且不记录；成功结果与不可重试的错误写入记录（§5.6、§18.2、AM-012）。
type idemMutator struct{ c *core.Core }

type replayed struct {
	raw json.RawMessage
	err error
}

func (r replayed) Error() string { return "replayed" }

func (m *idemMutator) Mutate(ctx context.Context, p core.Principal, info *protocol.MethodInfo, rid string, _ json.RawMessage, fn core.MutationFunc) (json.RawMessage, error) {
	var out json.RawMessage
	var cached *protocol.Error
	_, err := m.c.Store.Write(ctx, func(tx store.WriteTx) error {
		if rid != "" {
			rec, err := tx.Idempotency(p.IdemKey(), rid)
			if err == nil {
				if rec.IsError {
					var pe protocol.Error
					if err := json.Unmarshal(rec.Result, &pe); err != nil {
						return err
					}
					return replayed{err: &pe}
				}
				return replayed{raw: rec.Result}
			}
			if !errors.Is(err, store.ErrNotFound) {
				return err
			}
		}
		put := func(res json.RawMessage, isErr bool) error {
			if rid == "" {
				return nil
			}
			return tx.PutIdempotency(&store.IdempotencyRecord{ClientKey: p.IdemKey(), RequestID: rid, Method: info.Name,
				ParamsSHA256: "x", Result: res, IsError: isErr, CreatedAt: p7T0})
		}
		var res any
		ferr := tx.Savepoint(func(tx store.WriteTx) error {
			var err error
			res, err = fn(ctx, tx)
			return err
		})
		if ferr != nil {
			var pe *protocol.Error
			if core.IsUncached(ferr) || !errors.As(ferr, &pe) || pe.Code.Retryable() {
				return ferr // 回滚、不缓存
			}
			b, err := json.Marshal(pe)
			if err != nil {
				return err
			}
			if err := put(b, true); err != nil {
				return err
			}
			cached = pe // 业务写入已在保存点回滚，只提交幂等记录
			return nil
		}
		if cs, ok := res.(protocol.CursorSetter); ok {
			cs.SetCursor(tx.Cursor())
		}
		var err error
		if out, err = json.Marshal(res); err != nil {
			return err
		}
		return put(out, false)
	})
	if cached != nil {
		return nil, cached
	}
	var r replayed
	if errors.As(err, &r) {
		if r.err != nil {
			return nil, r.err
		}
		return r.raw, nil
	}
	return out, err
}

// AM-012：CLI 断线后用同一个 request_id 重发，原请求和重发同时在 next --wait。每次尝试单独 Mutate（写事务内先查记录），
// 所以随后出现可领事项时，最多领走一件，两个请求拿到同一件；后一个不必等到截止时间。
func TestE05_SameRequestIDNextWait(t *testing.T) {
	e := newP7(t, 1)
	e.c.Mutator = &idemMutator{c: e.c}
	a := e.agent(0)
	type out struct {
		task, lease string
		err         error
	}
	results := make(chan out, 2)
	for i := 0; i < 2; i++ {
		go func() {
			raw, err := e.call(e.ctx, a, protocol.MethodTasksClaim, map[string]any{"next": true, "wait_s": 30, "request_id": "op-1"})
			if err != nil {
				results <- out{err: err}
				return
			}
			var r protocol.TaskLeaseResult
			err = json.Unmarshal(raw, &r)
			results <- out{task: r.Task.ID, lease: r.Lease, err: err}
		}()
	}
	deadline := time.Now().Add(10 * time.Second)
	for core.WaiterCount(e.c.Waits) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("waiters = %d", core.WaiterCount(e.c.Waits))
		}
		time.Sleep(2 * time.Millisecond)
	}
	start := time.Now()
	ids := e.createPool(2)
	var got []out
	for i := 0; i < 2; i++ {
		select {
		case o := <-results:
			if o.err != nil {
				t.Fatalf("claim: %v", o.err)
			}
			got = append(got, o)
		case <-time.After(10 * time.Second):
			t.Fatal("waiter did not return")
		}
	}
	if got[0].task != got[1].task || got[0].task != ids[0] {
		t.Fatalf("results differ: %+v (items %v)", got, ids)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("resend returned only after %v", time.Since(start))
	}
	var held int
	_ = e.st.Read(e.ctx, func(tx store.ReadTx) error {
		items, err := tx.ListItems(store.ItemQuery{States: []protocol.State{protocol.StateInProgress}})
		held = len(items)
		return err
	})
	if held != 1 {
		t.Fatalf("in_progress items = %d, want 1", held)
	}
}

// 只出现一件可领事项：领到的那次写下幂等记录，另一个请求被唤醒后立即重放它，而不是等到 wait_s（AM-012）。
func TestE05_SameRequestIDOneItem(t *testing.T) {
	e := newP7(t, 1)
	e.c.Mutator = &idemMutator{c: e.c}
	a := e.agent(0)
	results := make(chan string, 2)
	for i := 0; i < 2; i++ {
		go func() {
			raw, err := e.call(e.ctx, a, protocol.MethodTasksClaim, map[string]any{"next": true, "wait_s": 60, "request_id": "op-9"})
			if err != nil {
				results <- "ERR " + err.Error()
				return
			}
			var r protocol.TaskLeaseResult
			_ = json.Unmarshal(raw, &r)
			results <- r.Task.ID
		}()
	}
	for core.WaiterCount(e.c.Waits) < 2 {
		time.Sleep(2 * time.Millisecond)
	}
	ids := e.createPool(1)
	for i := 0; i < 2; i++ {
		select {
		case got := <-results:
			if got != ids[0] {
				t.Fatalf("result %d = %q, want %s", i, got, ids[0])
			}
		case <-time.After(10 * time.Second):
			t.Fatal("second request kept waiting despite the idempotency record")
		}
	}
}

// 幂等重放出的最终 NO_TASK_AVAILABLE 原样返回，不再进入等待循环（§5.6）。
func TestE05_ReplayedNoTaskReturnsImmediately(t *testing.T) {
	e := newP7(t, 1)
	e.c.Mutator = &idemMutator{c: e.c}
	a := e.agent(0)
	params := map[string]any{"next": true, "wait_s": 1, "request_id": "op-2"}
	if _, err := e.call(e.ctx, a, protocol.MethodTasksClaim, params); p7Code(err) != protocol.CodeNoTaskAvailable {
		t.Fatalf("first: %v", err)
	}
	e.createPool(1) // 现在有可领事项，但重放必须返回已缓存的结果
	start := time.Now()
	_, err := e.call(e.ctx, a, protocol.MethodTasksClaim, params)
	if p7Code(err) != protocol.CodeNoTaskAvailable || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("replay: %v after %v", err, time.Since(start))
	}
}
