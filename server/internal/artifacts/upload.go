package artifacts

import (
	"context"
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// ---- 字段级校验（SPEC §5.10 第 5 级；rpc 的 Validate 复用，结果不进幂等缓存） ----

// ValidateBegin 校验 artifacts.begin 的字段（SPEC §6.5.2、§5.10 第 5 级）：task_id 三种写法之一、lease 非空、
// size ≥ 0、sha256 为 64 位十六进制。单个文件上限属于资源检查（第 13 级），在 Begin 里报 ARTIFACT_TOO_LARGE。
func ValidateBegin(p *protocol.ArtifactsBeginParams) error {
	if _, err := protocol.ParseItemID(p.TaskID); err != nil {
		return protocol.BadRequest("task_id", "任务编号不合法")
	}
	if p.Lease == "" {
		return protocol.BadRequest("lease", "缺少 lease")
	}
	if p.Size < 0 {
		return protocol.BadRequest("size", "size 不能为负")
	}
	if !isSHA256Hex(p.SHA256) {
		return protocol.BadRequest("sha256", "sha256 应为 64 位十六进制")
	}
	return nil
}

// ValidateChunk 校验 artifacts.chunk 的字段（SPEC §6.5.2）：upload_id、lease 非空，offset ≥ 0，
// data 是标准 base64，解码后 1..artifacts.chunk_bytes 字节。返回解码后的数据。
func ValidateChunk(cfg config.Static, p *protocol.ArtifactsChunkParams) ([]byte, error) {
	if p.UploadID == "" {
		return nil, protocol.BadRequest("upload_id", "缺少 upload_id")
	}
	if p.Lease == "" {
		return nil, protocol.BadRequest("lease", "缺少 lease")
	}
	if p.Offset < 0 {
		return nil, protocol.BadRequest("offset", "offset 不能为负")
	}
	if max := config.Base64Len(int64(chunkBytes(cfg))); int64(len(p.Data)) > max {
		return nil, protocol.BadRequest("data", "数据块超过 chunk_bytes")
	}
	data, err := base64.StdEncoding.DecodeString(p.Data)
	if err != nil {
		return nil, protocol.BadRequest("data", "data 不是合法的 base64")
	}
	if len(data) == 0 || len(data) > chunkBytes(cfg) {
		return nil, protocol.BadRequest("data", "数据块大小不合法")
	}
	return data, nil
}

// ValidateCommit 校验 artifacts.commit 的字段（SPEC §6.5.2）。
func ValidateCommit(p *protocol.ArtifactsCommitParams) error {
	if p.UploadID == "" {
		return protocol.BadRequest("upload_id", "缺少 upload_id")
	}
	if p.Lease == "" {
		return protocol.BadRequest("lease", "缺少 lease")
	}
	return nil
}

// ValidatePath 校验 items.artifact_path 的字段（SPEC §6.5.4）。
func ValidatePath(p *protocol.ItemsArtifactPathParams) error {
	if p.ArtifactID == "" {
		return protocol.BadRequest("artifact_id", "缺少 artifact_id")
	}
	return nil
}

func chunkBytes(cfg config.Static) int {
	if cfg.ArtifactsChunkBytes > 0 {
		return cfg.ArtifactsChunkBytes
	}
	return config.Defaults().ArtifactsChunkBytes
}

func isSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// ---- 持有者检查 ----

// heldItem 按 §5.10 的顺序检查：可见性（NOT_FOUND）→ 持有（TASK_NOT_HELD）。有效租约意味着事项处于
// in_progress 或 waiting_input（含搁置中的这两种，I-2）。
func (s *Service) heldItem(ctx context.Context, tx store.ReadTx, p core.Principal, taskID, lease string) (*store.Item, error) {
	if p.Role != protocol.RoleAgent || p.Client == nil {
		return nil, protocol.NewError(protocol.CodeForbidden, "")
	}
	item, err := s.core.Visibility.GetVisible(ctx, tx, p, taskID, lease)
	if err != nil {
		return nil, err
	}
	if err := s.core.Leases.Check(ctx, tx, item, p, lease, false); err != nil {
		return nil, err
	}
	return item, nil
}

// heldUpload 取调用方自己的上传记录及其事项；别人的上传与不存在一样返回 NOT_FOUND（§5.11）。
// 上传属于更早的领取代数时返回 ARTIFACT_INVALID（§6.5.2 上传绑定 claim_gen）。
func (s *Service) heldUpload(ctx context.Context, tx store.ReadTx, p core.Principal, uploadID, lease string) (*store.Upload, *store.Item, error) {
	if p.Role != protocol.RoleAgent || p.Client == nil {
		return nil, nil, protocol.NewError(protocol.CodeForbidden, "")
	}
	u, err := tx.Upload(uploadID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && u.ClientID != p.ClientID()) {
		return nil, nil, protocol.NewError(protocol.CodeNotFound, "")
	}
	if err != nil {
		return nil, nil, err
	}
	item, err := s.heldItem(ctx, tx, p, protocol.FormatItemID(u.ItemSeq), lease)
	if err != nil {
		return nil, nil, err
	}
	if u.ClaimGen != item.ClaimGen {
		return nil, nil, errInvalid("上传属于更早的一次领取")
	}
	if !within(s.uploadsDir(), u.PartPath) {
		return nil, nil, errInvalid("上传路径不合法")
	}
	return u, item, nil
}

// ---- 方法实现 ----

func (s *Service) begin(ctx context.Context, tx store.WriteTx, p core.Principal, in *protocol.ArtifactsBeginParams) (*protocol.ArtifactsBeginResult, error) {
	if err := ValidateBegin(in); err != nil {
		return nil, err
	}
	item, err := s.heldItem(ctx, tx, p, in.TaskID, in.Lease)
	if err != nil {
		return nil, err
	}
	cfg := s.core.Config
	if in.Size > cfg.ArtifactsMaxFileBytes {
		return nil, errTooLarge("单个文件超过上限")
	}
	pending, err := tx.PendingBytes(p.ClientID())
	if err != nil {
		return nil, err
	}
	if pending > cfg.ArtifactsMaxPendingBytesPerCl-in.Size {
		return nil, protocol.NewError(protocol.CodeQuotaExceeded, "")
	}
	id := s.core.NewID(uploadPrefix)
	u := &store.Upload{ID: id, ItemSeq: item.Seq, ClaimGen: item.ClaimGen, ClientID: p.ClientID(),
		Name: NormalizeFileName(in.Name), Size: in.Size, SHA256: strings.ToLower(in.SHA256), ExecBit: in.ExecBit,
		PartPath: s.partPath(id), CreatedAt: s.core.Clock.Now()}
	if err := tx.InsertUpload(u); err != nil {
		return nil, err
	}
	return &protocol.ArtifactsBeginResult{UploadID: id, ChunkBytes: chunkBytes(cfg)}, nil
}

func (s *Service) chunk(ctx context.Context, tx store.WriteTx, p core.Principal, in *protocol.ArtifactsChunkParams) (*protocol.ArtifactsChunkResult, error) {
	data, err := ValidateChunk(s.core.Config, in)
	if err != nil {
		return nil, err
	}
	u, _, err := s.heldUpload(ctx, tx, p, in.UploadID, in.Lease)
	if err != nil {
		return nil, err
	}
	if u.CommittedArtifactID != "" {
		return nil, errInvalid("上传已经提交")
	}
	if in.Offset != u.Received {
		return nil, protocol.BadRequest("offset", "offset 应等于已收到的字节数").WithDetail("received", u.Received)
	}
	if int64(len(data)) > u.Size-u.Received {
		return nil, errInvalid("数据超过声明的大小")
	}
	if err := os.MkdirAll(s.uploadsDir(), dirPerm); err != nil {
		return nil, fsErr(err)
	}
	if err := writeChunk(u.PartPath, u.Received, data); err != nil {
		return nil, err
	}
	u.Received += int64(len(data))
	if err := tx.UpdateUpload(u); err != nil {
		return nil, err
	}
	return &protocol.ArtifactsChunkResult{Received: u.Received}, nil
}

func (s *Service) commit(ctx context.Context, tx store.WriteTx, p core.Principal, in *protocol.ArtifactsCommitParams) (*protocol.ArtifactsCommitResult, error) {
	if err := ValidateCommit(in); err != nil {
		return nil, err
	}
	u, item, err := s.heldUpload(ctx, tx, p, in.UploadID, in.Lease)
	if err != nil {
		return nil, err
	}
	if u.CommittedArtifactID != "" {
		// 换了 request_id 再次 commit：成果仍可用就返回同一个 ID。
		a, err := tx.Artifact(u.CommittedArtifactID)
		if err == nil && (a.State == store.ArtifactCommitted || a.State == store.ArtifactAttached) {
			return &protocol.ArtifactsCommitResult{ArtifactID: a.ID}, nil
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		return nil, errInvalid("成果已作废")
	}
	if u.Received != u.Size {
		return nil, errInvalid("数据还没有收完")
	}
	artID := artifactPrefix + strings.TrimPrefix(u.ID, uploadPrefix)
	final, err := s.finalPath(item, artID, u.Name)
	if err != nil {
		return nil, err
	}
	now := s.core.Clock.Now()
	_, partErr := os.Lstat(u.PartPath)
	switch {
	case partErr == nil:
		if err := s.verifyAndFinalize(u, final, now); err != nil {
			return nil, err
		}
	case !errors.Is(partErr, fs.ErrNotExist):
		return nil, partErr
	default:
		if _, err := os.Lstat(final); err == nil {
			// 上次 commit 已重命名但事务没提交（§13.3 两阶段写入）：最终文件仍在，校验后补写记录。
			if err := verify(final, u); err != nil {
				return nil, err
			}
		} else if u.Size == 0 {
			if err := os.MkdirAll(s.uploadsDir(), dirPerm); err != nil {
				return nil, fsErr(err)
			}
			if err := writeEmpty(u.PartPath); err != nil {
				return nil, err
			}
			if err := s.verifyAndFinalize(u, final, now); err != nil {
				return nil, err
			}
		} else {
			return nil, errInvalid("上传数据已丢失，请重新上传")
		}
	}
	uti := UTIForName(u.Name)
	a := &store.Artifact{ID: artID, ItemSeq: item.Seq, Round: item.Round, ClaimGen: item.ClaimGen,
		UploaderClientID: u.ClientID, Name: u.Name, Size: u.Size, SHA256: u.SHA256, UTI: uti, ExecBit: u.ExecBit,
		OpenPolicy: OpenPolicyFor(uti, u.ExecBit), StoredPath: final, State: store.ArtifactCommitted, CreatedAt: now}
	if err := tx.InsertArtifact(a); err != nil {
		return nil, err
	}
	u.CommittedArtifactID = artID
	if err := tx.UpdateUpload(u); err != nil {
		return nil, err
	}
	return &protocol.ArtifactsCommitResult{ArtifactID: artID}, nil
}

func (s *Service) verifyAndFinalize(u *store.Upload, final string, now time.Time) error {
	if err := verify(u.PartPath, u); err != nil {
		return err
	}
	return finalize(u.PartPath, final, now)
}

// verify 校验文件大小与 sha256（§13.3 第 1 步）。
func verify(path string, u *store.Upload) error {
	sum, n, err := hashFile(path)
	if err != nil {
		return err
	}
	if n != u.Size {
		return errInvalid("文件大小与声明不符")
	}
	if sum != u.SHA256 {
		return errInvalid("sha256 与声明不符")
	}
	return nil
}

func writeEmpty(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, partPerm)
	if err != nil {
		return fsErr(err)
	}
	return fsErr(f.Close())
}
