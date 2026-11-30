package artifacts

import (
	"context"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// UploadExpiry：1 小时内没有 commit 的上传被删除（§13.3、F2）。
const UploadExpiry = time.Hour

// PreviewUTIs 是可预览的 UTI 白名单（含子类型，§13.3）。
var PreviewUTIs = []string{
	"public.plain-text", "public.json", "net.daringfireball.markdown", "public.image",
	"com.adobe.pdf", "public.movie", "public.audio",
}

// Service 是成果仓库。目录：<data_dir>/uploads、<data_dir>/artifacts（§13.3）。只有 loopbackd 写入（§3.1）。
type Service struct {
	core    *core.Core
	dataDir string
}

// New 构造成果仓库。
func New(c *core.Core, dataDir string) *Service { return &Service{core: c, dataDir: dataDir} }

// Begin 实现 artifacts.begin：校验 lease 与 claim_gen、单文件上限、预占配额（QUOTA_EXCEEDED），建上传记录（§6.5.2）。
func (s *Service) Begin(ctx context.Context, tx store.WriteTx, p core.Principal, in *protocol.ArtifactsBeginParams) (*protocol.ArtifactsBeginResult, error) {
	return nil, protocol.ErrNotImplemented("artifacts.Begin")
}

// Chunk 实现 artifacts.chunk：offset 必须等于已收到的字节数（§6.5.2）。
func (s *Service) Chunk(ctx context.Context, tx store.WriteTx, p core.Principal, in *protocol.ArtifactsChunkParams) (*protocol.ArtifactsChunkResult, error) {
	return nil, protocol.ErrNotImplemented("artifacts.Chunk")
}

// Commit 实现 artifacts.commit：校验大小与 sha256，fsync 后重命名，写记录 state=committed，0400 与 quarantine（§13.3）。
func (s *Service) Commit(ctx context.Context, tx store.WriteTx, p core.Principal, in *protocol.ArtifactsCommitParams) (*protocol.ArtifactsCommitResult, error) {
	return nil, protocol.ErrNotImplemented("artifacts.Commit")
}

// Path 实现 items.artifact_path（§6.5.4）。
func (s *Service) Path(ctx context.Context, tx store.ReadTx, in *protocol.ItemsArtifactPathParams) (*protocol.ItemsArtifactPathResult, error) {
	return nil, protocol.ErrNotImplemented("artifacts.Path")
}

// Attach 实现 core.ArtifactHooks（§18.5）。
func (s *Service) Attach(ctx context.Context, tx store.WriteTx, item *store.Item, clientID string, ids []string) ([]*store.Artifact, error) {
	return nil, protocol.ErrNotImplemented("artifacts.Attach")
}

// DropUnattached 实现 core.ArtifactHooks（§13.3 清理）。
func (s *Service) DropUnattached(ctx context.Context, tx store.WriteTx, item *store.Item, claimGen int64) error {
	return protocol.ErrNotImplemented("artifacts.DropUnattached")
}

// RestoreOrphaned 实现 core.ArtifactHooks（AM-008：撤销时恢复 orphaned 成果）。
func (s *Service) RestoreOrphaned(ctx context.Context, tx store.WriteTx, item *store.Item, claimGen int64) error {
	return protocol.ErrNotImplemented("artifacts.RestoreOrphaned")
}

// Reconcile 在服务启动时对账：有文件没记录的删文件，有记录没文件的标缺失（§13.3、F14、D-07）。
func (s *Service) Reconcile(ctx context.Context) error {
	return protocol.ErrNotImplemented("artifacts.Reconcile")
}

// ExpireUploads 删除超过 UploadExpiry 未 commit 的上传（计时器调用，§18.7）。
func (s *Service) ExpireUploads(ctx context.Context, tx store.WriteTx, now time.Time) error {
	return protocol.ErrNotImplemented("artifacts.ExpireUploads")
}

// DeletePendingFiles 在提交之后删除待删除表里的文件；失败的留到下次（§13.4 删除顺序）。
func (s *Service) DeletePendingFiles(ctx context.Context) error {
	return protocol.ErrNotImplemented("artifacts.DeletePendingFiles")
}

// NormalizeFileName 按 §4.2 规范化文件名：只取 basename；去掉 /、:、NUL 和控制字符；
// UTF-8 不超过 120 字节，截断时保留扩展名；结果为空时用 artifact。
func NormalizeFileName(name string) string { return "" }

// OpenPolicyFor 按 UTI 白名单和执行位计算打开策略（§13.3、§17.5）。
func OpenPolicyFor(uti string, execBit bool) protocol.OpenPolicy { return protocol.OpenRevealOnly }

var _ core.ArtifactHooks = (*Service)(nil)
