package artifacts

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"

	"golang.org/x/sys/unix"
)

// OrphanGrace 是作废成果在撤销窗口之外再保留的时间（SPEC §13.3、AM-002 P00-21、AM-006 P01-3）：
// 物理删除时机为 OrphanedAt + undo.window_ms + OrphanGrace。
const OrphanGrace = 60 * time.Second

func (s *Service) attach(_ context.Context, tx store.WriteTx, item *store.Item, clientID string, ids []string) ([]*store.Artifact, error) {
	seen := make(map[string]bool, len(ids))
	var out []*store.Artifact
	var total int64
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		a, err := tx.Artifact(id)
		if errors.Is(err, store.ErrNotFound) {
			return nil, errInvalid("成果不存在")
		}
		if err != nil {
			return nil, err
		}
		if a.UploaderClientID != clientID || a.ItemSeq != item.Seq || a.ClaimGen != item.ClaimGen ||
			a.State != store.ArtifactCommitted || !s.available(a.StoredPath) {
			return nil, errInvalid("成果不属于这次领取，或已被使用、作废")
		}
		out = append(out, a)
		total += a.Size
	}
	cfg := s.core.Config
	if len(out) > cfg.ArtifactsMaxFilesPerSubmit {
		return nil, errTooLarge("一次提交的文件过多")
	}
	if total > cfg.ArtifactsMaxTotalBytesSubmit {
		return nil, errTooLarge("一次提交的文件总大小超过上限")
	}
	for _, a := range out {
		a.State, a.OrphanedAt, a.Missing = store.ArtifactAttached, nil, false
		if err := tx.UpdateArtifact(a); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Service) dropUnattached(_ context.Context, tx store.WriteTx, item *store.Item, claimGen int64) error {
	if claimGen <= 0 {
		return nil // 从未领取过
	}
	now := s.core.Clock.Now()
	arts, err := tx.ListArtifacts(store.ArtifactQuery{ItemSeq: item.Seq, ClaimGen: claimGen,
		States: []store.ArtifactState{store.ArtifactUploading, store.ArtifactCommitted}})
	if err != nil {
		return err
	}
	for _, a := range arts {
		at := now
		a.State, a.OrphanedAt = store.ArtifactOrphaned, &at
		if err := tx.UpdateArtifact(a); err != nil {
			return err
		}
	}
	ups, err := tx.ListUploads(time.Time{})
	if err != nil {
		return err
	}
	for _, u := range ups {
		if u.ItemSeq != item.Seq || u.ClaimGen != claimGen {
			continue
		}
		if err := s.dropUpload(tx, u); err != nil {
			return err
		}
	}
	return nil
}

// dropUpload 删除上传记录；尚未 commit 的 .part 进入待删除表，提交后再删（§13.4 删除顺序）。
func (s *Service) dropUpload(tx store.WriteTx, u *store.Upload) error {
	if err := tx.DeleteUpload(u.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if u.CommittedArtifactID != "" {
		return nil
	}
	if u.PartPath != "" {
		if err := tx.QueueFileDeletion(u.PartPath); err != nil {
			return err
		}
	}
	// 上次 commit 已重命名、事务却没提交时，最终文件没有记录（§13.3 两阶段写入）：一并登记删除。
	it, err := tx.Item(u.ItemSeq)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	artID := artifactPrefix + strings.TrimPrefix(u.ID, uploadPrefix)
	final, err := s.finalPath(it, artID, u.Name)
	if err != nil || !s.available(final) {
		return nil
	}
	if _, err := tx.Artifact(artID); !errors.Is(err, store.ErrNotFound) {
		return err // 有记录（或读取出错）时不碰文件
	}
	return tx.QueueFileDeletion(final)
}

func (s *Service) restoreOrphaned(_ context.Context, tx store.WriteTx, item *store.Item, claimGen int64) error {
	if claimGen <= 0 {
		return nil
	}
	arts, err := tx.ListArtifacts(store.ArtifactQuery{ItemSeq: item.Seq, ClaimGen: claimGen,
		States: []store.ArtifactState{store.ArtifactOrphaned}})
	if err != nil {
		return err
	}
	for _, a := range arts {
		if !within(s.artifactsDir(), a.StoredPath) {
			continue
		}
		f, err := s.openFile(a.StoredPath, os.O_RDONLY, false)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if f != nil {
			f.Close()
		}
		// An inaccessible file may still exist. Undo cancels its deletion deadline.
		a.State, a.OrphanedAt, a.Missing = store.ArtifactCommitted, nil, err != nil
		if err := tx.UpdateArtifact(a); err != nil {
			return err
		}
	}
	return nil
}

// orphanEnded 把领取代数已经结束、却仍为 committed 的成果标为 orphaned（§6.5.2：领取代数变化后，这一轮还没挂接的
// 成果作废）。DropUnattached 覆盖收回、接手、释放、移除、不需要处理；这里补上提交（T12）之后没被引用的成果——
// 提交以 submitted 结束租约，不调用 DropUnattached，不清理的话它们会一直占用配额。判定：事项当前没有有效租约，
// 或者事项的 claim_gen 已经不是成果的代数。撤销 T14、T24 时 RestoreOrphaned 只恢复 orphaned 的成果，与此不冲突：
// 撤销之前事项没有租约，但那一代的成果已被 DropUnattached 标为 orphaned。
func (s *Service) orphanEnded(tx store.WriteTx, now time.Time) error {
	arts, err := tx.ListArtifacts(store.ArtifactQuery{States: []store.ArtifactState{store.ArtifactCommitted}})
	if err != nil {
		return err
	}
	items := map[int64]*store.Item{}
	for _, a := range arts {
		it, ok := items[a.ItemSeq]
		if !ok {
			if it, err = tx.Item(a.ItemSeq); err != nil {
				return err
			}
			items[a.ItemSeq] = it
		}
		if it.LeaseHash != nil && it.ClaimGen == a.ClaimGen {
			continue
		}
		at := now
		a.State, a.OrphanedAt = store.ArtifactOrphaned, &at
		if err := tx.UpdateArtifact(a); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) expireUploads(ctx context.Context, tx store.WriteTx, now time.Time) error {
	// ListUploads 按 created_at < 截止时间筛选（毫秒精度）；多取 1 毫秒，恰好满 1 小时的也算过期。
	ups, err := tx.ListUploads(now.Add(-UploadExpiry + time.Millisecond))
	if err != nil {
		return err
	}
	for _, u := range ups {
		if !u.CreatedAt.Add(UploadExpiry).After(now) {
			if err := s.dropUpload(tx, u); err != nil {
				return err
			}
		}
	}
	if err := s.orphanEnded(tx, now); err != nil {
		return err
	}
	arts, err := tx.ListArtifacts(store.ArtifactQuery{States: []store.ArtifactState{store.ArtifactOrphaned}})
	if err != nil {
		return err
	}
	for _, a := range arts {
		// Older rows can predate the OrphanedAt migration. Start their grace
		// period on first observation, since creation may long precede orphaning.
		if a.OrphanedAt == nil {
			at := now
			a.OrphanedAt = &at
			if err := tx.UpdateArtifact(a); err != nil {
				return err
			}
			continue
		}
		if now.Before(a.OrphanedAt.Add(time.Duration(s.core.Config.UndoWindowMS)*time.Millisecond + OrphanGrace)) {
			continue
		}
		if err := tx.DeleteArtifact(a.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if a.StoredPath != "" {
			if err := tx.QueueFileDeletion(a.StoredPath); err != nil {
				return err
			}
		}
	}
	return nil
}

// deleteRegistered removes a single queued file. An absent component below a
// verified directory is success. A symlink is never treated as an absent target.
func (s *Service) deleteRegistered(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !(within(s.artifactsDir(), path) || within(s.uploadsDir(), path)) {
		return os.ErrInvalid
	}
	d, err := s.dir(filepath.Dir(path), false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer d.Close()
	name := filepath.Base(path)
	var st unix.Stat_t
	err = unix.Fstatat(int(d.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFREG:
	case unix.S_IFLNK:
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		base, err := filepath.EvalSymlinks(s.dataDir)
		if err != nil {
			return err
		}
		if !within(filepath.Join(base, "uploads"), resolved) && !within(filepath.Join(base, "artifacts"), resolved) {
			return os.ErrInvalid
		}
	default:
		return os.ErrInvalid
	}
	err = unix.Unlinkat(int(d.Fd()), name, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Prune only empty directories, anchored to their verified parents.
func (s *Service) pruneArtifactDirs(path string) {
	for within(s.artifactsDir(), path) {
		parent := filepath.Dir(path)
		d, err := s.dir(parent, false)
		if err != nil {
			return
		}
		err = unix.Unlinkat(int(d.Fd()), filepath.Base(path), unix.AT_REMOVEDIR)
		d.Close()
		if err != nil {
			return
		}
		path = parent
	}
}

// errNoChange 让没有任何数据库改动的系统事务回滚，避免空推进 event_cursor。
var errNoChange = errors.New("artifacts: no change")

func (s *Service) deletePendingFiles(ctx context.Context) error {
	_, err := s.core.Write(ctx, func(tx store.WriteTx) error {
		pending, err := tx.PendingFileDeletions()
		if err != nil {
			return err
		}
		n := 0
		for _, p := range pending {
			if err := s.deleteRegistered(p); err != nil {
				slog.Warn("保留待删除文件登记", "path", p, "error", err)
				continue
			}
			s.pruneArtifactDirs(filepath.Dir(p))
			if err := tx.ClearFileDeletion(p); err != nil {
				return err
			}
			n++
		}
		if n == 0 {
			return errNoChange
		}
		return nil
	})
	if errors.Is(err, errNoChange) {
		return nil
	}
	return err
}

func (s *Service) path(_ context.Context, tx store.ReadTx, in *protocol.ItemsArtifactPathParams) (*protocol.ItemsArtifactPathResult, error) {
	if err := ValidatePath(in); err != nil {
		return nil, err
	}
	a, err := tx.Artifact(in.ArtifactID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, protocol.NewError(protocol.CodeNotFound, "")
	}
	if err != nil {
		return nil, err
	}
	if a.State != store.ArtifactAttached {
		return nil, protocol.NewError(protocol.CodeNotFound, "")
	}
	if a.Missing || !s.available(a.StoredPath) {
		return nil, protocol.NewError(protocol.CodeNotFound, "成果文件缺失")
	}
	return &protocol.ItemsArtifactPathResult{Path: a.StoredPath, OpenPolicy: a.OpenPolicy}, nil
}
