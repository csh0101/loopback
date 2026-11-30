package core

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

type waitOut struct {
	res *protocol.TasksWaitResult
	err error
}

func (e *p3Env) hub() *waitHub { return e.c.Waits.(*waitHub) }

// waitAsync 在后台发起 tasks.wait，并等到它登记为等待者（总数达到 want）后返回结果通道。
func (e *p3Env) waitAsync(who string, in *protocol.TasksWaitParams, want int) <-chan waitOut {
	e.t.Helper()
	p := e.agent(who)
	ch := make(chan waitOut, 1)
	go func() {
		r, err := e.c.Waits.Wait(context.Background(), p, in)
		ch <- waitOut{r, err}
	}()
	e.waitRegistered(want)
	return ch
}

func (e *p3Env) waitRegistered(want int) {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for e.hub().waiterCount() < want {
		if time.Now().After(deadline) {
			e.t.Fatalf("waiters = %d, want %d", e.hub().waiterCount(), want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func recv(t testing.TB, ch <-chan waitOut) waitOut {
	t.Helper()
	select {
	case o := <-ch:
		return o
	case <-time.After(5 * time.Second):
		t.Fatal("wait did not return")
		return waitOut{}
	}
}

func ip(n int) *int { return &n }

// taskWait 构造带 task_id 的 wait 参数。
func taskWait(seq int64, lease string, after *int64) *protocol.TasksWaitParams {
	s := id(seq)
	return &protocol.TasksWaitParams{TaskID: &s, Lease: &lease, AfterCursor: after, TimeoutS: ip(10)}
}

// now 返回当前的 event_cursor（只等此后的新事件）。
func (e *p3Env) now() *int64 {
	e.t.Helper()
	var c int64
	e.read(func(tx store.ReadTx) error { c = tx.Cursor(); return nil })
	return &c
}

func fieldOf(err error) string {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		if f, ok := pe.Details[protocol.DetailField].(string); ok {
			return f
		}
	}
	return ""
}

// cursorOf 在独立写事务里执行 fn，返回提交的 cursor。
func (e *p3Env) cursorOf(fn func(tx store.WriteTx) error) int64 {
	e.t.Helper()
	return e.write(fn).Cursor
}

// W-01：不带 task_id 的 wait：有可领事项时立即返回；新事项在“检查之后、登记之前”出现时也不会漏；超时返回 timeout。
func TestW01_ClaimableWait(t *testing.T) {
	e := newP3(t)
	p := e.agent("alpha")
	// 超时：没有可领事项。
	start := time.Now()
	r, err := e.c.Waits.Wait(e.ctx, p, &protocol.TasksWaitParams{TimeoutS: ip(1)})
	if err != nil || r.Task != nil || r.Reason != protocol.WaitTimeout || time.Since(start) < 900*time.Millisecond {
		t.Fatalf("timeout: %+v %v", r, err)
	}
	var cur int64
	e.read(func(tx store.ReadTx) error { cur = tx.Cursor(); return nil })
	if r.Cursor != cur {
		t.Fatalf("timeout cursor %d, want %d", r.Cursor, cur)
	}
	if e.hub().waiterCount() != 0 {
		t.Fatal("waiter leaked")
	}
	// 立即返回：已有可领事项，只通知不领取。
	seq := e.pushOwner(t)
	r, err = e.c.Waits.Wait(e.ctx, p, &protocol.TasksWaitParams{TimeoutS: ip(5)})
	if err != nil || r.Task == nil || r.Task.ID != id(seq) || r.Reason != protocol.WaitClaimable || r.Cursor == 0 {
		t.Fatalf("immediate: %+v %v", r, err)
	}
	if e.item(seq).State != protocol.StatePending {
		t.Fatal("wait must not claim")
	}
	// 挂起后被新事项唤醒。
	l := e.claim(seq, "alpha")
	ch := e.waitAsync("alpha", &protocol.TasksWaitParams{TimeoutS: ip(10)}, 1)
	seq2 := e.pushOwner(t)
	if o := recv(t, ch); o.err != nil || o.res.Task == nil || o.res.Task.ID != id(seq2) || o.res.Reason != protocol.WaitClaimable {
		t.Fatalf("woken: %+v %v", o.res, o.err)
	}
	// 返工：指派给 alpha 且 round>1 → rework，排在最前。
	_ = e.submit(seq, "alpha", l)
	_ = e.reject(seq, "再改")
	r, err = e.c.Waits.Wait(e.ctx, p, &protocol.TasksWaitParams{TimeoutS: ip(1)})
	if err != nil || r.Task == nil || r.Task.ID != id(seq) || r.Reason != protocol.WaitRework {
		t.Fatalf("rework: %+v %v", r, err)
	}
	// 其他智能体看同一件返工：不是它的，不可领。
	r, err = e.c.Waits.Wait(e.ctx, e.agent("beta"), &protocol.TasksWaitParams{TimeoutS: ip(1)})
	if err != nil || r.Task == nil || r.Task.ID != id(seq2) || r.Reason != protocol.WaitClaimable {
		t.Fatalf("beta: %+v %v", r, err)
	}
}

// W-01（注入调度点）：新事项恰好在“检查之后、登记之前”提交，wait 仍被唤醒，不会等到超时。
func TestW01_NoLostWakeupBetweenCheckAndRegister(t *testing.T) {
	e := newP3(t)
	h := e.hub()
	fired := false
	committed := make(chan int64, 1)
	h.afterCheck = func() {
		if fired {
			return
		}
		fired = true
		// 仍持有 waiters 锁：提交在后台进行，它的 OnCommit 会被挡在锁外直到登记完成。
		go func() { committed <- e.pushOwner(t) }()
		time.Sleep(150 * time.Millisecond)
	}
	start := time.Now()
	r, err := e.c.Waits.Wait(e.ctx, e.agent("alpha"), &protocol.TasksWaitParams{TimeoutS: ip(5)})
	seq := <-committed
	if err != nil || r.Task == nil || r.Task.ID != id(seq) || r.Reason != protocol.WaitClaimable {
		t.Fatalf("lost wakeup: %+v %v", r, err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("woken only after %v", time.Since(start))
	}
	// WaitClaimable 也一样（tasks.claim next --wait 使用）。
	fired = false
	_ = e.claim(seq, "alpha")
	if err := e.c.Waits.WaitClaimable(e.ctx, e.agent("alpha"), e.clk.Now().Add(5*time.Second)); err != nil {
		t.Fatalf("WaitClaimable: %v", err)
	}
	<-committed
	h.afterCheck = nil
	if err := e.c.Waits.WaitClaimable(e.ctx, e.agent("beta"), e.clk.Now().Add(time.Second)); err != nil {
		t.Fatalf("WaitClaimable with item: %v", err)
	}
	_, _, _ = e.claimOnce("beta", claimNext())
	if err := e.c.Waits.WaitClaimable(e.ctx, e.agent("beta"), e.clk.Now().Add(200*time.Millisecond)); !errors.Is(err, ErrWaitDeadline) {
		t.Fatalf("WaitClaimable deadline: %v", err)
	}
	if err := e.c.Waits.WaitClaimable(e.ctx, e.agent("beta"), e.clk.Now()); !errors.Is(err, ErrWaitDeadline) {
		t.Fatalf("WaitClaimable past deadline: %v", err)
	}
	// ctx 结束（连接关闭）时返回。
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan error, 1)
	go func() { done <- e.c.Waits.WaitClaimable(ctx, e.agent("beta"), e.clk.Now().Add(10*time.Second)) }()
	e.waitRegistered(1)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel ignored")
	}
}

// W-02：带 task_id 的 wait：回答先到、wait 后发时凭 after_cursor 立即返回 answered；其余原因各一例。
func TestW02_TaskWaitReasons(t *testing.T) {
	e := newP3(t)
	// answered：回答在 ask 返回之后、wait 发出之前就已到达。
	seq := e.pushOwner(t)
	l := e.claim(seq, "alpha")
	askCur := e.cursorOf(func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Ask(e.ctx, tx, e.agent("alpha"), &protocol.TasksAskParams{TaskID: id(seq), Lease: l, Question: "哪个分支？"})
		return err
	})
	if err := e.answer(seq); err != nil {
		t.Fatal(err)
	}
	r, err := e.c.Waits.Wait(e.ctx, e.agent("alpha"), taskWait(seq, l, &askCur))
	if err != nil || r.Reason != protocol.WaitAnswered || r.Task == nil || r.Task.ID != id(seq) || r.Cursor <= askCur {
		t.Fatalf("answered: %+v %v", r, err)
	}
	ansCur := r.Cursor
	// 凭返回的 cursor 再等：没有新事件 → 超时。
	in := taskWait(seq, l, &ansCur)
	in.TimeoutS = ip(1)
	if r, err := e.c.Waits.Wait(e.ctx, e.agent("alpha"), in); err != nil || r.Reason != protocol.WaitTimeout || r.Task != nil {
		t.Fatalf("after answered: %+v %v", r, err)
	}
	// 带 task_id 时 after_cursor 必填（AM-012）。
	_, err = e.c.Waits.Wait(e.ctx, e.agent("alpha"), taskWait(seq, l, nil))
	if codeOf(err) != protocol.CodeBadRequest || fieldOf(err) != "after_cursor" {
		t.Fatalf("no cursor: %v", err)
	}

	// rejected：用以 submitted 结束的租约等验收结果。
	if err := e.submit(seq, "alpha", l); err != nil {
		t.Fatal(err)
	}
	ch := e.waitAsync("alpha", taskWait(seq, l, e.now()), 1)
	if err := e.reject(seq, "再改"); err != nil {
		t.Fatal(err)
	}
	if o := recv(t, ch); o.err != nil || o.res.Reason != protocol.WaitRejected {
		t.Fatalf("rejected: %+v %v", o.res, o.err)
	}

	// accepted。
	l = e.claim(seq, "alpha")
	_ = e.submit(seq, "alpha", l)
	ch = e.waitAsync("alpha", taskWait(seq, l, e.now()), 1)
	if err := e.uiAct(seq, e.c.Transitions.Accept); err != nil {
		t.Fatal(err)
	}
	if o := recv(t, ch); o.err != nil || o.res.Reason != protocol.WaitAccepted || o.res.Task.State != protocol.StateDone {
		t.Fatalf("accepted: %+v %v", o.res, o.err)
	}

	// user_released。
	s2 := e.pushOwner(t)
	l2 := e.claim(s2, "beta")
	ch = e.waitAsync("beta", taskWait(s2, l2, e.now()), 1)
	if err := e.uiAct(s2, e.c.Transitions.UserRelease); err != nil {
		t.Fatal(err)
	}
	if o := recv(t, ch); o.err != nil || o.res.Reason != protocol.WaitUserReleased {
		t.Fatalf("user_released: %+v %v", o.res, o.err)
	}
	// 收回之后，旧租约再等 → TASK_NOT_HELD（reason=user_released）。
	_, err = e.c.Waits.Wait(e.ctx, e.agent("beta"), taskWait(s2, l2, e.now()))
	if codeOf(err) != protocol.CodeTaskNotHeld || reasonOf(err) != string(protocol.LeaseUserReleased) {
		t.Fatalf("after release: %v", err)
	}

	// dismissed。
	l2 = e.claim(s2, "beta")
	ch = e.waitAsync("beta", taskWait(s2, l2, e.now()), 1)
	if err := e.uiAct(s2, e.c.Transitions.Dismiss); err != nil {
		t.Fatal(err)
	}
	if o := recv(t, ch); o.err != nil || o.res.Reason != protocol.WaitDismissed {
		t.Fatalf("dismissed: %+v %v", o.res, o.err)
	}

	// taken_over：原会话在等，同名的新会话接手。
	s3 := e.pushOwner(t)
	l3 := e.claim(s3, "gamma")
	ch = e.waitAsync("gamma", taskWait(s3, l3, e.now()), 1)
	if _, err := e.takeover(s3, "gamma"); err != nil {
		t.Fatal(err)
	}
	if o := recv(t, ch); o.err != nil || o.res.Reason != protocol.WaitTakenOver {
		t.Fatalf("taken_over: %+v %v", o.res, o.err)
	}

	// restored：撤销（P08）以 restored 唤醒原智能体；这里直接写 agent_event 作为 P08 的替身。
	s4 := e.pushOwner(t)
	l4 := e.claim(s4, "alpha")
	ch = e.waitAsync("alpha", taskWait(s4, l4, e.now()), 1)
	restoredCur := e.cursorOf(func(tx store.WriteTx) error {
		return tx.AppendAgentEvent(&store.AgentEvent{ItemSeq: s4, ClientID: e.ids["alpha"], Reason: protocol.WaitRestored, At: e.clk.Now()})
	})
	if o := recv(t, ch); o.err != nil || o.res.Reason != protocol.WaitRestored || o.res.Cursor != restoredCur {
		t.Fatalf("restored: %+v %v", o.res, o.err)
	}
	// 别的智能体、别的事项的事件不会唤醒它。
	ch = e.waitAsync("alpha", taskWait(s4, l4, &restoredCur), 1)
	e.write(func(tx store.WriteTx) error {
		if err := tx.AppendAgentEvent(&store.AgentEvent{ItemSeq: s4, ClientID: e.ids["beta"], Reason: protocol.WaitAnswered, At: e.clk.Now()}); err != nil {
			return err
		}
		return tx.AppendAgentEvent(&store.AgentEvent{ItemSeq: s3, ClientID: e.ids["alpha"], Reason: protocol.WaitAnswered, At: e.clk.Now()})
	})
	select {
	case o := <-ch:
		t.Fatalf("woken by unrelated event: %+v %v", o.res, o.err)
	case <-time.After(300 * time.Millisecond):
	}
	// client_removed。
	if err := e.try(func(tx store.WriteTx) error { return e.c.Transitions.RemoveHolder(e.ctx, tx, e.ids["alpha"]) }); err != nil {
		t.Fatal(err)
	}
	if o := recv(t, ch); o.err != nil || o.res.Reason != protocol.WaitClientRemoved {
		t.Fatalf("client_removed: %+v %v", o.res, o.err)
	}

	// 参数与持有错误：缺 lease → BAD_REQUEST；陌生 lease → 看不到 NOT_FOUND 或 TASK_NOT_HELD。
	s5 := e.pushOwner(t)
	l5 := e.claim(s5, "beta")
	in = taskWait(s5, l5, e.now())
	in.Lease = nil
	_, err = e.c.Waits.Wait(e.ctx, e.agent("beta"), in)
	wantCode(t, err, protocol.CodeBadRequest)
	_, err = e.c.Waits.Wait(e.ctx, e.agent("beta"), taskWait(s5, "bogus", e.now()))
	if codeOf(err) != protocol.CodeTaskNotHeld || reasonOf(err) != string(protocol.LeaseUnknown) {
		t.Fatalf("bogus lease: %v", err)
	}
	_, err = e.c.Waits.Wait(e.ctx, e.agent("gamma"), taskWait(s5, "bogus", e.now()))
	wantCode(t, err, protocol.CodeNotFound)
	if e.hub().waiterCount() != 0 {
		t.Fatalf("waiters leaked: %d", e.hub().waiterCount())
	}
}

// W-03：服务暂停时，不带 task_id 的 wait 立即返回 SERVICE_PAUSED；带 task_id 的 wait 和在途的 submit 照常。
func TestW03_PauseSemantics(t *testing.T) {
	e := newP3(t)
	seq := e.pushOwner(t)
	l := e.claim(seq, "alpha")
	// 等待途中暂停：不带 task_id 的 wait 返回 SERVICE_PAUSED。
	ch := e.waitAsync("beta", &protocol.TasksWaitParams{TimeoutS: ip(10)}, 1)
	chTask := e.waitAsync("alpha", taskWait(seq, l, e.now()), 2)
	e.setSetting(protocol.SettingServiceAccepting, false)
	if o := recv(t, ch); codeOf(o.err) != protocol.CodeServicePaused {
		t.Fatalf("paused while waiting: %+v %v", o.res, o.err)
	}
	// 已暂停时立即返回。
	_, err := e.c.Waits.Wait(e.ctx, e.agent("beta"), &protocol.TasksWaitParams{TimeoutS: ip(10)})
	wantCode(t, err, protocol.CodeServicePaused)
	// 暂停时 WaitClaimable 立即返回，由随后的领取报告 SERVICE_PAUSED。
	if err := e.c.Waits.WaitClaimable(e.ctx, e.agent("beta"), e.clk.Now().Add(10*time.Second)); err != nil {
		t.Fatalf("WaitClaimable paused: %v", err)
	}
	if _, _, err := e.claimOnce("beta", claimNext()); codeOf(err) != protocol.CodeServicePaused {
		t.Fatalf("claim paused: %v", err)
	}
	// 带 task_id 的 wait 仍在等，在途的 ask/answer、submit 照常。
	select {
	case o := <-chTask:
		t.Fatalf("task wait ended by pause: %+v %v", o.res, o.err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := e.ask(seq, "alpha", l); err != nil {
		t.Fatalf("ask paused: %v", err)
	}
	if err := e.answer(seq); err != nil {
		t.Fatal(err)
	}
	if o := recv(t, chTask); o.err != nil || o.res.Reason != protocol.WaitAnswered {
		t.Fatalf("task wait paused: %+v %v", o.res, o.err)
	}
	if err := e.submit(seq, "alpha", l); err != nil {
		t.Fatalf("submit paused: %v", err)
	}
	r, err := e.c.Waits.Wait(e.ctx, e.agent("alpha"), &protocol.TasksWaitParams{TaskID: sp(id(seq)), Lease: &l, AfterCursor: e.now(), TimeoutS: ip(1)})
	if err != nil || r.Reason != protocol.WaitTimeout {
		t.Fatalf("task wait (submitted lease) paused: %+v %v", r, err)
	}
	// 恢复后又能等到可领事项。
	e.setSetting(protocol.SettingServiceAccepting, true)
	s2 := e.pushOwner(t)
	r, err = e.c.Waits.Wait(e.ctx, e.agent("beta"), &protocol.TasksWaitParams{TimeoutS: ip(1)})
	if err != nil || r.Task == nil || r.Task.ID != id(s2) {
		t.Fatalf("resumed: %+v %v", r, err)
	}
}

// 参数校验（§5.10 第 5 级）。
func TestW_ValidateWait(t *testing.T) {
	bad := []*protocol.TasksWaitParams{
		{TaskID: sp("task_x"), Lease: sp("l")},
		{TaskID: sp("task_001")},
		{TaskID: sp("task_001"), Lease: sp(""), AfterCursor: i64(0)},
		{TaskID: sp("task_001"), Lease: sp("l")}, // AM-012：after_cursor 必填
		{AfterCursor: i64(-1)},
		{TimeoutS: ip(0)},
		{TimeoutS: ip(301)},
	}
	for i, in := range bad {
		if err := ValidateWait(in); codeOf(err) != protocol.CodeBadRequest {
			t.Errorf("case %d: %v", i, err)
		}
	}
	if err := ValidateWait(&protocol.TasksWaitParams{TaskID: sp("7"), Lease: sp("l"), AfterCursor: i64(0), TimeoutS: ip(300)}); err != nil {
		t.Fatal(err)
	}
}

// 带 task_id 的等待途中客户端被拒绝或移除：结束等待并返回 UNAUTHENTICATED（§16 F20、AM-006 P02-3）。
func TestW02_ClientRemovedDuringTaskWait(t *testing.T) {
	e := newP3(t)
	seq := e.pushOwner(t)
	l := e.claim(seq, "alpha")
	if err := e.submit(seq, "alpha", l); err != nil {
		t.Fatal(err)
	}
	ch := e.waitAsync("alpha", taskWait(seq, l, e.now()), 1)
	e.write(func(tx store.WriteTx) error {
		cl, _ := tx.Client(e.ids["alpha"])
		cl.State = protocol.ClientRejected
		return tx.UpdateClient(cl)
	})
	if o := recv(t, ch); codeOf(o.err) != protocol.CodeUnauthenticated {
		t.Fatalf("rejected during wait: %+v %v", o.res, o.err)
	}
}

// A retry can finish with only a cached error in its commit. No task changed.
func TestW01_IdempotencyOnlyCommit(t *testing.T) {
	e := newP3(t)
	p := e.agent("alpha")
	ret := make(chan error, 1)
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	go func() {
		ret <- WaitClaimableFor(ctx, e.c.Waits, p, "same", time.Now().Add(time.Minute))
	}()
	e.waitRegistered(1)
	e.write(func(tx store.WriteTx) error {
		return tx.PutIdempotency(&store.IdempotencyRecord{ClientKey: p.IdemKey(), RequestID: "same",
			Method: protocol.MethodTasksClaim, IsError: true, CreatedAt: e.clk.Now()})
	})
	select {
	case err := <-ret:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cached outcome did not wake the blocked retry")
	}
}

func TestW02_ReissuedCredentials(t *testing.T) {
	e := newP3(t)
	ch := e.waitAsync("alpha", &protocol.TasksWaitParams{TimeoutS: ip(10)}, 1)
	e.write(func(tx store.WriteTx) error {
		cl, err := tx.Client(e.ids["alpha"])
		if err != nil {
			return err
		}
		cl.CredentialGen++
		return tx.UpdateClient(cl)
	})
	wantCode(t, recv(t, ch).err, protocol.CodeUnauthenticated)
}

func TestW02_TimeoutCursorIncludesConcurrentAnswer(t *testing.T) {
	e := newP3(t)
	seq := e.pushOwner(t)
	lease := e.claim(seq, "alpha")
	if err := e.ask(seq, "alpha", lease); err != nil {
		t.Fatal(err)
	}
	in := taskWait(seq, lease, e.now())
	in.TimeoutS = ip(1)
	ch := e.waitAsync("alpha", in, 1)
	// Simulate the timer winning the select before the commit signal arrives.
	e.st.SetAfterCommit(nil)
	if err := e.answer(seq); err != nil {
		t.Fatal(err)
	}
	if out := recv(t, ch); out.err != nil || out.res.Reason != protocol.WaitAnswered {
		t.Fatalf("timeout cursor skipped the answer: %+v, %v", out.res, out.err)
	}
}

func TestW02_TaskBecomesPrivateBeforeDelivery(t *testing.T) {
	e := newP3(t)
	seq := e.pushOwner(t)
	lease := e.claim(seq, "alpha")
	ch := e.waitAsync("alpha", taskWait(seq, lease, e.now()), 1)
	// Deliver the release signal after the user has already made the item private.
	var deferredCommit store.Commit
	e.st.SetAfterCommit(func(c store.Commit) {
		if len(c.Changes.AgentEvents) > 0 {
			deferredCommit = c
		}
	})
	if err := e.uiAct(seq, e.c.Transitions.UserRelease); err != nil {
		t.Fatal(err)
	}
	if err := e.uiAct(seq, e.c.Transitions.TakeOver); err != nil {
		t.Fatal(err)
	}
	e.hub().OnCommit(deferredCommit)
	wantCode(t, recv(t, ch).err, protocol.CodeNotFound)
}
