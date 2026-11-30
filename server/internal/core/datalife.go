package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func init() {
	newDataLife = func(c *Core) DataLife { return &dataLife{c: c, exports: map[string]*exportEntry{}} }
}

// 归档、导出与清除的常量（SPEC §6.5.4、§13.4、§14.1、AM-006 P06-4）。
const (
	// ArchiveDefaultLimit 是 items.archive 不带 limit 时的页大小；limit 取值 1–200（§6.5.4）。
	ArchiveDefaultLimit = 50
	ArchiveMaxLimit     = 200
	// MaxOutLineBytes 是服务端发出的单行上限的协议默认值（§6.1、AM-006 P06-4）：实际上限取它与 rpc.max_line_bytes 的较小值。
	MaxOutLineBytes = 1 << 20
	// ResponseReserve 是一行里除业务载荷之外的信封部分的预留（信封 id 最长 128 字节，转义后最多约 6 倍，另加字段名与游标）。
	ResponseReserve = 4096
	// ExportMaxChunkBytes 是导出单片文本转义后的上限，与快照分片同一预算（§6.6、§14.1）。
	ExportMaxChunkBytes = protocol.SnapshotMaxChunkBytes
	// ExportCacheTTL 是导出快照在服务端保留的时长（从最后一次取片起算）。
	ExportCacheTTL = 10 * time.Minute
	// exportCacheMax 是同时保留的导出快照数量上限，超出时淘汰最久未取片的。
	exportCacheMax = 4
	// ExportFormat、ExportVersion 是导出文件的格式标识（§13.4）。
	ExportFormat  = "loopback-export"
	ExportVersion = 2
)

// 保留期清理的固定期限（SPEC §13.4）。
const (
	RetentionResolvedAge   = 7 * 24 * time.Hour  // resolved 提醒
	RetentionEventLogAge   = 30 * 24 * time.Hour // 活动记录
	RetentionIdempotentAge = 24 * time.Hour      // 幂等记录
	RetentionAgentEventAge = 24 * time.Hour      // agent_events
	RetentionNotifyAge     = 7 * 24 * time.Hour  // 通知意图
	RetentionNotifyKeep    = 1000                // 通知意图最多保留条数（§12.4）
	RetentionHour          = 3                   // 每天本地时间 03:30
	RetentionMinute        = 30
)

// OutLineLimit 返回服务端发出的单行上限 min(rpc.max_line_bytes, 1 MiB)（SPEC §6.1、AM-006 P06-4）。
func OutLineLimit(cfg config.Static) int {
	n := cfg.RPCMaxLineBytes
	if n <= 0 || n > MaxOutLineBytes {
		n = MaxOutLineBytes
	}
	return n
}

// EffectiveSettings 返回完整的用户设置：数据库里已存的合法值覆盖默认值（SPEC §14.2）。
func EffectiveSettings(tx store.ReadTx) (protocol.Settings, error) {
	cur, err := tx.Settings()
	if err != nil {
		return nil, err
	}
	merged, perr := config.ValidateSettings(cur, nil)
	if perr != nil {
		// 已存值都被逐键过滤过，只有跨字段约束可能失败（库被外部改坏）：退回默认值，保证返回一份合法设置。
		return config.DefaultSettings(), nil
	}
	return merged, nil
}

// dataLife 实现 DataLife（SPEC §6.5.4 items.archive、data.export、data.clear，§13.4）。
type dataLife struct {
	c *Core

	mu      sync.Mutex
	exports map[string]*exportEntry
}

type exportEntry struct {
	text    string
	expires time.Time
}

func errBadField(field, msg string) error { return protocol.BadRequest(field, msg) }

// ValidateArchiveParams 是 items.archive 的第 5 级校验（SPEC §6.5.4）：limit 1–200，before.seq ≥ 1。
func ValidateArchiveParams(in *protocol.ItemsArchiveParams) error {
	if in.Limit != nil && (*in.Limit < 1 || *in.Limit > ArchiveMaxLimit) {
		return errBadField("limit", "limit 应为 1–200")
	}
	if in.Before != nil && in.Before.Seq < 1 {
		return errBadField("before", "before 不合法")
	}
	return nil
}

// Archive 实现 items.archive（SPEC §6.5.4、§11.6）：已闭环事项按 (closed_at desc, seq desc) 分页。
// 一页序列化后超出发出行上限时提前截断，并用 next 指向下一页（§6.1 MUST NOT 发出超限的行）。
func (d *dataLife) Archive(ctx context.Context, tx store.ReadTx, in *protocol.ItemsArchiveParams) (*protocol.ItemsArchiveResult, error) {
	if err := ValidateArchiveParams(in); err != nil {
		return nil, err
	}
	limit := ArchiveDefaultLimit
	if in.Limit != nil {
		limit = *in.Limit
	}
	q := store.ItemQuery{States: []protocol.State{protocol.StateDone}, OrderByClosedDesc: true, Limit: limit + 1, ArchiveBefore: in.Before}
	items, err := tx.ListItems(q)
	if err != nil {
		return nil, err
	}
	budget := OutLineLimit(d.c.Config) - ResponseReserve
	res := &protocol.ItemsArchiveResult{Items: protocol.List[protocol.ItemView]{}}
	used := 0
	truncated := len(items) > limit
	if truncated {
		items = items[:limit]
	}
	for i, it := range items {
		v, err := d.c.Views.ItemView(ctx, tx, it, false)
		if err != nil {
			return nil, err
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		if used+len(b)+1 > budget {
			if i == 0 {
				return nil, protocol.NewError(protocol.CodeInternal, "事项过大，无法返回")
			}
			truncated = true
			items = items[:i]
			break
		}
		used += len(b) + 1
		res.Items = append(res.Items, v)
	}
	if truncated && len(items) > 0 {
		last := items[len(items)-1]
		if last.ClosedAt != nil {
			res.Next = &protocol.ArchiveCursor{ClosedAt: protocol.NewTime(*last.ClosedAt), Seq: last.Seq}
		}
	}
	return res, nil
}

// ---- 导出（SPEC §13.4） ----

// ExportItem 是导出文件里的一个事项：ItemView（带时间线）加上全部轮次的问答与提交（§13.4）。
type ExportItem struct {
	protocol.ItemView
	Exchanges   protocol.List[protocol.Exchange]   `json:"exchanges"`
	Submissions protocol.List[protocol.Submission] `json:"submissions"`
}

// ExportClient 是导出文件里的客户端（§13.4：{name, display_name, kind, state}，不含 token）。
type ExportClient struct {
	Name        string               `json:"name"`
	DisplayName string               `json:"display_name"`
	Kind        protocol.ClientKind  `json:"kind"`
	State       protocol.ClientState `json:"state"`
}

// ExportSource 是导出文件里的来源（§13.4：{id, type, display_name, config}，config 不含密钥与配对码）。
type ExportSource struct {
	ID          string              `json:"id"`
	Type        protocol.SourceType `json:"type"`
	DisplayName string              `json:"display_name"`
	Config      protocol.Object     `json:"config"`
}

// ExportDocument 是导出文件的完整结构（SPEC §13.4）。
type ExportDocument struct {
	Format     string                        `json:"format"`
	Version    int                           `json:"version"`
	ExportedAt protocol.Time                 `json:"exported_at"`
	Items      protocol.List[ExportItem]     `json:"items"`
	Clients    protocol.List[ExportClient]   `json:"clients"`
	Sources    protocol.List[ExportSource]   `json:"sources"`
	Routes     protocol.List[protocol.Route] `json:"routes"`
	Settings   protocol.Settings             `json:"settings"`
}

// exportSecretKey 报告来源 config 的键是否不得导出（§13.4：不含 token、密钥、配对码）。
func exportSecretKey(k string) bool {
	k = strings.ToLower(k)
	for _, bad := range []string{"secret", "token", "password", "pairing_code", "reissue", "code_hash"} {
		if strings.Contains(k, bad) {
			return true
		}
	}
	return false
}

func exportConfig(o protocol.Object) protocol.Object {
	out := protocol.Object{}
	for k, v := range o {
		if exportSecretKey(k) {
			continue
		}
		if m, ok := v.(map[string]any); ok {
			v = map[string]any(exportConfig(m))
		}
		out[k] = v
	}
	return out
}

// BuildExport 在一个只读事务里生成完整的导出文档（SPEC §13.4）。不含成果文件本身、token、密钥、配对码。
func BuildExport(ctx context.Context, c *Core, tx store.ReadTx) (*ExportDocument, error) {
	doc := &ExportDocument{Format: ExportFormat, Version: ExportVersion, ExportedAt: protocol.NewTime(c.Clock.Now()),
		Items: protocol.List[ExportItem]{}, Clients: protocol.List[ExportClient]{}, Sources: protocol.List[ExportSource]{}}
	items, err := tx.ListItems(store.ItemQuery{})
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		v, err := c.Views.ItemView(ctx, tx, it, true)
		if err != nil {
			return nil, err
		}
		ei := ExportItem{ItemView: v, Exchanges: protocol.List[protocol.Exchange]{}, Submissions: protocol.List[protocol.Submission]{}}
		exs, err := tx.Exchanges(it.Seq, 0)
		if err != nil {
			return nil, err
		}
		for _, e := range exs {
			ei.Exchanges = append(ei.Exchanges, exportExchange(e))
		}
		subs, err := tx.Submissions(it.Seq, 0)
		if err != nil {
			return nil, err
		}
		for _, s := range subs {
			sv, err := exportSubmission(ctx, c, tx, s)
			if err != nil {
				return nil, err
			}
			ei.Submissions = append(ei.Submissions, sv)
		}
		doc.Items = append(doc.Items, ei)
	}
	clients, err := tx.ListClients(store.ClientQuery{})
	if err != nil {
		return nil, err
	}
	for _, cl := range clients {
		if cl.State == protocol.ClientRemoved {
			continue
		}
		doc.Clients = append(doc.Clients, ExportClient{Name: cl.Name, DisplayName: cl.DisplayName, Kind: cl.Kind, State: cl.State})
	}
	sources, err := tx.ListSources()
	if err != nil {
		return nil, err
	}
	for _, s := range sources {
		sv, err := c.Views.SourceView(ctx, tx, s)
		if err != nil {
			return nil, err
		}
		doc.Sources = append(doc.Sources, ExportSource{ID: s.ID, Type: s.Type, DisplayName: s.DisplayName, Config: exportConfig(sv.Config)})
	}
	routes, err := tx.Routes()
	if err != nil {
		return nil, err
	}
	doc.Routes = protocol.List[protocol.Route](routes)
	if doc.Settings, err = EffectiveSettings(tx); err != nil {
		return nil, err
	}
	return doc, nil
}

func exportExchange(e store.Exchange) protocol.Exchange {
	out := protocol.Exchange{Round: e.Round, Seq: e.Seq, Question: e.Question, Choices: protocol.List[string](slices.Clone(e.Choices)),
		AskedAt: protocol.NewTime(e.AskedAt), Answer: e.Answer, Withdrawn: e.Withdrawn}
	if e.AnsweredAt != nil {
		out.AnsweredAt = protocol.TimePtr(*e.AnsweredAt)
	}
	return out
}

func exportSubmission(ctx context.Context, c *Core, tx store.ReadTx, s store.Submission) (protocol.Submission, error) {
	out := protocol.Submission{Round: s.Round, Summary: s.Summary, SubmittedAt: protocol.NewTime(s.SubmittedAt),
		Artifacts: protocol.List[protocol.ArtifactMeta]{}}
	if s.SubmittedBy != "" {
		ref, err := c.Views.ClientRef(ctx, tx, s.SubmittedBy)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return out, err
		}
		if ref != nil {
			out.By = *ref
		} else {
			out.By = protocol.ClientRef{ID: s.SubmittedBy, Removed: true}
		}
	}
	for _, id := range s.ArtifactIDs {
		a, err := tx.Artifact(id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return out, err
		}
		out.Artifacts = append(out.Artifacts, protocol.ArtifactMeta{ID: a.ID, Round: a.Round, Name: a.Name, Size: a.Size,
			SHA256: a.SHA256, UTI: a.UTI, OpenPolicy: a.OpenPolicy, Missing: a.Missing})
	}
	return out, nil
}

// MarshalExport 把导出文档序列化为紧凑的 JSON 文本（不转义 HTML 字符，便于用户阅读）。
func MarshalExport(doc *ExportDocument) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// JSONStringLen 返回 s 作为 JSON 字符串值被 encoding/json（HTML 转义开启）编码后的字节数，不含两侧引号。
// 用于让导出分片在转义后仍不超过行长预算（§6.1、§14.1）。
func JSONStringLen(s string) int {
	n := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		n += jsonRuneLen(r, size)
		i += size
	}
	return n
}

func jsonRuneLen(r rune, size int) int {
	switch {
	case r == utf8.RuneError && size == 1:
		return 3 // 非法字节被替换为 U+FFFD（3 字节）
	case r == '"' || r == '\\' || r == '\n' || r == '\r' || r == '\t':
		return 2
	case r < 0x20 || r == '<' || r == '>' || r == '&' || r == '\u2028' || r == '\u2029':
		return 6
	default:
		return size
	}
}

// ExportChunkBudget 返回导出单片转义后的字节预算（§6.1、§14.1、AM-006 P06-4）。
func ExportChunkBudget(cfg config.Static) int {
	return min(OutLineLimit(cfg), ExportMaxChunkBytes) - ResponseReserve
}

// splitChunk 返回从 off 开始、转义后不超过 budget 字节的最长前缀的结束位置（落在 UTF-8 边界上）。
func splitChunk(s string, off, budget int) int {
	n := 0
	i := off
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		l := jsonRuneLen(r, size)
		if n+l > budget {
			break
		}
		n += l
		i += size
	}
	return i
}

// Export 实现 data.export（SPEC §6.5.4、§13.4）。第一片（cursor 缺省）在本次只读事务里生成完整导出并暂存，
// 之后的分片按游标从暂存的文本里截取，因此拼接结果对应同一个一致的快照。每片序列化后不超过发出行上限。
// 游标未知、过期或格式不对时返回 BAD_REQUEST(field=cursor)。
func (d *dataLife) Export(ctx context.Context, tx store.ReadTx, in *protocol.DataExportParams) (*protocol.DataExportResult, error) {
	now := d.c.Clock.Now()
	var (
		token string
		text  string
		off   int
	)
	if in.Cursor == nil {
		doc, err := BuildExport(ctx, d.c, tx)
		if err != nil {
			return nil, err
		}
		if text, err = MarshalExport(doc); err != nil {
			return nil, err
		}
		if token, err = d.c.RandomToken(16); err != nil {
			return nil, err
		}
	} else {
		tok, offStr, ok := strings.Cut(*in.Cursor, ":")
		o, err := strconv.Atoi(offStr)
		if !ok || err != nil || tok == "" || o <= 0 {
			return nil, errBadField("cursor", "导出游标不合法")
		}
		d.mu.Lock()
		e := d.exports[tok]
		if e == nil || now.After(e.expires) || o > len(e.text) {
			d.mu.Unlock()
			return nil, errBadField("cursor", "导出游标已失效，请重新导出")
		}
		token, text, off = tok, e.text, o
		d.mu.Unlock()
	}
	end := splitChunk(text, off, ExportChunkBudget(d.c.Config))
	if end == off && off < len(text) {
		return nil, protocol.NewError(protocol.CodeInternal, "导出分片预算过小")
	}
	res := &protocol.DataExportResult{Chunk: text[off:end]}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.expireLocked(now)
	if end >= len(text) {
		delete(d.exports, token)
		return res, nil
	}
	e := d.exports[token]
	if e == nil {
		e = &exportEntry{text: text}
		d.exports[token] = e
	}
	// 先续期再淘汰：新导出不能因为到期时间为零而被自己挤掉。
	e.expires = now.Add(ExportCacheTTL)
	d.evictLocked()
	if d.exports[token] == nil {
		return nil, protocol.NewError(protocol.CodeInternal, "导出缓存已满")
	}
	next := token + ":" + strconv.Itoa(end)
	res.Next = &next
	return res, nil
}

func (d *dataLife) expireLocked(now time.Time) {
	for k, e := range d.exports {
		if now.After(e.expires) {
			delete(d.exports, k)
		}
	}
}

func (d *dataLife) evictLocked() {
	for len(d.exports) > exportCacheMax {
		var oldest string
		var at time.Time
		for k, e := range d.exports {
			if oldest == "" || e.expires.Before(at) {
				oldest, at = k, e.expires
			}
		}
		delete(d.exports, oldest)
	}
}

// ---- 清除全部数据（SPEC §13.4） ----

// Clear 实现 data.clear 的数据库部分（SPEC §13.4）：删除全部事项及相关记录、通知意图、活动记录、撤销、幂等、
// agent_events、飞书群索引；保留客户端、来源、路由、设置、凭据、Outbound。然后为仍为 pending 的客户端和
// 仍有异常的来源重新产生提醒。事项序号不重置。文件、备份、日志与 VACUUM 由调用方在提交后完成（PostClear）。
func (d *dataLife) Clear(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.DataClearParams) error {
	if p.Role != protocol.RoleUI {
		return errForbidden()
	}
	if in.Confirm != protocol.DataClearConfirm {
		return errBadField("confirm", "confirm 应为 CLEAR")
	}
	if err := tx.ClearAll(); err != nil {
		return err
	}
	if err := ReraiseAlerts(ctx, d.c, tx); err != nil {
		return err
	}
	return tx.AppendEventLog(d.c.Clock.Now(), "已清除全部数据")
}

// ReraiseAlerts 按当前客户端与来源状态重新产生系统提醒（SPEC §13.4 清除后重新检查、§9.6）：
// pending 的客户端 → CLIENT_APPROVAL；auth_failed 的来源 → SOURCE_AUTH；error、secret_unavailable 的来源 → SOURCE_ERROR。
func ReraiseAlerts(ctx context.Context, c *Core, tx store.WriteTx) error {
	pending, err := tx.ListClients(store.ClientQuery{States: []protocol.ClientState{protocol.ClientPending}})
	if err != nil {
		return err
	}
	for _, cl := range pending {
		kind := "智能体"
		if cl.Kind == protocol.ClientSource {
			kind = "命令行来源"
		}
		msg := kind + " · " + cl.Name + " · " + cl.CreatedAt.In(c.Clock.Location()).Format("01-02 15:04")
		if _, err := c.Transitions.RaiseAlert(ctx, tx, AlertSpec{Code: protocol.AlertClientApproval, SubjectID: cl.ID,
			Title: cl.DisplayName + " 请求接入", Message: msg}); err != nil {
			return err
		}
	}
	sources, err := tx.ListSources()
	if err != nil {
		return err
	}
	for _, s := range sources {
		var spec AlertSpec
		switch s.Status {
		case protocol.SourceAuthFailed:
			meta := "连接器 · 断开期间的消息会在恢复后补齐"
			if s.Type == protocol.SourceTypeCLI {
				meta = "命令行来源"
			}
			spec = AlertSpec{Code: protocol.AlertSourceAuth, SubjectID: s.ID, Title: s.DisplayName + "需要重新授权", Message: meta}
		case protocol.SourceError, protocol.SourceSecretUnavailable:
			spec = AlertSpec{Code: protocol.AlertSourceError, SubjectID: s.ID, Title: s.DisplayName + "需要处理", Message: s.StatusMessage}
		default:
			continue
		}
		if _, err := c.Transitions.RaiseAlert(ctx, tx, spec); err != nil {
			return err
		}
	}
	return nil
}

// ClearDirs 返回「清除全部数据」在提交后要清空的目录（SPEC §13.4）：成果、上传残留。
func ClearDirs(dataDir string) []string {
	return []string{filepath.Join(dataDir, "artifacts"), filepath.Join(dataDir, "uploads")}
}

// PostClear 执行「清除全部数据」提交后的文件部分（SPEC §13.4、AM-011）：成果服务的 DeletePendingFiles、待删除表里的文件、
// 成果与上传目录里早于 clearedAt 的残留、全部备份、调用 purgeLogs 截断日志，最后 wal_checkpoint(TRUNCATE) 与 VACUUM。
// clearedAt 取清除事务开始之前的真实时间：清除之后新写入的成果与上传文件修改时间更晚，不会被误删。
// 只能在清除事务成功提交之后调用（幂等重放不调用）。任一步失败不影响后续步骤，返回第一个错误；
// 待删除表里没删掉的文件留给下次保留期清理重试。
func PostClear(ctx context.Context, c *Core, clearedAt time.Time, purgeLogs func() error) error {
	var first error
	keep := func(err error) {
		if err != nil && first == nil {
			first = err
		}
	}
	DeletePendingArtifactFiles(ctx, c)
	keep(SweepFileDeletions(ctx, c))
	dataDir := c.Config.Paths.DataDir
	if dataDir != "" {
		for _, dir := range ClearDirs(dataDir) {
			keep(removeStaleContents(dir, clearedAt))
		}
		backups := filepath.Join(dataDir, "backups")
		keep(store.RemoveBackups(backups))
		keep(removeContents(backups)) // 备份目录里不属于命名规则的残留（例如中断的备份）也一并删除
	}
	if purgeLogs != nil {
		keep(purgeLogs())
	}
	keep(c.Store.Checkpoint(ctx))
	return first
}

// removeContents 删除 dir 下的全部内容，保留 dir 本身；dir 不存在时视为成功。
func removeContents(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var first error
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		// 成果文件是 0400，目录可能也被收紧；先放宽再删。
		_ = os.Chmod(p, 0o700)
		if err := os.RemoveAll(p); err != nil {
			if chmodTree(p) == nil {
				err = os.RemoveAll(p)
			}
			if err != nil && first == nil {
				first = err
			}
		}
	}
	return first
}

// removeStaleContents 删除 dir 下修改时间早于 cutoff 的文件，以及删空后、原本就早于 cutoff 的子目录；保留 dir 本身。
// 清除事务删除了全部成果与上传记录，所以早于 cutoff 的文件都不再被引用；之后新写入的文件修改时间更晚，保持不动。
func removeStaleContents(dir string, cutoff time.Time) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var first error
	for _, e := range entries {
		if _, err := removeStale(filepath.Join(dir, e.Name()), cutoff); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func removeStale(p string, cutoff time.Time) (bool, error) {
	st, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if !st.IsDir() {
		if !st.ModTime().Before(cutoff) {
			return false, nil
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		return true, nil
	}
	old := st.ModTime().Before(cutoff)
	_ = os.Chmod(p, 0o700)
	entries, err := os.ReadDir(p)
	if err != nil {
		return false, err
	}
	all := true
	var first error
	for _, e := range entries {
		ok, err := removeStale(filepath.Join(p, e.Name()), cutoff)
		if err != nil && first == nil {
			first = err
		}
		all = all && ok
	}
	if all && old {
		// 期间有新文件写入时目录非空，Remove 失败，保留即可。
		if err := os.Remove(p); err == nil || errors.Is(err, fs.ErrNotExist) {
			return true, first
		}
	}
	return false, first
}

func chmodTree(root string) error {
	return walkDirs(root, func(p string) { _ = os.Chmod(p, 0o700) })
}

func walkDirs(root string, fn func(string)) error {
	st, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return nil
	}
	fn(root)
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			if err := walkDirs(filepath.Join(root, e.Name()), fn); err != nil {
				return err
			}
		}
	}
	return nil
}

// SweepFileDeletions 删除待删除表里的文件并移除对应条目（SPEC §13.4 删除顺序：先在事务里删记录，提交后再删文件）。
// 文件已不存在视为成功；删除失败的条目保留，下次清理重试。
func SweepFileDeletions(ctx context.Context, c *Core) error {
	var paths []string
	if err := c.Store.Read(ctx, func(tx store.ReadTx) error {
		var err error
		paths, err = tx.PendingFileDeletions()
		return err
	}); err != nil {
		return err
	}
	if len(paths) == 0 {
		return nil
	}
	var done []string
	var first error
	for _, p := range paths {
		err := os.Remove(p)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			_ = os.Chmod(p, 0o600)
			err = os.Remove(p)
		}
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			done = append(done, p)
		} else if first == nil {
			first = err
		}
	}
	if len(done) > 0 {
		if _, err := c.Store.Write(ctx, func(tx store.WriteTx) error {
			for _, p := range done {
				if err := tx.ClearFileDeletion(p); err != nil {
					return err
				}
			}
			return nil
		}); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// PendingFileDeleter 是成果服务（P09）可选实现的接口（AM-011）：事务里只登记要删的文件，
// 物理删除在事务提交之后由 DeletePendingFiles 完成。
type PendingFileDeleter interface {
	DeletePendingFiles(ctx context.Context) error
}

// DeletePendingArtifactFiles 在写事务成功提交之后调用（AM-011、SPEC §13.4 删除顺序）：c.Artifacts 实现了
// PendingFileDeleter 时调用一次 DeletePendingFiles，没有实现就跳过；出错只记日志，不改变已提交的结果。
// 写事务失败或回滚时不得调用。
func DeletePendingArtifactFiles(ctx context.Context, c *Core) {
	d, ok := c.Artifacts.(PendingFileDeleter)
	if !ok {
		return
	}
	if err := d.DeletePendingFiles(ctx); err != nil {
		slog.Default().Warn("提交后删除成果文件失败，留待下次清理", "err", err.Error())
	}
}

// ---- 保留期清理（SPEC §13.4、§18.1、§18.7） ----

// NextRetentionAt 返回 now 之后（严格晚于）的下一个本地 03:30（SPEC §13.4）。
func NextRetentionAt(now time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	l := now.In(loc)
	t := time.Date(l.Year(), l.Month(), l.Day(), RetentionHour, RetentionMinute, 0, 0, loc)
	if !t.After(now) {
		t = time.Date(l.Year(), l.Month(), l.Day()+1, RetentionHour, RetentionMinute, 0, 0, loc)
	}
	return t.UTC()
}

// RetentionDays 把 privacy.retention 换算为保留时长；forever 返回 0（不删）（SPEC §14.2）。
func RetentionDays(v string) time.Duration {
	switch v {
	case "7d":
		return 7 * 24 * time.Hour
	case "90d":
		return 90 * 24 * time.Hour
	case "forever":
		return 0
	default:
		return 30 * 24 * time.Hour
	}
}

// RetentionSpec 按当前设置计算 now 时刻的清理截止时间（SPEC §13.4）。
func RetentionSpec(tx store.ReadTx, now time.Time) (store.PurgeSpec, error) {
	settings, err := EffectiveSettings(tx)
	if err != nil {
		return store.PurgeSpec{}, err
	}
	spec := store.PurgeSpec{
		ResolvedBefore:        now.Add(-RetentionResolvedAge),
		EventLogBefore:        now.Add(-RetentionEventLogAge),
		IdempotencyBefore:     now.Add(-RetentionIdempotentAge),
		AgentEventsBefore:     now.Add(-RetentionAgentEventAge),
		UndoExpiredBefore:     now,
		NotifyIntentsBefore:   now.Add(-RetentionNotifyAge),
		NotifyIntentsKeepLast: RetentionNotifyKeep,
	}
	r, _ := settings[protocol.SettingPrivacyRetention].(string)
	if keep := RetentionDays(r); keep > 0 {
		spec.DoneClosedBefore = now.Add(-keep)
	}
	return spec, nil
}

// RetentionDue 报告 now 时刻保留期清理是否到期（SPEC §13.4）：持久化的 next_retention_at 缺失、无法解析或不晚于 now 时到期。
func RetentionDue(tx store.ReadTx, now time.Time) (bool, error) {
	due, _, err := retentionCheck(tx, now, nil)
	return due, err
}

// retentionCheck 返回是否到期，以及持久化的下次时间是否晚于“按 now 计算的下一个 03:30”（stale）：
// 时钟曾向前跳又被校正时会出现这种情况，此时只把下次时间改回来，不立即执行，以免重复清理。
func retentionCheck(tx store.ReadTx, now time.Time, loc *time.Location) (due, stale bool, err error) {
	v, ok, err := tx.Meta(store.MetaNextRetentionAt)
	if err != nil || !ok {
		return err == nil, false, err
	}
	next, perr := time.Parse(time.RFC3339Nano, v)
	if perr != nil || !now.Before(next) {
		return true, false, nil
	}
	return false, next.After(NextRetentionAt(now, loc)), nil
}

// RunRetentionIfDue 在调用方的写事务里执行保留期清理（SPEC §13.4、§18.7）：force 为 true（服务启动时）或
// 持久化的 next_retention_at 已到（缺失视为已到）时，按 RetentionSpec 清理并把 next_retention_at 设为下一个 03:30。
// 时钟回拨时 next_retention_at 仍在未来，因此不会重复执行。成果文件路径进入待删除表，
// 调用方在提交后调用 SweepFileDeletions 删除文件。ran 表示本次是否执行了清理。
func RunRetentionIfDue(ctx context.Context, c *Core, tx store.WriteTx, force bool) (ran bool, res store.PurgeResult, err error) {
	now := c.Clock.Now()
	if !force {
		due, stale, err := retentionCheck(tx, now, c.Clock.Location())
		if err != nil {
			return false, res, err
		}
		if stale {
			return false, res, tx.SetMeta(store.MetaNextRetentionAt, NextRetentionAt(now, c.Clock.Location()).Format(time.RFC3339Nano))
		}
		if !due {
			return false, res, nil
		}
	}
	spec, err := RetentionSpec(tx, now)
	if err != nil {
		return false, res, err
	}
	if res, err = tx.Purge(spec); err != nil {
		return false, res, err
	}
	next := NextRetentionAt(now, c.Clock.Location())
	if err := tx.SetMeta(store.MetaNextRetentionAt, next.Format(time.RFC3339Nano)); err != nil {
		return false, res, err
	}
	return true, res, nil
}

// RetentionPass 执行一轮完整的保留期清理（SPEC §13.4、§18.1、§18.7、AM-011）：在独立写事务里调用 RunRetentionIfDue；
// 只有提交成功且确实执行了清理时，才在提交之后调用 DeletePendingArtifactFiles 与 SweepFileDeletions 删除文件。
// 写事务失败或回滚时直接返回错误，不删除任何文件。服务启动时传 force=true，计时器巡检传 false。
func RetentionPass(ctx context.Context, c *Core, force bool) (ran bool, err error) {
	if !force {
		// 先只读判断，没到期时不开写事务（空提交也会推进 event_cursor，§6.7）。
		need := false
		if err := c.Store.Read(ctx, func(tx store.ReadTx) error {
			due, stale, err := retentionCheck(tx, c.Clock.Now(), c.Clock.Location())
			need = due || stale
			return err
		}); err != nil || !need {
			return false, err
		}
	}
	if _, err := c.Store.Write(ctx, func(tx store.WriteTx) error {
		var err error
		ran, _, err = RunRetentionIfDue(ctx, c, tx, force)
		return err
	}); err != nil {
		return false, err
	}
	if !ran {
		return false, nil
	}
	DeletePendingArtifactFiles(ctx, c)
	if err := SweepFileDeletions(ctx, c); err != nil {
		slog.Default().Warn("保留期清理后删除文件失败，留待下次清理", "err", err.Error())
	}
	return true, nil
}
