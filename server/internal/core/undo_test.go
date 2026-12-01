package core

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// ---- 撤销测试工具（环境见 idempotency_test.go） ----

// act 模拟 P13 的 handler：同一事务里先快照、再执行动作、最后登记撤销记录并返回 token。
func (e *p8Env) act(seq int64, action UndoAction, run func(tx store.WriteTx) error) string {
	e.t.Helper()
	var token string
	e.write(func(tx store.WriteTx) error {
		d, err := e.c.Undo.Snapshot(e.ctx, tx, action, seq)
		if err != nil {
			return err
		}
		if err := run(tx); err != nil {
			return err
		}
		token, err = e.c.Undo.Record(e.ctx, tx, d)
		return err
	})
	if token == "" {
		e.t.Fatal("可撤销动作没有返回 undo_token")
	}
	return token
}

func (e *p8Env) undo(token string) error {
	return e.try(func(tx store.WriteTx) error { return e.c.Undo.Apply(e.ctx, tx, e.ui(), token) })
}

func (e *p8Env) routes() []protocol.Route {
	e.t.Helper()
	var rs []protocol.Route
	e.read(func(tx store.ReadTx) error { var err error; rs, err = tx.Routes(); return err })
	return rs
}

func (e *p8Env) accepting() bool {
	e.t.Helper()
	var v bool
	e.read(func(tx store.ReadTx) error {
		var err error
		v, err = Accepting(tx)
		return err
	})
	return v
}

// fingerprint 是事项的快照指纹，忽略 version 与 updated_at（撤销只改这两个字段的时序）。
func p8fingerprint(it *store.Item) string {
	cp := *it
	cp.Version, cp.UpdatedAt = 0, time.Time{}
	b, err := json.Marshal(&cp)
	if err != nil {
		return ""
	}
	return string(b)
}

func (e *p8Env) hasRestoredEvent(seq int64, clientID string) bool {
	for _, ev := range e.agentEvents(seq, clientID) {
		if ev.Reason == protocol.WaitRestored {
			return true
		}
	}
	return false
}

// undoAssertRestored 检查撤销后：字段回到动作前、时间线删除了该动作的事件、version 为动作后加 1。
func undoAssertRestored(t *testing.T, e *p8Env, seq int64, before *store.Item, versionAfter int64, timelineBefore int) *store.Item {
	t.Helper()
	after := e.item(seq)
	if p8fingerprint(before) != p8fingerprint(after) {
		t.Fatalf("撤销后事项没有恢复：\nbefore=%s\nafter =%s", p8fingerprint(before), p8fingerprint(after))
	}
	if after.Version != versionAfter+1 {
		t.Fatalf("撤销后 version = %d，want %d（动作后 %d + 1）", after.Version, versionAfter+1, versionAfter)
	}
	if n := len(e.timeline(seq)); n != timelineBefore {
		t.Fatalf("撤销后时间线 %d 条，want %d 条（删除了动作追加的事件）", n, timelineBefore)
	}
	return after
}

// ---- U-01：每个可撤销动作撤销后恢复原样 ----

func TestU01_UndoAssign(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToPool)
	before := e.item(seq)
	tlBefore := len(e.timeline(seq))
	v := before.Version

	token := e.act(seq, UndoAssign, func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Assign(e.ctx, tx, e.ui(), &protocol.ItemsAssignParams{
			ItemID: p8id(seq), ClientID: protocol.Some(e.ids["alpha"]), ExpectedVersion: p8i64(v)})
		return err
	})
	afterAct := e.item(seq)
	if afterAct.AssigneeClientID == nil || *afterAct.AssigneeClientID != e.ids["alpha"] {
		t.Fatalf("指派没有生效：%+v", afterAct.AssigneeClientID)
	}
	if err := e.undo(token); err != nil {
		t.Fatalf("撤销指派：%v", err)
	}
	after := undoAssertRestored(t, e, seq, before, afterAct.Version, tlBefore)
	if after.AssigneeClientID != nil {
		t.Fatalf("撤销后仍有指派：%q", *after.AssigneeClientID)
	}
}

func TestU01_UndoTakeOver(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToPool)
	before := e.item(seq)
	tlBefore := len(e.timeline(seq))

	token := e.act(seq, UndoTakeOver, func(tx store.WriteTx) error {
		_, err := e.c.Transitions.TakeOver(e.ctx, tx, e.ui(), &protocol.ItemActionParams{
			ItemID: p8id(seq), ExpectedVersion: p8i64(before.Version)})
		return err
	})
	afterAct := e.item(seq)
	if afterAct.State != protocol.StateTodo || afterAct.Kind != protocol.KindSelf {
		t.Fatalf("「我自己处理」没有生效：state=%s kind=%s", afterAct.State, afterAct.Kind)
	}
	if err := e.undo(token); err != nil {
		t.Fatalf("撤销「我自己处理」：%v", err)
	}
	after := undoAssertRestored(t, e, seq, before, afterAct.Version, tlBefore)
	if after.State != protocol.StatePending || after.Kind != protocol.KindTask {
		t.Fatalf("撤销后 state=%s kind=%s，want pending/task", after.State, after.Kind)
	}
}

func TestU01_UndoDismissRestoresLease(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToPool)
	lease := e.claim(seq, "alpha")
	art := e.addArtifact(seq, e.ids["alpha"])
	before := e.item(seq)
	tlBefore := len(e.timeline(seq))
	if before.LeaseHash == nil || HashSecret(lease) != *before.LeaseHash {
		t.Fatalf("领取后没有有效租约：%+v", before.LeaseHash)
	}

	token := e.act(seq, UndoDismiss, func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Dismiss(e.ctx, tx, e.ui(), &protocol.ItemActionParams{
			ItemID: p8id(seq), ExpectedVersion: p8i64(before.Version)})
		return err
	})
	afterAct := e.item(seq)
	if afterAct.State != protocol.StateDone {
		t.Fatalf("「不需要处理」没有生效：%s", afterAct.State)
	}
	if e.activeLease(seq) != nil {
		t.Fatal("「不需要处理」后租约仍然有效")
	}
	if art2 := e.artifact(art); art2.State != store.ArtifactOrphaned {
		t.Fatalf("成果状态 = %s，want orphaned", art2.State)
	}

	if err := e.undo(token); err != nil {
		t.Fatalf("撤销「不需要处理」：%v", err)
	}
	after := undoAssertRestored(t, e, seq, before, afterAct.Version, tlBefore)
	if after.State != protocol.StateInProgress || after.HolderClientID == nil || *after.HolderClientID != e.ids["alpha"] {
		t.Fatalf("撤销后 state=%s holder=%v，want in_progress/alpha", after.State, after.HolderClientID)
	}
	if act := e.activeLease(seq); act == nil || after.LeaseHash == nil || act.LeaseHash != *after.LeaseHash {
		t.Fatalf("撤销后租约没有恢复有效：%+v", act)
	}
	if art2 := e.artifact(art); art2.State != store.ArtifactCommitted || art2.OrphanedAt != nil {
		t.Fatalf("撤销后成果状态 = %s，want committed", art2.State)
	}
	if !e.hasRestoredEvent(seq, e.ids["alpha"]) {
		t.Fatal("撤销后没有以 restored 唤醒原智能体")
	}
}

func TestU01_UndoUserRelease(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToPool)
	e.claim(seq, "alpha")
	art := e.addArtifact(seq, e.ids["alpha"])
	before := e.item(seq)
	tlBefore := len(e.timeline(seq))

	token := e.act(seq, UndoUserRelease, func(tx store.WriteTx) error {
		_, err := e.c.Transitions.UserRelease(e.ctx, tx, e.ui(), &protocol.ItemActionParams{
			ItemID: p8id(seq), ExpectedVersion: p8i64(before.Version)})
		return err
	})
	afterAct := e.item(seq)
	if afterAct.State != protocol.StatePending || afterAct.HolderClientID != nil || afterAct.ExecutorClientID != nil {
		t.Fatalf("收回没有生效：state=%s", afterAct.State)
	}
	if art2 := e.artifact(art); art2.State != store.ArtifactOrphaned {
		t.Fatalf("收回后成果状态 = %s，want orphaned", art2.State)
	}

	if err := e.undo(token); err != nil {
		t.Fatalf("撤销收回：%v", err)
	}
	after := undoAssertRestored(t, e, seq, before, afterAct.Version, tlBefore)
	if after.State != protocol.StateInProgress || after.ExecutorClientID == nil {
		t.Fatalf("撤销后 state=%s，want in_progress 且 executor 恢复", after.State)
	}
	if e.activeLease(seq) == nil {
		t.Fatal("撤销收回后租约没有恢复有效")
	}
	if art2 := e.artifact(art); art2.State != store.ArtifactCommitted {
		t.Fatalf("撤销收回后成果状态 = %s，want committed", art2.State)
	}
	if !e.hasRestoredEvent(seq, e.ids["alpha"]) {
		t.Fatal("撤销收回后没有以 restored 唤醒原智能体")
	}
}

func TestU01_UndoAccept(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToSelf)
	before := e.item(seq)
	tlBefore := len(e.timeline(seq))

	token := e.act(seq, UndoAccept, func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Accept(e.ctx, tx, e.ui(), &protocol.ItemActionParams{
			ItemID: p8id(seq), ExpectedVersion: p8i64(before.Version)})
		return err
	})
	afterAct := e.item(seq)
	if afterAct.State != protocol.StateDone || afterAct.CloseReason == nil {
		t.Fatalf("标记完成没有生效：%s", afterAct.State)
	}
	if err := e.undo(token); err != nil {
		t.Fatalf("撤销完成：%v", err)
	}
	after := undoAssertRestored(t, e, seq, before, afterAct.Version, tlBefore)
	if after.State != protocol.StateTodo || after.CloseReason != nil || after.ClosedAt != nil {
		t.Fatalf("撤销后 state=%s close_reason=%v", after.State, after.CloseReason)
	}
}

func TestU01_UndoReject(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToPool)
	lease := e.claim(seq, "alpha")
	e.submit(seq, "alpha", lease)
	before := e.item(seq)
	if before.State != protocol.StateAwaitingReview || before.Round != 1 {
		t.Fatalf("提交后 state=%s round=%d", before.State, before.Round)
	}
	tlBefore := len(e.timeline(seq))

	token := e.act(seq, UndoReject, func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Reject(e.ctx, tx, e.ui(), &protocol.ItemsRejectParams{
			ItemID: p8id(seq), Feedback: "再改改", ExpectedVersion: p8i64(before.Version)})
		return err
	})
	afterAct := e.item(seq)
	if afterAct.State != protocol.StatePending || afterAct.Round != 2 {
		t.Fatalf("打回没有生效：state=%s round=%d", afterAct.State, afterAct.Round)
	}
	if err := e.undo(token); err != nil {
		t.Fatalf("撤销打回：%v", err)
	}
	after := undoAssertRestored(t, e, seq, before, afterAct.Version, tlBefore)
	if after.State != protocol.StateAwaitingReview || after.Round != 1 || after.ReworkFeedback != nil {
		t.Fatalf("撤销后 state=%s round=%d feedback=%v", after.State, after.Round, after.ReworkFeedback)
	}
	if !e.hasRestoredEvent(seq, e.ids["alpha"]) {
		t.Fatal("撤销打回后没有以 restored 唤醒执行者")
	}
}

func TestU01_UndoSnooze(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToSelf)
	before := e.item(seq)
	tlBefore := len(e.timeline(seq))

	token := e.act(seq, UndoSnooze, func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Snooze(e.ctx, tx, e.ui(), &protocol.ItemsSnoozeParams{
			ItemID: p8id(seq), Option: protocol.Snooze10m, ExpectedVersion: p8i64(before.Version)})
		return err
	})
	afterAct := e.item(seq)
	if afterAct.State != protocol.StateSnoozed || afterAct.Snooze == nil {
		t.Fatalf("搁置没有生效：%s", afterAct.State)
	}
	if err := e.undo(token); err != nil {
		t.Fatalf("撤销搁置：%v", err)
	}
	after := undoAssertRestored(t, e, seq, before, afterAct.Version, tlBefore)
	if after.State != protocol.StateTodo || after.Snooze != nil {
		t.Fatalf("撤销后 state=%s snooze=%+v", after.State, after.Snooze)
	}
}

func TestU01_UndoWake(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToSelf)
	e.write(func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Snooze(e.ctx, tx, e.ui(), &protocol.ItemsSnoozeParams{
			ItemID: p8id(seq), Option: protocol.Snooze1h, ExpectedVersion: p8i64(e.item(seq).Version)})
		return err
	})
	before := e.item(seq) // snoozed
	tlBefore := len(e.timeline(seq))

	token := e.act(seq, UndoWake, func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Wake(e.ctx, tx, e.ui(), &protocol.ItemActionParams{
			ItemID: p8id(seq), ExpectedVersion: p8i64(before.Version)})
		return err
	})
	afterAct := e.item(seq)
	if afterAct.State != protocol.StateTodo {
		t.Fatalf("唤醒没有生效：%s", afterAct.State)
	}
	if err := e.undo(token); err != nil {
		t.Fatalf("撤销唤醒：%v", err)
	}
	after := undoAssertRestored(t, e, seq, before, afterAct.Version, tlBefore)
	if after.State != protocol.StateSnoozed || after.Snooze == nil || after.Snooze.ResumeState != protocol.StateTodo {
		t.Fatalf("撤销后 state=%s snooze=%+v，want snoozed(resume=todo)", after.State, after.Snooze)
	}
}

func TestU01_UndoWakeWaitingOn(t *testing.T) {
	e := newP8(t)
	seq := e.pushWait()
	before := e.item(seq)
	if before.State != protocol.StateWaitingOn {
		t.Fatalf("T25 后 state=%s", before.State)
	}
	tlBefore := len(e.timeline(seq))

	token := e.act(seq, UndoWake, func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Wake(e.ctx, tx, e.ui(), &protocol.ItemActionParams{
			ItemID: p8id(seq), ExpectedVersion: p8i64(before.Version)})
		return err
	})
	afterAct := e.item(seq)
	if afterAct.State != protocol.StateTodo || afterAct.Kind != protocol.KindSelf {
		t.Fatalf("唤醒没有生效：state=%s kind=%s", afterAct.State, afterAct.Kind)
	}
	if err := e.undo(token); err != nil {
		t.Fatalf("撤销唤醒：%v", err)
	}
	after := undoAssertRestored(t, e, seq, before, afterAct.Version, tlBefore)
	if after.State != protocol.StateWaitingOn || after.WaitOnLabel == nil || *after.WaitOnLabel != "老王" {
		t.Fatalf("撤销后 state=%s wait_on=%v，want waiting_on/老王", after.State, after.WaitOnLabel)
	}
}

// ---- U-02：动作之后有其他变化 → UNDO_CONFLICT ----

func TestU02_UndoConflict(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToSelf)
	token := e.act(seq, UndoSnooze, func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Snooze(e.ctx, tx, e.ui(), &protocol.ItemsSnoozeParams{
			ItemID: p8id(seq), Option: protocol.Snooze10m, ExpectedVersion: p8i64(e.item(seq).Version)})
		return err
	})
	// 动作之后又唤醒：version 变了。
	e.write(func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Wake(e.ctx, tx, e.ui(), &protocol.ItemActionParams{
			ItemID: p8id(seq), ExpectedVersion: p8i64(e.item(seq).Version)})
		return err
	})
	beforeUndo := e.item(seq)
	tlBefore := len(e.timeline(seq))

	wantCode(t, e.undo(token), protocol.CodeUndoConflict)
	after := e.item(seq)
	if p8fingerprint(beforeUndo) != p8fingerprint(after) {
		t.Fatalf("冲突时事项被改动：\n%s\n%s", p8fingerprint(beforeUndo), p8fingerprint(after))
	}
	if n := len(e.timeline(seq)); n != tlBefore {
		t.Fatalf("冲突时时间线被改动：%d → %d", tlBefore, n)
	}
}

// ---- U-03：超过窗口 → UNDO_EXPIRED ----

func TestU03_UndoExpired(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToSelf)
	token := e.act(seq, UndoSnooze, func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Snooze(e.ctx, tx, e.ui(), &protocol.ItemsSnoozeParams{
			ItemID: p8id(seq), Option: protocol.Snooze10m, ExpectedVersion: p8i64(e.item(seq).Version)})
		return err
	})
	beforeUndo := e.item(seq)
	e.clk.Advance(time.Duration(e.c.Config.UndoWindowMS)*time.Millisecond + time.Millisecond)

	wantCode(t, e.undo(token), protocol.CodeUndoExpired)
	after := e.item(seq)
	if p8fingerprint(beforeUndo) != p8fingerprint(after) {
		t.Fatalf("过期撤销改动了事项：\n%s\n%s", p8fingerprint(beforeUndo), p8fingerprint(after))
	}
	if after.State != protocol.StateSnoozed {
		t.Fatalf("过期撤销后 state=%s，want snoozed", after.State)
	}
	// 窗口内（此时已过期）之外的未知 token 同样是 UNDO_EXPIRED。
	wantCode(t, e.undo("no-such-token"), protocol.CodeUndoExpired)
}

// ---- U-04：撤销后 version 等于动作后的版本加 1 ----

func TestU04_UndoBumpsVersion(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToSelf)
	v0 := e.item(seq).Version
	token := e.act(seq, UndoSnooze, func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Snooze(e.ctx, tx, e.ui(), &protocol.ItemsSnoozeParams{
			ItemID: p8id(seq), Option: protocol.Snooze10m, ExpectedVersion: p8i64(v0)})
		return err
	})
	vAfter := e.item(seq).Version
	if vAfter != v0+1 {
		t.Fatalf("动作后 version = %d，want %d", vAfter, v0+1)
	}
	if err := e.undo(token); err != nil {
		t.Fatalf("撤销：%v", err)
	}
	if got := e.item(seq).Version; got != vAfter+1 {
		t.Fatalf("撤销后 version = %d，want %d", got, vAfter+1)
	}
}

// ---- 反向操作类撤销（路由增删、暂停服务） ----

func TestU01_UndoInverseOperations(t *testing.T) {
	t.Run("routes.add 的撤销是删除路由", func(t *testing.T) {
		e := newP8(t)
		var token string
		e.write(func(tx store.WriteTx) error {
			r := protocol.Route{SourceID: protocol.SourceIDManual, ClientID: e.ids["alpha"]}
			if err := tx.AddRoute(r); err != nil {
				return err
			}
			var err error
			token, err = e.c.Undo.RecordInverse(e.ctx, tx, UndoRouteAdd,
				protocol.Object{"source_id": r.SourceID, "client_id": r.ClientID})
			return err
		})
		if len(e.routes()) != 1 {
			t.Fatalf("动作后路由数 = %d", len(e.routes()))
		}
		if err := e.undo(token); err != nil {
			t.Fatalf("撤销添加路由：%v", err)
		}
		if n := len(e.routes()); n != 0 {
			t.Fatalf("撤销后路由数 = %d，want 0", n)
		}
	})

	t.Run("routes.remove 的撤销是恢复路由", func(t *testing.T) {
		e := newP8(t)
		r := protocol.Route{SourceID: protocol.SourceIDManual, ClientID: e.ids["alpha"]}
		e.write(func(tx store.WriteTx) error { return tx.AddRoute(r) })
		var token string
		e.write(func(tx store.WriteTx) error {
			if err := tx.RemoveRoute(r); err != nil {
				return err
			}
			var err error
			token, err = e.c.Undo.RecordInverse(e.ctx, tx, UndoRouteRemove,
				protocol.Object{"source_id": r.SourceID, "client_id": r.ClientID})
			return err
		})
		if err := e.undo(token); err != nil {
			t.Fatalf("撤销删除路由：%v", err)
		}
		if rs := e.routes(); len(rs) != 1 || rs[0] != r {
			t.Fatalf("撤销后路由 = %+v，want %+v", rs, r)
		}
	})

	t.Run("service.set_accepting 的撤销是恢复原值", func(t *testing.T) {
		e := newP8(t)
		var token string
		e.write(func(tx store.WriteTx) error {
			if err := tx.PutSettings(protocol.Settings{protocol.SettingServiceAccepting: false}); err != nil {
				return err
			}
			var err error
			token, err = e.c.Undo.RecordInverse(e.ctx, tx, UndoSetAccepting,
				protocol.Object{"accepting": true, "applied": false})
			return err
		})
		if e.accepting() {
			t.Fatal("动作后 service.accepting 仍为 true")
		}
		if err := e.undo(token); err != nil {
			t.Fatalf("撤销暂停服务：%v", err)
		}
		if !e.accepting() {
			t.Fatal("撤销后 service.accepting 仍为 false")
		}
	})

	t.Run("noop 的反向操作什么都不做", func(t *testing.T) {
		e := newP8(t)
		r := protocol.Route{SourceID: protocol.SourceIDManual, ClientID: e.ids["beta"]}
		e.write(func(tx store.WriteTx) error { return tx.AddRoute(r) })
		// 动作没有改变任何东西（路由本来就有），登记时带 noop：撤销正常返回，路由不变。
		var token string
		e.write(func(tx store.WriteTx) error {
			var err error
			token, err = e.c.Undo.RecordInverse(e.ctx, tx, UndoRouteRemove,
				protocol.Object{"source_id": r.SourceID, "client_id": r.ClientID, "noop": true})
			return err
		})
		if err := e.undo(token); err != nil {
			t.Fatalf("noop 撤销：%v", err)
		}
		if rs := e.routes(); len(rs) != 1 || rs[0] != r {
			t.Fatalf("noop 撤销后路由 = %+v，want 保持不变", rs)
		}

		// route_add 的 noop（路由本来就没有）：同样什么都不做。
		r2 := protocol.Route{SourceID: protocol.SourceIDManual, ClientID: e.ids["alpha"]}
		e.write(func(tx store.WriteTx) error {
			var err error
			token, err = e.c.Undo.RecordInverse(e.ctx, tx, UndoRouteAdd,
				protocol.Object{"source_id": r2.SourceID, "client_id": r2.ClientID, "noop": true})
			return err
		})
		if err := e.undo(token); err != nil {
			t.Fatalf("noop 撤销：%v", err)
		}
		if rs := e.routes(); len(rs) != 1 {
			t.Fatalf("noop 撤销后路由 = %+v，want 保持不变", rs)
		}
	})

	t.Run("当前状态已被改过时返回 UNDO_CONFLICT", func(t *testing.T) {
		e := newP8(t)
		// routes.add 的撤销要删除路由，但路由已经被别的动作删掉了。
		var token string
		e.write(func(tx store.WriteTx) error {
			var err error
			token, err = e.c.Undo.RecordInverse(e.ctx, tx, UndoRouteAdd,
				protocol.Object{"source_id": protocol.SourceIDManual, "client_id": e.ids["alpha"]})
			return err
		})
		wantCode(t, e.undo(token), protocol.CodeUndoConflict)
		if n := len(e.routes()); n != 0 {
			t.Fatalf("冲突时路由被改动：%d 条", n)
		}

		// routes.remove 的撤销要加回路由，但路由已经被别人加回来了。
		r := protocol.Route{SourceID: protocol.SourceIDManual, ClientID: e.ids["beta"]}
		e.write(func(tx store.WriteTx) error { return tx.AddRoute(r) })
		e.write(func(tx store.WriteTx) error {
			var err error
			token, err = e.c.Undo.RecordInverse(e.ctx, tx, UndoRouteRemove,
				protocol.Object{"source_id": r.SourceID, "client_id": r.ClientID})
			return err
		})
		wantCode(t, e.undo(token), protocol.CodeUndoConflict)
		if rs := e.routes(); len(rs) != 1 || rs[0] != r {
			t.Fatalf("冲突时路由被改动：%+v", rs)
		}
	})
}

// ---- AM-010 回归：释放 → 不需要处理 → 撤销 ----

// TestAM010_UndoDismissAfterRelease 覆盖 AM-010：撤销 T24 时按动作前快照判断。
// 先释放（T14）再标为不需要处理（T24）时 claim_gen 相同；撤销 T24 只恢复事项本身，
// 不恢复租约，也不复活上一次释放作废的成果。
func TestAM010_UndoDismissAfterRelease(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToPool)
	e.claim(seq, "alpha")
	art := e.addArtifact(seq, e.ids["alpha"])

	// T14：用户收回。本轮未挂接的成果被作废，事项回到 pending。
	e.write(func(tx store.WriteTx) error {
		_, err := e.c.Transitions.UserRelease(e.ctx, tx, e.ui(), &protocol.ItemActionParams{
			ItemID: p8id(seq), ExpectedVersion: p8i64(e.item(seq).Version)})
		return err
	})
	if art2 := e.artifact(art); art2.State != store.ArtifactOrphaned {
		t.Fatalf("收回后成果状态 = %s，want orphaned", art2.State)
	}
	pending := e.item(seq)
	if pending.State != protocol.StatePending || pending.ClaimGen != 1 {
		t.Fatalf("收回后 state=%s claim_gen=%d", pending.State, pending.ClaimGen)
	}
	_, restoredBefore := e.arts.counts()

	// T24：在 pending 上标为不需要处理，随后撤销。
	token := e.act(seq, UndoDismiss, func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Dismiss(e.ctx, tx, e.ui(), &protocol.ItemActionParams{
			ItemID: p8id(seq), ExpectedVersion: p8i64(pending.Version)})
		return err
	})
	if err := e.undo(token); err != nil {
		t.Fatalf("撤销「不需要处理」：%v", err)
	}

	after := e.item(seq)
	if after.State != protocol.StatePending {
		t.Fatalf("撤销后 state=%s，want pending（只恢复事项本身）", after.State)
	}
	if after.LeaseHash != nil || e.activeLease(seq) != nil {
		t.Fatal("快照是 pending 时撤销 MUST NOT 恢复租约")
	}
	if after.HolderClientID != nil {
		t.Fatalf("撤销后 holder = %q，want 空", *after.HolderClientID)
	}
	if art2 := e.artifact(art); art2.State != store.ArtifactOrphaned {
		t.Fatalf("撤销后成果状态 = %s，want 仍为 orphaned（不复活前一次释放作废的成果）", art2.State)
	}
	if _, restoredAfter := e.arts.counts(); restoredAfter != restoredBefore {
		t.Fatalf("快照是 pending 时撤销 MUST NOT 调用 RestoreOrphaned（调用次数 %d → %d）",
			restoredBefore, restoredAfter)
	}
}

// TestAM010_UndoDismissWithLeaseRestores 是 AM-010 的正向对照：快照里有有效租约时，
// 撤销「不需要处理」恢复租约与成果。
func TestAM010_UndoDismissWithLeaseRestores(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToPool)
	e.claim(seq, "alpha")
	art := e.addArtifact(seq, e.ids["alpha"])

	token := e.act(seq, UndoDismiss, func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Dismiss(e.ctx, tx, e.ui(), &protocol.ItemActionParams{
			ItemID: p8id(seq), ExpectedVersion: p8i64(e.item(seq).Version)})
		return err
	})
	if err := e.undo(token); err != nil {
		t.Fatalf("撤销「不需要处理」：%v", err)
	}
	after := e.item(seq)
	if after.State != protocol.StateInProgress {
		t.Fatalf("撤销后 state=%s，want in_progress", after.State)
	}
	if e.activeLease(seq) == nil {
		t.Fatal("快照里有有效租约时撤销 MUST 恢复租约")
	}
	if art2 := e.artifact(art); art2.State != store.ArtifactCommitted {
		t.Fatalf("撤销后成果状态 = %s，want committed", art2.State)
	}
	if _, restored := e.arts.counts(); restored != 1 {
		t.Fatalf("RestoreOrphaned 调用次数 = %d，want 1", restored)
	}
}

// TestU01_UndoUnknownToken 检查未知 token 与撤销记录的一次性。
func TestU01_UndoUnknownToken(t *testing.T) {
	e := newP8(t)
	wantCode(t, e.undo("nope"), protocol.CodeUndoExpired)

	seq := e.create(protocol.AssignToSelf)
	token := e.act(seq, UndoSnooze, func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Snooze(e.ctx, tx, e.ui(), &protocol.ItemsSnoozeParams{
			ItemID: p8id(seq), Option: protocol.Snooze10m, ExpectedVersion: p8i64(e.item(seq).Version)})
		return err
	})
	if err := e.undo(token); err != nil {
		t.Fatalf("第一次撤销：%v", err)
	}
	// 撤销成功后作废：同一个 token 再来一次是 UNDO_EXPIRED。
	wantCode(t, e.undo(token), protocol.CodeUndoExpired)
}

func TestP08SetAcceptingConflictAndNoop(t *testing.T) {
	for _, noop := range []bool{false, true} {
		e := newP8(t)
		var token string
		e.write(func(tx store.WriteTx) error {
			var err error
			token, err = e.c.Undo.RecordInverse(e.ctx, tx, UndoSetAccepting, protocol.Object{"accepting": !noop, "applied": false, "noop": noop})
			return err
		})
		// A later caller resumed the service.
		err := e.undo(token)
		if noop {
			if err != nil {
				t.Fatal(err)
			}
		} else {
			wantCode(t, err, protocol.CodeUndoConflict)
		}
		if !e.accepting() {
			t.Fatal("undo changed the current value")
		}
	}
}

func TestP08ConcurrentUndoAndWake(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToSelf)
	token := e.act(seq, UndoSnooze, func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Snooze(e.ctx, tx, e.ui(), &protocol.ItemsSnoozeParams{ItemID: p8id(seq), Option: protocol.Snooze1h, ExpectedVersion: p8i64(e.item(seq).Version)})
		return err
	})
	version := e.item(seq).Version
	wake := make(chan error, 1)
	go func() {
		wake <- e.try(func(tx store.WriteTx) error {
			_, err := e.c.Transitions.Wake(e.ctx, tx, e.ui(), &protocol.ItemActionParams{ItemID: p8id(seq), ExpectedVersion: &version})
			return err
		})
	}()
	undoErr := e.undo(token)
	wakeErr := <-wake
	if (wakeErr == nil) == (undoErr == nil) {
		t.Fatalf("wake %v, undo %v", wakeErr, undoErr)
	}
	if wakeErr == nil {
		wantCode(t, undoErr, protocol.CodeUndoConflict)
	}
	if it := e.item(seq); it.Version != version+1 || it.State != protocol.StateTodo {
		t.Fatalf("state %v, version %d", it.State, it.Version)
	}
}

func TestP08ReleaseUndoAfterHolderRemoved(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToPool)
	e.claim(seq, "alpha")
	version := e.item(seq).Version
	token := e.act(seq, UndoUserRelease, func(tx store.WriteTx) error {
		_, err := e.c.Transitions.UserRelease(e.ctx, tx, e.ui(), &protocol.ItemActionParams{ItemID: p8id(seq), ExpectedVersion: &version})
		return err
	})
	client := e.agent("alpha").Client
	client.State = protocol.ClientRemoved
	e.write(func(tx store.WriteTx) error { return tx.UpdateClient(client) })
	wantCode(t, e.undo(token), protocol.CodeUndoConflict)
	if it := e.item(seq); it.State != protocol.StatePending || it.LeaseHash != nil {
		t.Fatal("restored released task to removed holder")
	}
}

func TestP08SnoozeUndoAfterLeaseRotation(t *testing.T) {
	e := newP8(t)
	seq := e.create(protocol.AssignToPool)
	lease := e.claim(seq, "alpha")
	p := e.agent("alpha")
	e.write(func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Ask(e.ctx, tx, p, &protocol.TasksAskParams{TaskID: p8id(seq), Lease: lease, Question: "continue?"})
		return err
	})
	version := e.item(seq).Version
	token := e.act(seq, UndoSnooze, func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Snooze(e.ctx, tx, e.ui(), &protocol.ItemsSnoozeParams{ItemID: p8id(seq), Option: protocol.Snooze1h, ExpectedVersion: &version})
		return err
	})
	var rotated string
	e.write(func(tx store.WriteTx) error {
		it, err := tx.Item(seq)
		if err != nil {
			return err
		}
		rotated, err = e.c.RotateLease(e.ctx, tx, p, it)
		return err
	})
	if err := e.undo(token); err != nil {
		t.Fatal(err)
	}
	if it := e.item(seq); it.LeaseHash == nil || *it.LeaseHash != HashSecret(rotated) || it.State != protocol.StateWaitingInput {
		t.Fatal("undo lost current lease")
	}
}
