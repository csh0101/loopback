package artifacts

import (
	"bytes"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// fakeUndo 是 P08 撤销的替身：动作前保存事项与租约哈希，撤销时恢复事项、恢复租约、调用 RestoreOrphaned（AM-008）。
type fakeUndo struct {
	item      store.Item
	leaseHash string
	claimGen  int64
}

func (e *env) snapshot(seq int64) *fakeUndo {
	e.t.Helper()
	it := e.item(seq)
	u := &fakeUndo{item: *it, claimGen: it.ClaimGen}
	if it.LeaseHash != nil {
		u.leaseHash = *it.LeaseHash
	}
	return u
}

func (e *env) undo(u *fakeUndo) {
	e.t.Helper()
	e.write(func(tx store.WriteTx) error {
		cur, err := tx.Item(u.item.Seq)
		if err != nil {
			return err
		}
		restored := u.item
		restored.Version = cur.Version + 1
		if u.leaseHash != "" {
			if err := e.c.Leases.Restore(e.ctx, tx, &restored, u.leaseHash); err != nil {
				return err
			}
		}
		if err := tx.UpdateItem(&restored); err != nil {
			return err
		}
		return e.svc.RestoreOrphaned(e.ctx, tx, &restored, u.claimGen)
	})
}

func (e *env) uiAct(seq int64, f func(*core.Core) func(ctx contextT, tx store.WriteTx, p core.Principal, in *protocol.ItemActionParams) (*store.Item, error)) {
	e.t.Helper()
	e.write(func(tx store.WriteTx) error {
		v := e.item(seq).Version
		_, err := f(e.c)(e.ctx, tx, ui(), &protocol.ItemActionParams{ItemID: taskID(seq), ExpectedVersion: &v})
		return err
	})
}

func userRelease(c *core.Core) func(contextT, store.WriteTx, core.Principal, *protocol.ItemActionParams) (*store.Item, error) {
	return c.Transitions.UserRelease
}
func dismiss(c *core.Core) func(contextT, store.WriteTx, core.Principal, *protocol.ItemActionParams) (*store.Item, error) {
	return c.Transitions.Dismiss
}

func (e *env) pending(who string) int64 {
	e.t.Helper()
	var n int64
	e.read(func(tx store.ReadTx) error { var err error; n, err = tx.PendingBytes(e.ids[who]); return err })
	return n
}

// P09 时间线：收回（T14）→ 成果 orphaned → 撤销 → 恢复为 committed 并可提交；再次收回 → 撤销窗口加 60 秒内保留，
// 之后物理删除；物理删除之后的撤销不再复活成果（AM-002 P00-21、AM-006 P01-3、AM-008）。
func TestP09_OrphanRestoreExpireTimeline(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	data := bytes.Repeat([]byte("r"), 100)
	id := e.upload(seq, "alpha", lease, "result.txt", data, false)
	// 一个只 begin 了一半的上传：收回时被清理。
	half, err := e.begin(seq, "alpha", lease, "half.txt", 10, sum([]byte("0123456789")), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.chunk("alpha", lease, half, 0, []byte("01234")); err != nil {
		t.Fatal(err)
	}
	var halfPart string
	e.read(func(tx store.ReadTx) error { u, err := tx.Upload(half); halfPart = u.PartPath; return err })
	if e.pending("alpha") != 110 {
		t.Fatalf("pending = %d", e.pending("alpha"))
	}

	// 1. 收回（T14）：成果 orphaned，记录 OrphanedAt；未完成的上传删除。
	snap := e.snapshot(seq)
	e.uiAct(seq, userRelease)
	a := e.artifact(id)
	if a.State != store.ArtifactOrphaned || a.OrphanedAt == nil || !a.OrphanedAt.Equal(t0) {
		t.Fatalf("after T14: %+v", a)
	}
	if !exists(a.StoredPath) {
		t.Fatal("撤销窗口内文件必须保留")
	}
	if e.pending("alpha") != 0 {
		t.Fatalf("orphaned 与已清理的上传不计配额，pending = %d", e.pending("alpha"))
	}
	e.read(func(tx store.ReadTx) error {
		_, err := tx.Upload(half)
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("未完成的上传应删除：%v", err)
		}
		return nil
	})
	// 2. 撤销窗口内撤销：恢复为 committed、清空 OrphanedAt；原租约恢复，可以提交。
	e.clk.Advance(5 * time.Second)
	e.expire() // 窗口内的巡检不删除任何成果，但删掉了 half 的 .part
	if exists(halfPart) {
		t.Fatal("未完成上传的 .part 应在提交之后删除")
	}
	e.undo(snap)
	a = e.artifact(id)
	if a.State != store.ArtifactCommitted || a.OrphanedAt != nil || !exists(a.StoredPath) {
		t.Fatalf("after undo: %+v", a)
	}
	if e.pending("alpha") != 100 {
		t.Fatalf("恢复后重新计入配额，pending = %d", e.pending("alpha"))
	}

	// 3. 再收回一次，这次不撤销：撤销窗口（8 秒）加 60 秒之内保留，之后物理删除。
	e.uiAct(seq, userRelease)
	orphanedAt := *e.artifact(id).OrphanedAt
	deadline := orphanedAt.Add(time.Duration(e.cfg.UndoWindowMS)*time.Millisecond + OrphanGrace)
	e.clk.SetWall(deadline.Add(-time.Millisecond))
	e.expire()
	if a := e.artifactOrNil(id); a == nil || a.State != store.ArtifactOrphaned || !exists(a.StoredPath) {
		t.Fatalf("到期前不得删除：%+v", a)
	}
	snap2 := e.snapshot(seq)
	e.clk.SetWall(deadline)
	e.write(func(tx store.WriteTx) error { return e.svc.ExpireUploads(e.ctx, tx, deadline) })
	if e.artifactOrNil(id) != nil {
		t.Fatal("到期后记录应删除")
	}
	if !exists(a.StoredPath) {
		t.Fatal("文件要等事务提交之后才删（§13.4 删除顺序）")
	}
	e.expire()
	if exists(a.StoredPath) {
		t.Fatal("下一次巡检应删除文件")
	}
	// 4. 物理删除之后再“撤销”：RestoreOrphaned 不复活任何东西。
	e.write(func(tx store.WriteTx) error { return e.svc.RestoreOrphaned(e.ctx, tx, &snap2.item, snap2.claimGen) })
	if e.artifactOrNil(id) != nil {
		t.Fatal("已物理删除的成果不能恢复")
	}
	// 不会删掉已挂接或仍在窗口内的其他成果。
	lease2 := e.claim(seq, "alpha")
	keep := e.upload(seq, "alpha", lease2, "keep.txt", []byte("k"), false)
	if err := e.submit(seq, "alpha", lease2, keep); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(24 * time.Hour)
	e.expire()
	e.expire()
	if a := e.artifact(keep); a.State != store.ArtifactAttached || !exists(a.StoredPath) {
		t.Fatalf("已挂接的成果被误删：%+v", a)
	}
}

// 撤销 T14 之后的提交路径：恢复的成果能直接用于 tasks.submit（AM-002 P00-21 的完整往返）。
func TestP09_RestoredArtifactCanBeSubmitted(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	id := e.upload(seq, "alpha", lease, "r.md", []byte("# done"), false)
	snap := e.snapshot(seq)
	e.uiAct(seq, userRelease)
	wantCode(t, e.submit(seq, "alpha", lease, id), protocol.CodeTaskNotHeld)
	e.undo(snap)
	if err := e.submit(seq, "alpha", lease, id); err != nil {
		t.Fatalf("撤销后提交：%v", err)
	}
	if st := e.artifact(id).State; st != store.ArtifactAttached {
		t.Fatalf("state = %s", st)
	}
}

// 同一智能体在新会话中接手（T6b）与不需要处理（T24）同样作废本轮未挂接的成果；作废的成果不能再提交（§13.3 清理）。
func TestP09_DropOnTakeoverAndDismiss(t *testing.T) {
	e := newEnv(t, nil)
	t.Run("takeover", func(t *testing.T) {
		seq := e.create()
		lease := e.claim(seq, "alpha")
		id := e.upload(seq, "alpha", lease, "x.txt", []byte("x"), false)
		var lb string
		// P07 的 claim --takeover 替身：直接取事项后调用 ApplyTakeover（可见性与资格由 P07 负责）。
		if err := e.try(func(tx store.WriteTx) error {
			it, err := tx.Item(seq)
			if err != nil {
				return err
			}
			lb, err = e.c.ApplyTakeover(e.ctx, tx, e.agent("alpha"), it, nil)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if a := e.artifact(id); a.State != store.ArtifactOrphaned || a.OrphanedAt == nil {
			t.Fatalf("takeover: %+v", a)
		}
		_, err := e.begin(seq, "alpha", lease, "y.txt", 1, sum([]byte("y")), false)
		wantCode(t, err, protocol.CodeTaskNotHeld)
		// 新会话（新的 claim_gen）不能用上一代的成果。
		wantCode(t, e.submit(seq, "alpha", lb, id), protocol.CodeArtifactInvalid)
	})
	t.Run("dismiss", func(t *testing.T) {
		seq := e.create()
		lease := e.claim(seq, "alpha")
		id := e.upload(seq, "alpha", lease, "x.txt", []byte("x"), false)
		e.uiAct(seq, dismiss)
		if a := e.artifact(id); a.State != store.ArtifactOrphaned || a.OrphanedAt == nil {
			t.Fatalf("dismiss: %+v", a)
		}
	})
	// claim_gen 为 0（从未领取）时什么都不做。
	seq := e.create()
	e.write(func(tx store.WriteTx) error { return e.svc.DropUnattached(e.ctx, tx, e.item(seq), 0) })
}

// items.artifact_path（§6.5.4）：只给已挂接的成果；文件缺失时 NOT_FOUND（F14）。
func TestP09_ArtifactPath(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	att := e.upload(seq, "alpha", lease, "pic.png", []byte("\x89PNG"), false)
	loose := e.upload(seq, "alpha", lease, "loose.sh", []byte("echo"), false)
	if err := e.submit(seq, "alpha", lease, att); err != nil {
		t.Fatal(err)
	}
	path := func(id string) (*protocol.ItemsArtifactPathResult, error) {
		var res *protocol.ItemsArtifactPathResult
		err := e.st.Read(e.ctx, func(tx store.ReadTx) error {
			var err error
			res, err = e.svc.Path(e.ctx, tx, &protocol.ItemsArtifactPathParams{ArtifactID: id})
			return err
		})
		return res, err
	}
	res, err := path(att)
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != e.artifact(att).StoredPath || res.OpenPolicy != protocol.OpenPreview {
		t.Fatalf("res = %+v", res)
	}
	_, err = path(loose) // committed，未挂接
	wantCode(t, err, protocol.CodeNotFound)
	_, err = path("art_nope")
	wantCode(t, err, protocol.CodeNotFound)
	_, err = path("")
	wantCode(t, err, protocol.CodeBadRequest)
	if err := os.Remove(res.Path); err != nil {
		t.Fatal(err)
	}
	_, err = path(att)
	wantCode(t, err, protocol.CodeNotFound)
}

// DeletePendingFiles（§13.4）：只删数据目录之内的路径，删除后清掉登记；目录外的登记只清掉、不碰文件。
func TestP09_DeletePendingFiles(t *testing.T) {
	e := newEnv(t, nil)
	inside := e.dir + "/uploads/upl_A.part"
	outsideDir := t.TempDir()
	outside := outsideDir + "/keep.txt"
	for _, p := range []string{inside, outside} {
		if err := mkfile(p); err != nil {
			t.Fatal(err)
		}
	}
	e.write(func(tx store.WriteTx) error {
		for _, p := range []string{inside, outside, e.dir + "/uploads/never-existed"} {
			if err := tx.QueueFileDeletion(p); err != nil {
				return err
			}
		}
		return nil
	})
	if err := e.svc.DeletePendingFiles(e.ctx); err != nil {
		t.Fatal(err)
	}
	if exists(inside) || !exists(outside) {
		t.Fatalf("inside=%v outside=%v", exists(inside), exists(outside))
	}
	var left []string
	e.read(func(tx store.ReadTx) error { var err error; left, err = tx.PendingFileDeletions(); return err })
	if len(left) != 1 || left[0] != outside {
		t.Fatalf("登记未清：%v", left)
	}
	// 没有待删除文件时不产生空事务。
	var before, after int64
	e.read(func(tx store.ReadTx) error { before = tx.Cursor(); return nil })
	if err := e.svc.DeletePendingFiles(e.ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Reconcile(e.ctx); err != nil {
		t.Fatal(err)
	}
	e.read(func(tx store.ReadTx) error { after = tx.Cursor(); return nil })
	if before != after {
		t.Fatalf("空操作推进了 cursor：%d → %d", before, after)
	}
}
