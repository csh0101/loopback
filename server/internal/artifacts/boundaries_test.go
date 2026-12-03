package artifacts

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func TestPendingDeletionSafety(t *testing.T) {
	e := newEnv(t, nil)
	safe := filepath.Join(e.svc.uploadsDir(), "done.part")
	protected := filepath.Join(e.dir, "keep")
	external := filepath.Join(t.TempDir(), "keep")
	for _, p := range []string{protected, external, safe} {
		if err := mkfile(p); err != nil {
			t.Fatal(err)
		}
	}
	leaf := filepath.Join(e.svc.uploadsDir(), "replaced")
	parent := filepath.Join(e.svc.uploadsDir(), "linked-dir")
	if err := os.Symlink(external, leaf); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(external), parent); err != nil {
		t.Fatal(err)
	}
	blocked := []string{protected, external, leaf, filepath.Join(parent, "keep")}
	e.write(func(tx store.WriteTx) error {
		for _, p := range append(slices.Clone(blocked), safe, filepath.Join(e.svc.artifactsDir(), "gone", "absent")) {
			if err := tx.QueueFileDeletion(p); err != nil {
				return err
			}
		}
		return nil
	})
	e.write(func(tx store.WriteTx) error { return e.svc.ExpireUploads(e.ctx, tx, e.clk.Now()) })
	if !exists(safe) {
		t.Fatal("巡检删除了已登记文件")
	}
	errs := make(chan error, 3)
	go func() { errs <- e.svc.DeletePendingFiles(e.ctx) }()
	go func() {
		errs <- e.try(func(tx store.WriteTx) error { return e.svc.ExpireUploads(e.ctx, tx, e.clk.Now()) })
	}()
	go func() { errs <- e.svc.DeletePendingFiles(e.ctx) }()
	for range 3 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if err := e.svc.Reconcile(e.ctx); err != nil {
		t.Fatal(err)
	}
	if exists(safe) {
		t.Fatal("安全文件未删除")
	}
	for _, p := range blocked {
		if !exists(p) {
			t.Fatalf("已删除受保护路径 %q", p)
		}
	}
	e.read(func(tx store.ReadTx) error {
		pending, err := tx.PendingFileDeletions()
		slices.Sort(pending)
		slices.Sort(blocked)
		if !slices.Equal(pending, blocked) {
			t.Errorf("登记=%v，预期 %v", pending, blocked)
		}
		return err
	})
}

func TestNoSymlinkUploadOrRestore(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	up, err := e.begin(seq, "alpha", lease, "one.txt", 1, sum([]byte("1")), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), e.svc.uploadsDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.chunk("alpha", lease, up, 0, []byte("1")); err == nil {
		t.Fatal("接受了符号链接目录")
	}
	if err := os.Remove(e.svc.uploadsDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.chunk("alpha", lease, up, 0, []byte("1")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), e.svc.artifactsDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.commit("alpha", lease, up); err == nil {
		t.Fatal("允许成果目录逃逸")
	}
	if err := os.Remove(e.svc.artifactsDir()); err != nil {
		t.Fatal(err)
	}
	id, err := e.commit("alpha", lease, up)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(e.artifact(id).StoredPath); err != nil {
		t.Fatal(err)
	}
	wantCode(t, e.submit(seq, "alpha", lease, id), protocol.CodeArtifactInvalid)
	item := e.item(seq)
	e.write(func(tx store.WriteTx) error { return e.svc.DropUnattached(e.ctx, tx, item, item.ClaimGen) })
	e.write(func(tx store.WriteTx) error { return e.svc.RestoreOrphaned(e.ctx, tx, item, item.ClaimGen) })
	if e.artifact(id).State != store.ArtifactOrphaned {
		t.Fatal("恢复了已丢失的成果")
	}
}

func TestConcurrentReservationAndChunk(t *testing.T) {
	e := newEnv(t, func(cfg *config.Static) { cfg.ArtifactsMaxPendingBytesPerCl = 1 })
	seq := e.create()
	lease := e.claim(seq, "alpha")
	type result struct {
		id  string
		err error
	}
	begins := make(chan result, 2)
	for range 2 {
		go func() {
			id, err := e.begin(seq, "alpha", lease, "one", 1, sum([]byte("x")), false)
			begins <- result{id, err}
		}()
	}
	a, b := <-begins, <-begins
	if a.err != nil {
		a, b = b, a
	}
	if a.err != nil {
		t.Fatal(a.err)
	}
	wantCode(t, b.err, protocol.CodeQuotaExceeded)
	chunks := make(chan error, 2)
	for range 2 {
		go func() { _, err := e.chunk("alpha", lease, a.id, 0, []byte("x")); chunks <- err }()
	}
	x, y := <-chunks, <-chunks
	if x != nil {
		x, y = y, x
	}
	if x != nil {
		t.Fatal(x)
	}
	wantCode(t, y, protocol.CodeBadRequest)
	go func() { _, err := e.commit("alpha", lease, a.id); chunks <- err }()
	go func() {
		chunks <- e.try(func(tx store.WriteTx) error { return e.svc.ExpireUploads(e.ctx, tx, e.clk.Now()) })
	}()
	for range 2 {
		if err := <-chunks; err != nil {
			t.Fatal(err)
		}
	}
	e.clk.Advance(UploadExpiry)
	e.expire()
	id := artifactPrefix + strings.TrimPrefix(a.id, uploadPrefix)
	if err := e.submit(seq, "alpha", lease, id); err != nil {
		t.Fatal(err)
	}
}

func TestNormalizeLongExtension(t *testing.T) {
	ext := "." + strings.Repeat("e", 32)
	got := NormalizeFileName(strings.Repeat("文", 60) + ext)
	if len(got) > MaxNameBytes || !strings.HasSuffix(got, ext) {
		t.Fatal(got)
	}
}

func TestExpiredPartSurvivesReconcileRollback(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	up, err := e.begin(seq, "alpha", lease, "resume.txt", 2, sum([]byte("ab")), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.chunk("alpha", lease, up, 0, []byte("a")); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(UploadExpiry)
	e.failing.Store(true)
	if err := e.svc.Reconcile(e.ctx); err == nil {
		t.Fatal("对账事务应回滚")
	}
	if !exists(e.svc.partPath(up)) {
		t.Fatal("对账事务回滚后上传数据丢失")
	}
	e.failing.Store(false)
	if err := e.svc.Reconcile(e.ctx); err != nil {
		t.Fatal(err)
	}
	if exists(e.svc.partPath(up)) {
		t.Fatal("已提交的清理未删除过期文件")
	}
}

func TestLegacyOrphanStartsGraceOnInspection(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	id := e.upload(seq, "alpha", lease, "old.txt", []byte("old"), false)
	e.write(func(tx store.WriteTx) error {
		a, err := tx.Artifact(id)
		if err != nil {
			return err
		}
		a.State = store.ArtifactOrphaned
		a.OrphanedAt = nil
		return tx.UpdateArtifact(a)
	})
	e.clk.Advance(UploadExpiry)
	e.expire()
	a := e.artifact(id)
	if a.OrphanedAt == nil || !a.OrphanedAt.Equal(e.clk.Now()) || !exists(a.StoredPath) {
		t.Fatal("旧记录应获得完整撤销保留期")
	}
}

func TestRetryCommitAfterStagingDirRemoved(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	up, err := e.begin(seq, "alpha", lease, "ready.txt", 0, sum(nil), false)
	if err != nil {
		t.Fatal(err)
	}
	e.failing.Store(true)
	if _, err := e.commit("alpha", lease, up); err == nil {
		t.Fatal("commit 应回滚")
	}
	e.failing.Store(false)
	if err := os.Remove(e.svc.uploadsDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.commit("alpha", lease, up); err != nil {
		t.Fatal(err)
	}
}

func TestReconcileFilesystemSpelling(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	id := e.upload(seq, "alpha", lease, "Report.txt", []byte("report"), false)
	path := e.artifact(id).StoredPath
	alias := strings.TrimSuffix(path, "Report.txt") + "report.txt"
	if !exists(alias) {
		t.Skip("filesystem uses case-sensitive lookup")
	}
	if err := os.Rename(path, alias); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Reconcile(e.ctx); err != nil {
		t.Fatal(err)
	}
	if !exists(path) || e.artifact(id).Missing {
		t.Fatal("对账误删仍能按登记路径访问的成果")
	}
}

func TestReconcileDropsUnrecordedHardLink(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	id := e.upload(seq, "alpha", lease, "keep.txt", []byte("keep"), false)
	path := e.artifact(id).StoredPath
	alias := filepath.Join(filepath.Dir(path), "stray")
	if err := os.Link(path, alias); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Reconcile(e.ctx); err != nil {
		t.Fatal(err)
	}
	if exists(alias) || !exists(path) || e.artifact(id).Missing {
		t.Fatal("对账后应只保留已登记的文件名")
	}
}

func TestReconcileDirectoryInPlaceOfPart(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	id, err := e.begin(seq, "alpha", lease, "one.txt", 1, sum([]byte("a")), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(e.svc.partPath(id), 0700); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Reconcile(e.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.chunk("alpha", lease, id, 0, []byte("a")); err != nil {
		t.Fatal(err)
	}
}

func TestUndoCancelsDeletionOfUnavailableFile(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	id := e.upload(seq, "alpha", lease, "safe", []byte("a"), false)
	it := e.item(seq)
	e.write(func(tx store.WriteTx) error { return e.svc.DropUnattached(e.ctx, tx, it, it.ClaimGen) })
	path := e.artifact(id).StoredPath
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	e.write(func(tx store.WriteTx) error { return e.svc.RestoreOrphaned(e.ctx, tx, it, it.ClaimGen) })
	if err := os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(UploadExpiry)
	e.expire()
	if err := e.submit(seq, "alpha", lease, id); err != nil {
		t.Fatal(err)
	}
}
