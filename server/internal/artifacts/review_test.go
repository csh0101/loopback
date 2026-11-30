package artifacts

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/store"
)

// 评审回归：同一个巡检事务里先登记（例如保留期清理），再调用 ExpireUploads，不得在提交前删文件；
// 事务回滚后文件仍在（§13.4 删除顺序）。
func TestP09Review_NoDeleteBeforeCommit(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	id := e.upload(seq, "alpha", lease, "keep.txt", []byte("keep"), false)
	path := e.artifact(id).StoredPath
	boom := errors.New("巡检后续步骤失败")
	err := e.try(func(tx store.WriteTx) error {
		if err := tx.QueueFileDeletion(path); err != nil { // 模拟同事务里的保留期清理
			return err
		}
		if err := e.svc.ExpireUploads(e.ctx, tx, e.clk.Now()); err != nil {
			return err
		}
		if !exists(path) {
			t.Error("提交前删除了同一事务里登记的文件")
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if !exists(path) || e.artifact(id).State != store.ArtifactCommitted {
		t.Fatal("回滚后记录与文件都应保留")
	}
}

// 评审回归：数据目录被移动（或换了路径写法）后启动对账，不能把所有成果当孤儿删除；存储路径改写到新位置。
func TestP09Review_D07_DataDirMoved(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	id := e.upload(seq, "alpha", lease, "r.txt", []byte("still here"), false)
	up, err := e.begin(seq, "alpha", lease, "p.txt", 4, sum([]byte("abcd")), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.chunk("alpha", lease, up, 0, []byte("ab")); err != nil {
		t.Fatal(err)
	}
	if err := e.st.Close(); err != nil {
		t.Fatal(err)
	}
	newDir := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(e.dir, newDir); err != nil {
		t.Fatal(err)
	}
	e.dir, e.dbPath = newDir, filepath.Join(newDir, "loopback.db")
	e.cfg.Paths.DataDir = newDir
	e.open()
	if err := e.svc.Reconcile(e.ctx); err != nil {
		t.Fatal(err)
	}
	a := e.artifact(id)
	if a.Missing || !strings.HasPrefix(a.StoredPath, newDir+"/") || !exists(a.StoredPath) {
		t.Fatalf("after move: %+v", a)
	}
	// 进行中的上传也跟着搬：继续上传、提交成功。
	if _, err := e.chunk("alpha", lease, up, 2, []byte("cd")); err != nil {
		t.Fatal(err)
	}
	pid, err := e.commit("alpha", lease, up)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.submit(seq, "alpha", lease, id, pid); err != nil {
		t.Fatal(err)
	}
}

// 评审回归：提交之后没被引用的成果（包括不带成果的提交）在下一次巡检作废，过期后删除，不再占用配额（§6.5.2）。
func TestP09Review_UnsubmittedLeftoversReleased(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	used := e.upload(seq, "alpha", lease, "used.txt", []byte("used"), false)
	left := e.upload(seq, "alpha", lease, "left.txt", []byte("leftover"), false)
	other := e.create()
	lo := e.claim(other, "alpha")
	held := e.upload(other, "alpha", lo, "held.txt", []byte("held"), false) // 仍持有：不受影响
	if err := e.submit(seq, "alpha", lease, used); err != nil {
		t.Fatal(err)
	}
	e.expire()
	if a := e.artifact(left); a.State != store.ArtifactOrphaned {
		t.Fatalf("leftover: %+v", a)
	}
	if a := e.artifact(held); a.State != store.ArtifactCommitted {
		t.Fatalf("held: %+v", a)
	}
	if e.pending("alpha") != 4 {
		t.Fatalf("pending = %d", e.pending("alpha"))
	}
	e.clk.Advance(time.Duration(e.cfg.UndoWindowMS)*time.Millisecond + OrphanGrace)
	e.expire()
	e.expire()
	if e.artifactOrNil(left) != nil {
		t.Fatal("leftover 应已删除")
	}
	if a := e.artifact(used); a.State != store.ArtifactAttached || !exists(a.StoredPath) {
		t.Fatalf("used: %+v", a)
	}
	// 不带成果的提交同样释放本代的成果。
	if err := e.submit(other, "alpha", lo); err != nil {
		t.Fatal(err)
	}
	e.expire()
	if a := e.artifact(held); a.State != store.ArtifactOrphaned {
		t.Fatalf("held after empty submit: %+v", a)
	}
}

// 评审回归：finalize 在 chmod 0400 之后中断，留下只读的 .part；重试 commit 仍能加扩展属性并完成。
func TestP09Review_CommitRetryReadOnlyPart(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	data := []byte("read only part")
	up, err := e.begin(seq, "alpha", lease, "ro.txt", int64(len(data)), sum(data), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.chunk("alpha", lease, up, 0, data); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(e.svc.partPath(up), 0o400); err != nil {
		t.Fatal(err)
	}
	id, err := e.commit("alpha", lease, up)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	a := e.artifact(id)
	if fi, err := os.Stat(a.StoredPath); err != nil || fi.Mode().Perm() != 0o400 || !hasQuarantine(a.StoredPath) {
		t.Fatalf("final: %v", err)
	}
}

// 评审回归：重命名之后事务回滚、随后上传过期时，没有记录的最终文件也被删除，不必等到重启对账。
func TestP09Review_ExpiredUploadRemovesUnrecordedFinal(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	data := []byte("x")
	up, err := e.begin(seq, "alpha", lease, "f.txt", 1, sum(data), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.chunk("alpha", lease, up, 0, data); err != nil {
		t.Fatal(err)
	}
	e.failing.Store(true)
	if _, err := e.commit("alpha", lease, up); err == nil {
		t.Fatal("commit 应失败")
	}
	e.failing.Store(false)
	final := filepath.Join(e.dir, "artifacts", taskID(seq), "r1", artifactPrefix+strings.TrimPrefix(up, uploadPrefix)+"-f.txt")
	if !exists(final) {
		t.Fatal("应留下最终文件")
	}
	e.clk.Advance(UploadExpiry)
	e.expire()
	e.expire()
	if exists(final) {
		t.Fatal("没有记录的最终文件应被删除")
	}
}
