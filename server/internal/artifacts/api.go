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
	return s.begin(ctx, tx, p, in)
}

// Chunk 实现 artifacts.chunk：offset 必须等于已收到的字节数，否则 BAD_REQUEST(field=offset，details.received)；
// 超过声明大小返回 ARTIFACT_INVALID（§6.5.2）。数据追加到 <data_dir>/uploads/<upload_id>.part（§13.3）。
func (s *Service) Chunk(ctx context.Context, tx store.WriteTx, p core.Principal, in *protocol.ArtifactsChunkParams) (*protocol.ArtifactsChunkResult, error) {
	return s.chunk(ctx, tx, p, in)
}

// Commit 实现 artifacts.commit：校验大小与 sha256，fsync、加 quarantine、改为 0400 后重命名，
// 在同一个写事务里写记录 state=committed（§13.3 两阶段写入）。成果 ID 与上传 ID 共用同一个 ULID，
// 重命名之后事务未提交时，重试 commit 会校验已落盘的最终文件并补写记录；进程中断则由 Reconcile 删除孤儿文件（D-07）。
func (s *Service) Commit(ctx context.Context, tx store.WriteTx, p core.Principal, in *protocol.ArtifactsCommitParams) (*protocol.ArtifactsCommitResult, error) {
	return s.commit(ctx, tx, p, in)
}

// Path 实现 items.artifact_path（§6.5.4）：只返回已挂接成果的本地绝对路径与 open_policy；
// 不存在、未挂接或文件缺失（§16 F14）时返回 NOT_FOUND。
func (s *Service) Path(ctx context.Context, tx store.ReadTx, in *protocol.ItemsArtifactPathParams) (*protocol.ItemsArtifactPathResult, error) {
	return s.path(ctx, tx, in)
}

// Attach 实现 core.ArtifactHooks（§18.5）。
func (s *Service) Attach(ctx context.Context, tx store.WriteTx, item *store.Item, clientID string, ids []string) ([]*store.Artifact, error) {
	return s.attach(ctx, tx, item, clientID, ids)
}

// DropUnattached 实现 core.ArtifactHooks（§13.3 清理）。
func (s *Service) DropUnattached(ctx context.Context, tx store.WriteTx, item *store.Item, claimGen int64) error {
	return s.dropUnattached(ctx, tx, item, claimGen)
}

// RestoreOrphaned 实现 core.ArtifactHooks（AM-008：撤销时恢复 orphaned 成果）。
func (s *Service) RestoreOrphaned(ctx context.Context, tx store.WriteTx, item *store.Item, claimGen int64) error {
	return s.restoreOrphaned(ctx, tx, item, claimGen)
}

// Reconcile 在服务启动时对账：有文件没记录的删文件，有记录没文件的标缺失（§13.3、F14、D-07）；
// 同时清理待删除表、过期上传与没有记录的 .part 文件。整个过程在一个写事务里完成。
func (s *Service) Reconcile(ctx context.Context) error {
	return s.reconcile(ctx)
}

// ExpireUploads 由计时器在巡检事务里调用（§18.7、timers.UploadExpirer）：先删上一轮已提交登记的待删除文件；
// 再删除超过 UploadExpiry 未 commit 的上传（§13.3、F2）；最后把过了 OrphanedAt + undo.window_ms + 60 秒的
// orphaned 成果删除记录、文件进入待删除表（AM-002 P00-21、AM-006 P01-3），文件在下一次调用时删除。
func (s *Service) ExpireUploads(ctx context.Context, tx store.WriteTx, now time.Time) error {
	return s.expireUploads(ctx, tx, now)
}

// DeletePendingFiles 在提交之后删除待删除表里的文件；失败的留到下次（§13.4 删除顺序）。
func (s *Service) DeletePendingFiles(ctx context.Context) error {
	return s.deletePendingFiles(ctx)
}

// NormalizeFileName 按 §4.2 规范化文件名：只取 basename；去掉 /、:、NUL 和控制字符；
// UTF-8 不超过 120 字节，截断时保留扩展名；结果为空时用 artifact。
func NormalizeFileName(name string) string { return normalizeFileName(name) }

// OpenPolicyFor 按 UTI 白名单和执行位计算打开策略（§13.3、§17.5）。
func OpenPolicyFor(uti string, execBit bool) protocol.OpenPolicy { return openPolicyFor(uti, execBit) }

var _ core.ArtifactHooks = (*Service)(nil)
