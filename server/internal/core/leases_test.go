package core

import (
	"testing"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// S-38：同名的两个会话 A、B（同一 client，不同租约）。
func TestS38_LeasesSeparateSessions(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	leaseA := e.claim(seq, "alpha")
	// B 不带租约：BAD_REQUEST(field=lease)。
	err := e.update(seq, "alpha", "", "x")
	wantCode(t, err, protocol.CodeBadRequest)
	// B 用自己的（不属于该事项的）租约：TASK_NOT_HELD，reason=unknown_lease。
	err = e.update(seq, "alpha", "not-a-real-lease", "x")
	wantCode(t, err, protocol.CodeTaskNotHeld)
	if reasonOf(err) != string(protocol.LeaseUnknown) {
		t.Fatal(reasonOf(err))
	}
	// B 接手后，A 再操作得到 TASK_NOT_HELD，reason=taken_over。
	leaseB, err := e.takeover(seq, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	err = e.update(seq, "alpha", leaseA, "x")
	wantCode(t, err, protocol.CodeTaskNotHeld)
	if reasonOf(err) != string(protocol.LeaseTakenOver) {
		t.Fatal(reasonOf(err))
	}
	if err := e.update(seq, "alpha", leaseB, "B 改的标题"); err != nil {
		t.Fatal(err)
	}
	// 别的智能体拿到 A 的有效租约也没用：看不到（第 7 级）或不持有（第 10 级）。
	err = e.update(seq, "beta", leaseB, "y")
	if c := codeOf(err); c != protocol.CodeNotFound && c != protocol.CodeTaskNotHeld {
		t.Fatal(err)
	}
}

func TestLeases_CheckAllowSubmittedAndRestore(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	lease := e.claim(seq, "alpha")
	_ = e.submit(seq, "alpha", lease)
	e.read(func(tx store.ReadTx) error {
		it, _ := tx.Item(seq)
		if err := e.c.Leases.Check(e.ctx, tx, it, e.agent("alpha"), lease, true); err != nil {
			t.Errorf("submitted lease rejected for wait: %v", err)
		}
		err := e.c.Leases.Check(e.ctx, tx, it, e.agent("alpha"), lease, false)
		if codeOf(err) != protocol.CodeTaskNotHeld || reasonOf(err) != "submitted" {
			t.Errorf("err = %v", err)
		}
		// 另一个客户端出示这个租约：unknown_lease。
		err = e.c.Leases.Check(e.ctx, tx, it, e.agent("beta"), lease, true)
		if reasonOf(err) != string(protocol.LeaseUnknown) {
			t.Errorf("foreign lease: %v", err)
		}
		return nil
	})
	// 撤销 T14：恢复原租约（P08 使用 Restore）。
	s2 := e.create(protocol.AssignToPool, "")
	l2 := e.claim(s2, "alpha")
	_ = e.uiAct(s2, e.c.Transitions.UserRelease)
	e.write(func(tx store.WriteTx) error {
		it, _ := tx.Item(s2)
		h := HashSecret(l2)
		if err := e.c.Leases.Restore(e.ctx, tx, it, h); err != nil {
			return err
		}
		id := e.ids["alpha"]
		it.HolderClientID, it.ExecutorClientID, it.State = &id, &id, protocol.StateInProgress
		return tx.UpdateItem(it)
	})
	if err := e.update(s2, "alpha", l2, "恢复后可用"); err != nil {
		t.Fatal(err)
	}
	if r := e.leaseByToken(s2, l2); r.EndedAt != nil || r.EndReason != nil {
		t.Fatalf("restored lease = %+v", r)
	}
}

// AM-002：claim/track 重放时轮换租约，旧租约以 reissued 结束，claim_gen 不变。
func TestLeases_RotateOnReplay(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	old := e.claim(seq, "alpha")
	before := e.item(seq)
	var nl string
	e.write(func(tx store.WriteTx) error {
		it, _ := tx.Item(seq)
		var err error
		nl, err = e.c.RotateLease(e.ctx, tx, e.agent("alpha"), it)
		return err
	})
	after := e.item(seq)
	if nl == old || after.ClaimGen != before.ClaimGen || after.Version != before.Version || *after.LeaseHash != HashSecret(nl) {
		t.Fatalf("after = %+v", after)
	}
	err := e.update(seq, "alpha", old, "x")
	if codeOf(err) != protocol.CodeTaskNotHeld || reasonOf(err) != string(protocol.LeaseReissued) {
		t.Fatalf("old lease: %v", err)
	}
	if err := e.update(seq, "alpha", nl, "新租约可用"); err != nil {
		t.Fatal(err)
	}
	// 不再持有：TASK_NOT_HELD，reason 取最近的结束原因。
	_ = e.submit(seq, "alpha", nl)
	err = e.try(func(tx store.WriteTx) error {
		it, _ := tx.Item(seq)
		_, err := e.c.RotateLease(e.ctx, tx, e.agent("alpha"), it)
		return err
	})
	if codeOf(err) != protocol.CodeTaskNotHeld || reasonOf(err) != "submitted" {
		t.Fatalf("rotate after submit: %v", err)
	}
	err = e.try(func(tx store.WriteTx) error {
		it, _ := tx.Item(seq)
		_, err := e.c.RotateLease(e.ctx, tx, e.agent("beta"), it)
		return err
	})
	if codeOf(err) != protocol.CodeTaskNotHeld || reasonOf(err) != string(protocol.LeaseUnknown) {
		t.Fatalf("rotate by other: %v", err)
	}
}

func TestLeases_IssueOnlyStoresHash(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	lease := e.claim(seq, "alpha")
	l := e.activeLease(seq)
	if l.LeaseHash != HashSecret(lease) || l.LeaseHash == lease {
		t.Fatal("lease stored in clear")
	}
	// 同一事项不能有第二个有效租约（I-2）。
	err := e.try(func(tx store.WriteTx) error {
		it, _ := tx.Item(seq)
		_, err := e.c.Leases.Issue(e.ctx, tx, it, e.ids["beta"])
		return err
	})
	if err == nil {
		t.Fatal("second active lease issued")
	}
}
