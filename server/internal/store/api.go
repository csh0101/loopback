package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"

	// 纯 Go 的 SQLite 驱动（SPEC §3.4 RECOMMENDED）。只有本包可以导入（§3.5）。
	_ "modernc.org/sqlite"
)

// SchemaVersion 是本程序支持的最高数据库版本（SPEC §13.2）。由 P01 维护。
const SchemaVersion = 4

// 错误（SPEC §16 F8、F9）。调用方用 errors.Is 判断。
var (
	// ErrNotFound：按主键或唯一键查不到行。
	ErrNotFound = errors.New("store: not found")
	// ErrFull：SQLITE_FULL 或写文件失败（§16 F9），rpc 折算为 STORAGE_FULL。
	ErrFull = errors.New("store: storage full")
	// ErrCorrupt：quick_check 失败或无法打开（§16 F8），服务进入降级模式。
	ErrCorrupt = errors.New("store: database corrupt")
	// ErrTooNew：数据库版本高于 SchemaVersion（§13.2），拒绝写入，进入降级模式。
	ErrTooNew = errors.New("store: database version too new")
	// ErrMigration：迁移失败并已回滚（§13.2），进入降级模式。
	ErrMigration = errors.New("store: migration failed")
	// ErrUnavailable：权限不足、目录不可访问等非损坏原因导致无法打开数据文件（§16 F8、AM-006 P01-2），
	// 服务进入降级模式，原因为「无法访问数据目录」。文件本身没有被判为损坏。磁盘满时同时包装 ErrFull（§16 F9）。
	ErrUnavailable = errors.New("store: database unavailable")
	// ErrDuplicate：唯一约束冲突（例如同名 pending/approved 客户端、重复路由）。
	ErrDuplicate = errors.New("store: duplicate")
	// ErrNotImplemented：第 0b 波骨架占位。
	ErrNotImplemented = errors.New("store: not implemented")
)

// Options 是打开数据库的参数（SPEC §13.1、§13.2、§18.1）。
type Options struct {
	// Path 是 <data_dir>/loopback.db。
	Path string
	// BackupDir 是 <data_dir>/backups，迁移前在这里生成一致备份，只保留最近 3 份（§13.2）。
	BackupDir string
	// Now 供备份文件名等使用；nil 时用 time.Now。
	Now func() time.Time
	// BeforeCommit 是测试注入点：写事务在业务写入之后、COMMIT 之前调用（U-05、D-06）。
	// 返回非 nil 错误时事务回滚。生产代码保持 nil。
	BeforeCommit func() error
}

// Open 打开（必要时创建）数据库：WAL、外键、busy_timeout=5000ms、secure_delete=ON，
// PRAGMA quick_check，版本检查，迁移前 VACUUM INTO 备份（SPEC §13.1、§13.2、§18.1）。
// 首次创建时写入 Meta：schema_version、instance_id（"inst_" + ULID）、next_item_seq=1、event_cursor=0。
// 失败时返回包装了 ErrCorrupt、ErrTooNew、ErrMigration 或 ErrUnavailable（权限不足等非损坏原因）的错误，
// 调用方据此进入降级模式。
func Open(ctx context.Context, opts Options) (Store, error) {
	return openWith(ctx, opts, migrations)
}

// Store 是数据库句柄（SPEC §5 第 1–7 步、§13.1）。
type Store interface {
	// Write 在单写入通道里执行 fn（BEGIN IMMEDIATE，全局串行）。
	// fn 返回 nil：event_cursor 加 1（取值即 tx.Cursor()），提交，调用 SetAfterCommit 登记的回调
	// （仍持有写入通道，保证回调按 cursor 递增的顺序执行，§6.6 第 5 步、§18.4），然后返回本次的 Commit。
	// fn 返回错误：回滚，event_cursor 不变，原样返回该错误。
	// 磁盘满时返回包装 ErrFull 的错误（§16 F9）。降级模式下不会有 Store。
	Write(ctx context.Context, fn func(tx WriteTx) error) (Commit, error)
	// Read 在只读事务里执行 fn，读到的是一个一致的快照（§6.6 snapshot.begin 的 rev = tx.Cursor()）。
	// Read 必须可在 AfterCommit 内使用独立读连接执行；不得等待写入通道（§6.6、§6.7）。
	Read(ctx context.Context, fn func(tx ReadTx) error) error
	// SetAfterCommit 登记提交回调（core.New 登记 Core.PublishCommit）。回调在写入通道内同步执行，MUST 快速返回、
	// 不得再调用 Write。只能登记一次，之后的调用替换前一个。
	SetAfterCommit(fn func(Commit))
	// Checkpoint 执行 wal_checkpoint(TRUNCATE) 与 VACUUM（§13.4 清除全部数据之后）。
	Checkpoint(ctx context.Context) error
	// Close 关闭数据库。
	Close() error
}

// Commit 是一次成功提交的结果（SPEC §6.7）：本事务的 event_cursor 与变更集。
type Commit struct {
	Cursor  int64
	Changes ChangeSet
}

// ChangeSet 记录一个写事务改动了哪些对象，提交后用于广播事件、唤醒等待者、推送通知（SPEC §5 末段、§6.6）。
// 写方法会自动登记；调用方也可以手动登记（例如 service.accepting 变化）。
// 在 Savepoint 中被回滚的登记会一并撤销。
type ChangeSet struct {
	Items              map[int64]bool  // 新建或更新的事项（按 seq）
	ResearchItems      map[int64]bool  // AM-041：研究事项标记，删除后仍用于未声明连接过滤
	RemovedItems       map[int64]bool  // 被删除的事项（保留期清理、清除全部数据）
	Clients            map[string]bool // 新建或更新的客户端
	RemovedClients     map[string]bool // 不再出现在 ClientView 列表里的客户端（removed）
	Sources            map[string]bool // 新建或更新的来源
	Routes             bool            // 路由有变化
	Settings           bool            // 用户设置有变化
	Service            bool            // ServiceView 有变化（例如 service.accepting）
	Log                []EventLogEntry // 新追加的活动记录
	ResearchCandidates bool            // AM-041：候选摘要有变化，提交后生成 research.changed
	Notifies           []string        // 新插入且状态为 pending 的通知意图 ID
	AgentEvents        []AgentEvent    // 新追加的智能体相关事件（§6.7）
}

// MarkItem 登记事项变化。
func (c *ChangeSet) MarkItem(seq int64) {
	if c.Items == nil {
		c.Items = map[int64]bool{}
	}
	c.Items[seq] = true
}

// MarkResearchItem 标记研究事项；删除时保留该标记，供未声明能力的连接过滤 item.removed。
func (c *ChangeSet) MarkResearchItem(seq int64) {
	if c.ResearchItems == nil {
		c.ResearchItems = map[int64]bool{}
	}
	c.ResearchItems[seq] = true
}

// MarkItemRemoved 登记事项删除。
func (c *ChangeSet) MarkItemRemoved(seq int64) {
	if c.RemovedItems == nil {
		c.RemovedItems = map[int64]bool{}
	}
	c.RemovedItems[seq] = true
}

// MarkClient 登记客户端变化。
func (c *ChangeSet) MarkClient(id string) {
	if c.Clients == nil {
		c.Clients = map[string]bool{}
	}
	c.Clients[id] = true
}

// MarkClientRemoved 登记客户端从列表中消失。
func (c *ChangeSet) MarkClientRemoved(id string) {
	if c.RemovedClients == nil {
		c.RemovedClients = map[string]bool{}
	}
	c.RemovedClients[id] = true
}

// MarkSource 登记来源变化。
func (c *ChangeSet) MarkSource(id string) {
	if c.Sources == nil {
		c.Sources = map[string]bool{}
	}
	c.Sources[id] = true
}

// Empty 报告变更集是否为空。
func (c *ChangeSet) Empty() bool {
	return len(c.Items) == 0 && len(c.RemovedItems) == 0 && len(c.Clients) == 0 && len(c.RemovedClients) == 0 &&
		len(c.ResearchItems) == 0 && len(c.Sources) == 0 && !c.Routes && !c.Settings && !c.Service && len(c.Log) == 0 && !c.ResearchCandidates && len(c.Notifies) == 0 &&
		len(c.AgentEvents) == 0
}

// Meta 键（SPEC §4.1.12 Meta，以及计时器的持久化调度 §18.7、§13.4、§12.3）。
const (
	MetaSchemaVersion   = "schema_version"
	MetaInstanceID      = "instance_id"
	MetaNextItemSeq     = "next_item_seq"
	MetaEventCursor     = "event_cursor"
	MetaNextDigestAt    = "next_digest_at"
	MetaLastDigestAt    = "last_digest_at"
	MetaNextRetentionAt = "next_retention_at"
	MetaDNDLastEndedAt  = "dnd_last_ended_at"
)

// ---- 查询条件 ----

// ItemQuery 是 ListItems 的条件。零值字段表示不限制。结果默认按 seq 升序。
type ItemQuery struct {
	States          []protocol.State
	Kinds           []protocol.Kind
	HolderClientID  string // 当前持有者
	AssigneeID      string // 硬指派对象
	ExecutorID      string // 最近一次持有者
	SourceID        string // origin.source_id
	ExcludeResearch bool   // 仅返回 research_json 为空或 null 的非研究事项（AM-041）
	Tracked         *bool
	// SnoozeDueBefore 非零时：state=snoozed 且 snooze.until <= 该时间（§18.7）。
	SnoozeDueBefore time.Time
	// ClosedBefore 非零时：closed_at < 该时间（保留期清理，§13.4）。
	ClosedBefore time.Time
	// ArchiveBefore 非 nil 时：state=done 且 (closed_at, seq) < 该游标，按 (closed_at desc, seq desc)（§6.5.4）。
	ArchiveBefore *protocol.ArchiveCursor
	// OrderByClosedDesc 为 true 时按 (closed_at desc, seq desc) 排序。
	OrderByClosedDesc bool
	Limit             int
}

// ClientQuery 是 ListClients 的条件。
type ClientQuery struct {
	Kinds  []protocol.ClientKind
	States []protocol.ClientState
}

// ArtifactQuery 是 ListArtifacts 的条件。
type ArtifactQuery struct {
	ItemSeq          int64
	Round            int
	ClaimGen         int64
	UploaderClientID string
	States           []ArtifactState
}

// NotifyQuery 是 ListNotifyIntents 的条件。
type NotifyQuery struct {
	States        []IntentState
	CreatedBefore time.Time
	Limit         int
}

// ---- 行类型（SPEC §4.1） ----

// Item 是事项行（SPEC §4.1.1）。时间均为 UTC。
type Item struct {
	Seq     int64
	Kind    protocol.Kind
	State   protocol.State
	Title   string
	Summary string
	Origin  protocol.Origin
	// RefKey 是来源内的去重键，与 Origin.SourceID 组成唯一键（§5.6、§9.1 ref_key、F12）：
	// 命令行来源为 items.push 的 ref；飞书为 message_id（表情事件用原消息的）；手动记录与自登记为空串（不参与去重）。
	RefKey           string
	ResearchJSON     json.RawMessage // AM-041：NULL/空表示非研究事项；W0 只冻结字段，tx 读写与校验在 W1 接入
	AssigneeClientID *string
	HolderClientID   *string
	ExecutorClientID *string
	LeaseHash        *string // 当前有效租约的 SHA-256（hex），§5.9
	ClaimGen         int64
	Round            int
	Plan             []protocol.Step
	ProgressText     string
	ProgressAt       *time.Time
	ProgressRev      int64
	ReworkFeedback   *string
	Resume           *protocol.Resume
	Snooze           *Snooze
	WaitOnLabel      *string
	Alert            *Alert
	Tracked          bool
	RemindedRound    int
	CreatedAt        time.Time
	UpdatedAt        time.Time
	StateEnteredAt   time.Time
	GroupEnteredAt   time.Time
	ClosedAt         *time.Time
	CloseReason      *protocol.CloseReason
	Version          int64
}

// ID 返回规范编号 task_NNN（SPEC §4.2）。
func (i *Item) ID() string { return protocol.FormatItemID(i.Seq) }

// Snooze 是事项的搁置信息（SPEC §4.1.1 snooze）。
type Snooze struct {
	Until       *time.Time
	Option      *protocol.SnoozeOption
	Label       string
	ResumeState protocol.State
}

// Alert 是系统提醒信息（SPEC §4.1.1 alert、§9.6）。
type Alert struct {
	Code      protocol.AlertCode
	SubjectID string
	Message   string
	Affected  []string
}

// TimelineEvent 是时间线行（SPEC §4.1.7）。Cursor 是追加它的事务的 event_cursor，用于撤销时删除（§5.7）。
type TimelineEvent struct {
	ItemSeq int64
	Seq     int64 // 每个事项内递增，由 AppendTimeline 分配
	At      time.Time
	Actor   string
	Type    protocol.TimelineType
	Text    string
	Data    protocol.Object
	Cursor  int64
}

// Exchange 是问答行（SPEC §4.1.3）。
type Exchange struct {
	ItemSeq    int64
	Round      int
	Seq        int
	Question   string
	Choices    []string
	AskedAt    time.Time
	Answer     *string
	AnsweredAt *time.Time
	Withdrawn  bool
}

// Submission 是提交行（SPEC §4.1.4）。
type Submission struct {
	ItemSeq     int64
	Round       int
	Summary     string
	ArtifactIDs []string
	SubmittedAt time.Time
	SubmittedBy string // client_id
}

// ArtifactState 是成果状态（SPEC §4.1.5）。
type ArtifactState string

// ArtifactState 取值（SPEC §4.1.5）。
const (
	ArtifactUploading ArtifactState = "uploading"
	ArtifactCommitted ArtifactState = "committed"
	ArtifactAttached  ArtifactState = "attached"
	ArtifactOrphaned  ArtifactState = "orphaned"
)

// Artifact 是成果文件行（SPEC §4.1.5）。Missing 表示启动对账时发现文件丢失（§16 F14）。
type Artifact struct {
	ID               string
	ItemSeq          int64
	Round            int
	ClaimGen         int64
	UploaderClientID string
	Name             string
	Size             int64
	SHA256           string
	UTI              string
	ExecBit          bool
	OpenPolicy       protocol.OpenPolicy
	StoredPath       string
	State            ArtifactState
	Missing          bool
	CreatedAt        time.Time
	// OrphanedAt 是成果变为 orphaned 的时间（迁移 v3，AM-006 P01-3）；nil 表示未作废。
	// 物理删除时机为 OrphanedAt + undo.window_ms + 60 秒，撤销时清空（§5.7、§13.3）。
	OrphanedAt *time.Time
}

// Upload 是进行中的上传（SPEC §13.1 uploads 表、§6.5.2、§13.3）。
type Upload struct {
	ID       string
	ItemSeq  int64
	ClaimGen int64
	ClientID string
	Name     string // 规范化后的文件名
	Size     int64
	SHA256   string
	ExecBit  bool
	Received int64
	PartPath string // <data_dir>/uploads/<upload_id>.part
	// CommittedArtifactID 在 commit 成功后填写，供同一 request_id 重放和对账使用。
	CommittedArtifactID string
	CreatedAt           time.Time
}

// Lease 是租约记录（SPEC §4.1.6）。原文从不落盘，只存 SHA-256（§5.9）。
type Lease struct {
	ItemSeq   int64
	ClientID  string
	LeaseHash string
	ClaimGen  int64
	IssuedAt  time.Time
	EndedAt   *time.Time
	EndReason *protocol.LeaseEndReason
}

// Client 是客户端行（SPEC §4.1.8）。token、码都只存哈希。
type Client struct {
	ID               string
	Kind             protocol.ClientKind
	Name             string
	DisplayName      string
	Letter           string
	State            protocol.ClientState
	TokenHash        string
	CredentialGen    int
	ReissueCodeHash  *string
	ReissueExpiresAt *time.Time
	CreatedAt        time.Time
	ApprovedAt       *time.Time
	LastSeenAt       *time.Time
	ClientVersion    string
	// OfflineSince 是当前离线时段的开始时间（在线时为 nil），OfflineNotified 表示这一段已经发过 blocked 通知。
	// 持久化以保证“同一段离线只通知一次”跨服务重启成立（§12.2、§12.4、N-07）。由 P10 维护。
	OfflineSince    *time.Time
	OfflineNotified bool
}

// Source 是来源行（SPEC §4.1.9）。StatusSince 是进入当前状态的时间（blocked 通知 collapse_key 用，§12.2）。
type Source struct {
	ID            string
	Type          protocol.SourceType
	DisplayName   string
	Letter        string
	Status        protocol.SourceStatus
	StatusMessage string
	StatusSince   time.Time
	LastEventAt   *time.Time
	Config        protocol.Object // 不含密钥
}

// OutboundState 是对外发送记录的状态（SPEC §4.1.11）。
type OutboundState string

// OutboundState 取值（SPEC §4.1.11）。
const (
	OutboundPending OutboundState = "pending"
	OutboundSent    OutboundState = "sent"
	OutboundFailed  OutboundState = "failed"
	OutboundUnknown OutboundState = "unknown"
)

// Outbound 是对外发送记录（SPEC §4.1.11）。正文不落盘，只存哈希。
type Outbound struct {
	ID                string // = request_id
	ItemSeq           int64
	Kind              string // v1 只有 "feishu_reply"
	TextSHA256        string
	State             OutboundState
	ProviderMessageID *string
	Error             *string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// UndoRecord 是撤销记录（SPEC §4.1.12、§5.7）。Payload 的内容由 internal/core 的撤销实现（P08）定义。
type UndoRecord struct {
	Token     string
	Action    string
	Payload   json.RawMessage
	CreatedAt time.Time
	ExpiresAt time.Time
}

// IntentState 是通知意图状态（SPEC §4.1.12 NotifyIntent）。
type IntentState string

// IntentState 取值（SPEC §4.1.12、§12.4）。
const (
	IntentPending    IntentState = "pending"
	IntentHeldDND    IntentState = "held_dnd"
	IntentHeldDigest IntentState = "held_digest"
	IntentPushed     IntentState = "pushed"
	IntentAcked      IntentState = "acked"
	IntentDropped    IntentState = "dropped"
)

// NotifyIntent 是通知意图（SPEC §4.1.12、§12）。CollapseKey 唯一。
type NotifyIntent struct {
	ID          string
	Category    protocol.NotifyCategory
	ItemSeq     *int64
	CollapseKey string
	Title       string
	Body        string
	State       IntentState
	CreatedAt   time.Time
	PushedAt    *time.Time
}

// IdempotencyRecord 是幂等记录（SPEC §4.1.12、§5.6）。ClientKey 对 UI 为 "ui"，否则为 client_id。
type IdempotencyRecord struct {
	ClientKey    string
	RequestID    string
	Method       protocol.Method
	ParamsSHA256 string
	// Result 是成功时的 result JSON；IsError 时是失败信封里的 error JSON。
	Result    json.RawMessage
	IsError   bool
	CreatedAt time.Time
}

// AgentEvent 是与某个智能体有关的事项事件（SPEC §6.7 agent_events，保留 24 小时）。
type AgentEvent struct {
	Cursor   int64 // 产生它的事务的 event_cursor
	ItemSeq  int64
	ClientID string
	Reason   protocol.WaitReason
	At       time.Time
}

// FeishuChat 是飞书群索引（SPEC §4.1.12 FeishuChatIndex、§9.4.3）。
type FeishuChat struct {
	ChatID             string
	Label              string
	LabelRefreshedAt   *time.Time
	WatermarkTime      *time.Time
	WatermarkMessageID string
	MsgCount           int64
}

// EventLogEntry 是活动记录（SPEC §15）。
type EventLogEntry struct {
	Seq      int64
	At       time.Time
	Text     string
	Research bool // AM-041：内部可见性标记，不进入 LogLine 协议
}

// ---- 事务接口 ----

// ReadTx 是只读事务（SPEC §13.1）。查不到时返回 ErrNotFound。返回的行是副本，修改后需调用写方法保存。
type ReadTx interface {
	// Cursor 返回本事务看到的、已提交的 event_cursor；在 WriteTx 中返回本事务提交后的值（§6.7）。
	Cursor() int64
	Meta(key string) (value string, ok bool, err error)

	Item(seq int64) (*Item, error)
	// ItemByRef 按 (origin.source_id, ref_key) 查事项（§5.6 items.push、§9.5.2）。refKey 为空时返回 ErrNotFound。
	ItemByRef(sourceID, refKey string) (*Item, error)
	ListItems(q ItemQuery) ([]*Item, error)
	// CountGroups 返回各分组计数（§6.4 Counts）。
	CountGroups() (protocol.Counts, error)
	Timeline(itemSeq int64) ([]TimelineEvent, error)
	// Exchanges 返回某轮的问答；round=0 表示全部，按 (round, seq) 升序。
	Exchanges(itemSeq int64, round int) ([]Exchange, error)
	// Submissions 返回最近 limit 轮的提交，新的在前；limit<=0 表示全部。
	Submissions(itemSeq int64, limit int) ([]Submission, error)

	// LeaseByHash 按租约哈希查租约记录（不论是否已结束），§5.9 TASK_NOT_HELD 的 reason。
	LeaseByHash(itemSeq int64, leaseHash string) (*Lease, error)
	// ActiveLease 返回事项当前有效的租约（ended_at 为空）。
	ActiveLease(itemSeq int64) (*Lease, error)
	// LeasesOf 返回某客户端在某事项上的全部租约（§5.11 可见性最后一条）。
	LeasesOf(itemSeq int64, clientID string) ([]Lease, error)

	Artifact(id string) (*Artifact, error)
	ListArtifacts(q ArtifactQuery) ([]*Artifact, error)
	// PendingBytes 返回某客户端尚未挂接（uploading 预占 + committed）的成果总字节（§6.5.2 配额）。
	PendingBytes(clientID string) (int64, error)
	Upload(id string) (*Upload, error)
	ListUploads(createdBefore time.Time) ([]*Upload, error)

	Client(id string) (*Client, error)
	// ClientByName 返回该名字下 pending 或 approved 的记录；没有时返回最近一条（rejected 等）。
	ClientByName(name string) (*Client, error)
	ClientByTokenHash(tokenHash string) (*Client, error)
	ListClients(q ClientQuery) ([]*Client, error)

	Source(id string) (*Source, error)
	ListSources() ([]*Source, error)
	Routes() ([]protocol.Route, error)
	// RouteAgents 返回某来源路由到的智能体 client_id（§5.8 routes(source)）。
	RouteAgents(sourceID string) ([]string, error)

	Settings() (protocol.Settings, error)

	Outbound(id string) (*Outbound, error)
	ListOutbound(state OutboundState) ([]*Outbound, error)
	Undo(token string) (*UndoRecord, error)
	Idempotency(clientKey, requestID string) (*IdempotencyRecord, error)
	NotifyIntent(id string) (*NotifyIntent, error)
	ListNotifyIntents(q NotifyQuery) ([]*NotifyIntent, error)
	// AgentEvents 返回 cursor > afterCursor 的、与该智能体和事项有关的事件，按 cursor 升序（§6.7）。
	AgentEvents(itemSeq int64, clientID string, afterCursor int64) ([]AgentEvent, error)
	FeishuChat(chatID string) (*FeishuChat, error)
	ListFeishuChats() ([]*FeishuChat, error)
	// EventLog 返回最近 limit 条活动记录，按时间升序。
	EventLog(limit int) ([]EventLogEntry, error)
	// PendingFileDeletions 返回待删除的文件路径（§13.4 删除顺序）。
	PendingFileDeletions() ([]string, error)
}

// WriteTx 是单写事务（SPEC §5 第 1–7 步）。所有写方法自动登记 ChangeSet。
type WriteTx interface {
	ReadTx
	// Changes 返回本事务的变更集，可手动补登记。
	Changes() *ChangeSet
	// Savepoint 在 SAVEPOINT 中执行 fn；fn 出错时只回滚 fn 内的写入与登记（§5.6：缓存不可重试错误时用）。
	Savepoint(fn func(tx WriteTx) error) error

	SetMeta(key, value string) error
	// NextItemSeq 分配新的事项序号（永不复用，清除全部数据也不重置，§4.2）。
	NextItemSeq() (int64, error)

	InsertItem(it *Item) error
	UpdateItem(it *Item) error
	// DeleteItem 删除事项及其时间线、问答、提交、成果记录（文件路径进入待删除表），§13.4。
	DeleteItem(seq int64) error
	// AppendTimeline 追加时间线，分配 ev.Seq，填写 ev.Cursor。
	AppendTimeline(ev *TimelineEvent) error
	// DeleteTimelineByCursor 删除某事项由指定事务追加的时间线事件（§5.7 撤销）。
	DeleteTimelineByCursor(itemSeq int64, cursor int64) error
	InsertExchange(ex *Exchange) error
	UpdateExchange(ex *Exchange) error
	InsertSubmission(s *Submission) error

	InsertLease(l *Lease) error
	UpdateLease(l *Lease) error

	InsertArtifact(a *Artifact) error
	UpdateArtifact(a *Artifact) error
	DeleteArtifact(id string) error
	InsertUpload(u *Upload) error
	UpdateUpload(u *Upload) error
	DeleteUpload(id string) error

	InsertClient(c *Client) error
	UpdateClient(c *Client) error
	UpsertSource(s *Source) error
	AddRoute(r protocol.Route) error
	RemoveRoute(r protocol.Route) error
	// RemoveRoutesOf 删除涉及某来源或某智能体的全部路由（T23、§9.3 移除来源）。
	RemoveRoutesOf(sourceID, clientID string) error
	PutSettings(s protocol.Settings) error

	InsertOutbound(o *Outbound) error
	UpdateOutbound(o *Outbound) error
	InsertUndo(u *UndoRecord) error
	DeleteUndo(token string) error
	PutIdempotency(r *IdempotencyRecord) error
	// InsertNotifyIntent 按 collapse_key 插入或忽略（§12.1）；inserted=false 表示已存在。
	InsertNotifyIntent(n *NotifyIntent) (inserted bool, err error)
	UpdateNotifyIntent(n *NotifyIntent) error
	AppendAgentEvent(e *AgentEvent) error
	UpsertFeishuChat(c *FeishuChat) error
	AppendEventLog(at time.Time, text string) error
	QueueFileDeletion(path string) error
	ClearFileDeletion(path string) error

	// Purge 按 §13.4 删除到期数据（保留期清理），返回删除数量。
	Purge(spec PurgeSpec) (PurgeResult, error)
	// ClearAll 执行 §13.4「清除全部数据」的数据库部分：删除事项及相关表、意图、活动记录、撤销、幂等、
	// agent_events、飞书群索引；保留客户端、来源、路由、设置、Outbound、Meta（含 next_item_seq）。
	ClearAll() error
}

// PurgeSpec 是保留期清理的截止时间（SPEC §13.4）。零值字段表示不清理该类。
type PurgeSpec struct {
	DoneClosedBefore      time.Time // privacy.retention；forever 时为零值
	ResolvedBefore        time.Time // 7 天前的 resolved 提醒
	EventLogBefore        time.Time // 30 天前的活动记录
	IdempotencyBefore     time.Time // 24 小时前
	AgentEventsBefore     time.Time // 24 小时前
	UndoExpiredBefore     time.Time // 过期的撤销记录
	NotifyIntentsBefore   time.Time // 7 天前
	NotifyIntentsKeepLast int       // 最多保留条数（§12.4：1000）
}

// PurgeResult 是清理结果。
type PurgeResult struct {
	Items, Resolved, EventLog, Idempotency, AgentEvents, Undo, NotifyIntents int
}
