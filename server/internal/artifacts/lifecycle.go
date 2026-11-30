package artifacts

import (
	"context"
	"errors"
	"strings"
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
	if err != nil || !regularFile(final) {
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
		a.State, a.OrphanedAt = store.ArtifactCommitted, nil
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

// orphanDeadline 返回作废成果可以物理删除的时间（AM-006 P01-3）。OrphanedAt 缺失时按 CreatedAt 计。
func (s *Service) orphanDeadline(a *store.Artifact) time.Time {
	at := a.CreatedAt
	if a.OrphanedAt != nil {
		at = *a.OrphanedAt
	}
	return at.Add(time.Duration(s.core.Config.UndoWindowMS)*time.Millisecond + OrphanGrace)
}

func (s *Service) expireUploads(ctx context.Context, tx store.WriteTx, now time.Time) error {
	// 先删先前事务已提交登记的文件，再登记本轮的（§13.4 删除顺序：提交之后才删文件）。
	if _, err := s.flushDeletions(ctx, tx); err != nil {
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
	if err := s.orphanEnded(tx, now); err != nil {
		return err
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

// flushDeletions 删除待删除表里、已经由先前事务提交的文件（§13.4 删除顺序：提交之后才删文件）。
// 同一个写事务里刚登记的（例如同一次巡检里保留期清理登记的）不在已提交快照里，这次不删，留到下次：
// 否则这个事务回滚时，记录恢复了，文件却已经没了。已提交快照用独立的只读连接读取（store.Read 不等待写入通道）。
// 只删数据目录之内的路径；之外的登记直接清掉、不碰文件。删除失败（不是“不存在”）的留到下次。返回清掉的条数。
func (s *Service) flushDeletions(ctx context.Context, tx store.WriteTx) (int, error) {
	var committed []string
	if err := s.core.Store.Read(ctx, func(r store.ReadTx) error {
		var err error
		committed, err = r.PendingFileDeletions()
		return err
	}); err != nil {
		return 0, err
	}
	pending, err := tx.PendingFileDeletions()
	if err != nil {
		return 0, err
	}
	still := make(map[string]bool, len(pending))
	for _, p := range pending {
		still[p] = true
	}
	n := 0
	for _, p := range committed {
		if !still[p] {
			continue // 本事务里已经清掉
		}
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
		n, err := s.flushDeletions(ctx, tx)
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
