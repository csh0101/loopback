package artifacts

import (
	"context"
	"errors"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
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
			a.State != store.ArtifactCommitted || a.Missing {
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
		a.State, a.OrphanedAt = store.ArtifactAttached, nil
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
	if u.CommittedArtifactID == "" && u.PartPath != "" {
		return tx.QueueFileDeletion(u.PartPath)
	}
	return nil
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
		a.State, a.OrphanedAt = store.ArtifactCommitted, nil
		if err := tx.UpdateArtifact(a); err != nil {
			return err
		}
	}
	return nil
}

// orphanDeadline 返回作废成果可以物理删除的时间（AM-006 P01-3）。OrphanedAt 缺失时按 CreatedAt 计。
func (s *Service) orphanDeadline(a *store.Artifact) time.Time {
	at := a.CreatedAt
	if a.OrphanedAt != nil {
		at = *a.OrphanedAt
	}
	return at.Add(time.Duration(s.core.Config.UndoWindowMS)*time.Millisecond + OrphanGrace)
}

func (s *Service) expireUploads(_ context.Context, tx store.WriteTx, now time.Time) error {
	// 先删上一轮（已提交事务）登记的文件，再登记本轮的（§13.4 删除顺序：提交之后才删文件）。
	if _, err := s.flushDeletions(tx); err != nil {
		return err
	}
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
	arts, err := tx.ListArtifacts(store.ArtifactQuery{States: []store.ArtifactState{store.ArtifactOrphaned}})
	if err != nil {
		return err
	}
	for _, a := range arts {
		if now.Before(s.orphanDeadline(a)) {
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

// flushDeletions 删除待删除表里的文件（§13.4）。只删数据目录之内的路径；之外的登记直接清掉、不碰文件。
// 删除失败（不是“不存在”）的留到下次。返回清掉的条数。
func (s *Service) flushDeletions(tx store.WriteTx) (int, error) {
	paths, err := tx.PendingFileDeletions()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, p := range paths {
		if within(s.dataDir, p) {
			if err := removeFile(p); err != nil {
				continue
			}
			if within(s.artifactsDir(), p) {
				pruneEmptyDirs(s.artifactsDir(), filepathDir(p))
			}
		}
		if err := tx.ClearFileDeletion(p); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// errNoChange 让没有任何数据库改动的系统事务回滚，避免空推进 event_cursor。
var errNoChange = errors.New("artifacts: no change")

func (s *Service) deletePendingFiles(ctx context.Context) error {
	_, err := s.core.Write(ctx, func(tx store.WriteTx) error {
		n, err := s.flushDeletions(tx)
		if err != nil {
			return err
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
	if a.Missing || !within(s.artifactsDir(), a.StoredPath) || !regularFile(a.StoredPath) {
		return nil, protocol.NewError(protocol.CodeNotFound, "成果文件缺失")
	}
	return &protocol.ItemsArtifactPathResult{Path: a.StoredPath, OpenPolicy: a.OpenPolicy}, nil
}
