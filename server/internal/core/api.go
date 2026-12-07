package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// ---- 时钟（SPEC §18.7、§16 F16、§19 “墙钟和单调时钟分开注入”） ----

// Clock 是可注入的时钟。墙钟用于到点、显示、24 小时提醒；单调时钟用于清醒时间与时间跳变检测（§18.7）。
type Clock interface {
	// Now 返回墙钟时间（UTC）。
	Now() time.Time
	// Mono 返回单调时钟读数（自任意起点的时长），休眠期间是否增长由平台决定（macOS 不增长，即“清醒时间”）。
	Mono() time.Duration
	// Location 返回用户本地时区（§5.5、§12.3 按本地时间计算）。
	Location() *time.Location
}

// SystemClock 是真实时钟。
type SystemClock struct {
	start time.Time
	loc   *time.Location
}

// NewSystemClock 返回真实时钟；loc 为 nil 时用 time.Local。
func NewSystemClock(loc *time.Location) *SystemClock {
	if loc == nil {
		loc = time.Local
	}
	return &SystemClock{start: time.Now(), loc: loc}
}

// Now 实现 Clock。
func (c *SystemClock) Now() time.Time { return time.Now().UTC() }

// Mono 实现 Clock：time.Since 使用单调读数。
func (c *SystemClock) Mono() time.Duration { return time.Since(c.start) }

// Location 实现 Clock。
func (c *SystemClock) Location() *time.Location { return c.loc }

// FakeClock 是测试时钟：墙钟和单调时钟可以分别推进，用来模拟休眠与时间跳变（§19.6 N-01、N-07）。
type FakeClock struct {
	mu   sync.Mutex
	wall time.Time
	mono time.Duration
	loc  *time.Location
}

// NewFakeClock 返回起始于 wall 的测试时钟；loc 为 nil 时用 UTC。
func NewFakeClock(wall time.Time, loc *time.Location) *FakeClock {
	if loc == nil {
		loc = time.UTC
	}
	return &FakeClock{wall: wall.UTC(), loc: loc}
}

// Now 实现 Clock。
func (c *FakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.wall }

// Mono 实现 Clock。
func (c *FakeClock) Mono() time.Duration { c.mu.Lock(); defer c.mu.Unlock(); return c.mono }

// Location 实现 Clock。
func (c *FakeClock) Location() *time.Location { return c.loc }

// Advance 让墙钟和单调时钟一起前进 d（正常清醒运行）。
func (c *FakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wall = c.wall.Add(d)
	c.mono += d
}

// Sleep 模拟电脑休眠 d：墙钟前进，单调时钟不动（§18.7 清醒时间）。
func (c *FakeClock) Sleep(d time.Duration) { c.mu.Lock(); defer c.mu.Unlock(); c.wall = c.wall.Add(d) }

// SetWall 模拟系统时间跳变：只改墙钟（§16 F16）。
func (c *FakeClock) SetWall(t time.Time) { c.mu.Lock(); defer c.mu.Unlock(); c.wall = t.UTC() }

// ---- 调用方身份（SPEC §6.3） ----

// Principal 是认证后的调用方。由 rpc 的鉴权（P02）构造，传给 core。
type Principal struct {
	// Role 恰好是 protocol.RoleAnonymous、RoleUI、RoleAgent、RoleSource、RolePending 之一。
	Role protocol.Role
	// Client 是 agent、source、pending 调用方的客户端记录；ui 与匿名为 nil。
	Client *store.Client
	// Features 是这条连接经 hello.client.features ∩ hello.result.features 得到的有效能力（AM-041）。
	// 由 rpc 按连接填写；不得从同一客户端的另一条连接复制。nil 表示未声明。
	Features []string
}

// ClientID 返回客户端 ID；ui 与匿名返回空串。
func (p Principal) ClientID() string {
	if p.Client == nil {
		return ""
	}
	return p.Client.ID
}

// HasFeature 报告这条连接是否具备某项有效能力；它不跨连接推导（AM-041）。
func (p Principal) HasFeature(feature string) bool {
	return slices.Contains(p.Features, feature)
}

// IdemKey 返回幂等记录的 client 维度（§5.6）：ui 为 "ui"，其余为 client_id。
func (p Principal) IdemKey() string {
	if p.Role == protocol.RoleUI {
		return "ui"
	}
	return p.ClientID()
}

// Actor 返回时间线的 actor（§4.1.7）：user、agent:<client_id>、source:<source_id>、system。
func (p Principal) Actor() string {
	switch p.Role {
	case protocol.RoleUI:
		return ActorUser
	case protocol.RoleAgent:
		return "agent:" + p.ClientID()
	case protocol.RoleSource:
		return "source:" + protocol.SourceIDCLIPrefix + p.ClientID()
	default:
		return ActorSystem
	}
}

// 固定 actor（§4.1.7）。
const (
	ActorUser   = "user"
	ActorSystem = "system"
)

// SystemPrincipal 是服务自身（计时器、来源适配器）发起变更时使用的身份。
var SystemPrincipal = Principal{Role: 0}

// ---- 注入的外部能力（由其他包实现，cmd/loopbackd 注入） ----

// Intent 是一条通知意图的输入（SPEC §12.2、§18.10）。
type Intent struct {
	Category    protocol.NotifyCategory
	ItemSeq     *int64
	CollapseKey string
	Title       string
	Body        string
}

// Notifier 在业务事务内登记通知意图（§12.1、§18.10）。由 internal/notify（P11）实现。
type Notifier interface {
	Intent(ctx context.Context, tx store.WriteTx, in Intent) error
}

// ArtifactHooks 是状态机需要的成果文件操作（§18.5、§13.3）。由 internal/artifacts（P09）实现。
type ArtifactHooks interface {
	// Attach 校验 submit 引用的成果（去重后：上传者是 clientID、claim_gen 等于事项当前代数、state=committed；
	// 数量与总字节在上限内），把它们标为 attached 并返回。不合法返回 ARTIFACT_INVALID 或 ARTIFACT_TOO_LARGE。
	Attach(ctx context.Context, tx store.WriteTx, item *store.Item, clientID string, ids []string) ([]*store.Artifact, error)
	// DropUnattached 把该事项在 claimGen 这一代尚未挂接的成果标为 orphaned（记录 OrphanedAt），并清理未完成的上传
	// （释放、收回、接手、移除、不需要处理时）。物理删除在撤销窗口之后进行（AM-006 P01-3）。
	DropUnattached(ctx context.Context, tx store.WriteTx, item *store.Item, claimGen int64) error
	// RestoreOrphaned 在撤销上述转换时，把该事项 claimGen 这一代被 DropUnattached 标为 orphaned、且尚未物理删除的成果
	// 恢复为 committed 并清空 OrphanedAt（AM-008）。由 P09 实现，P08 在撤销时调用。
	RestoreOrphaned(ctx context.Context, tx store.WriteTx, item *store.Item, claimGen int64) error
}

// ResearchArtifactValidator 是研究提交的结构校验接缝（AM-041；SPEC §7.3、§12.3 FR-SEC-16）。
// internal/artifacts 在 W1 实现；W0 只冻结接口。它不读取 Markdown 正文、不验证事实、不抓取 URL。
type ResearchArtifactValidator interface {
	// Validate 在提交事务内、成果已挂接后执行。失败只返回 ARTIFACT_INVALID 与闭集 details.reason；
	// 调用方回滚整个事务，事项状态与租约不变。
	Validate(ctx context.Context, tx store.WriteTx, in ResearchSubmission) error
}

// ResearchSubmission 是校验器输入（AM-041）。提交说明的「未验证项：」行由 core 先行检查，不传给校验器。
type ResearchSubmission struct {
	ItemID    protocol.Id
	Round     int
	Brief     protocol.ResearchBriefView
	Artifacts []*store.Artifact
}

// Research 是候选查询、同步和暂停的服务入口（AM-041 / SPEC §5、§8、§9.4）。
// 候选与收藏不是 Item；只有 Transitions.LaunchResearch 能创建研究事项。
type Research interface {
	List(ctx context.Context, tx store.ReadTx, p Principal, in *protocol.ResearchListParams) (*protocol.ResearchListResult, error)
	Snapshot(ctx context.Context, tx store.ReadTx) (*protocol.ResearchCandidatesSnapshot, error)
	Sync(ctx context.Context) error
	Start(ctx context.Context) error
	Stop() error
	Pause(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.FoloPauseParams) error
}

// Presence 是智能体在线状态（§4.1.8、§18.7 清醒时间）。由 internal/timers（P10）实现。
type Presence interface {
	// Touch 在每个已认证请求时调用（内存更新；写库每客户端每 15 秒最多一次，§6.3）。
	Touch(clientID string)
	// BeginWait 在 tasks.wait 挂起期间保持在线，返回结束函数。
	BeginWait(clientID string) (end func())
	// Online 按 §4.1.8 推导在线状态。
	Online(clientID string) bool
}

// SnoozeFunc 计算搁置到点时间与 label（§5.5）。until 为 nil 表示无到点（不会出现在 v1 选项里）。
// 19:50 及之后请求 tonight 返回 BAD_REQUEST。由 internal/timers（P10）实现 timers.SnoozeUntil。
type SnoozeFunc func(now time.Time, loc *time.Location, opt protocol.SnoozeOption) (until *time.Time, label string, err error)

// Deps 是 Core 的依赖。
type Deps struct {
	Store   store.Store
	Config  config.Static
	Clock   Clock
	Rand    io.Reader // CSPRNG；nil 时用 crypto/rand
	Version string    // server_version

	Notifier          Notifier                  // nil 时用中性空实现
	Artifacts         ArtifactHooks             // nil 时用中性空实现
	ResearchArtifacts ResearchArtifactValidator // W1 注入；W0 不调用
	ResearchSource    protocol.CandidateSource  // W1 mock/适配器；真实接口未核实前只允许 mock
	Presence          Presence                  // nil 时用中性空实现
	Snooze            SnoozeFunc                // nil 时返回 not implemented
}

// ---- 能力接口 ----

// NewSourceItem 是来源生成事项的输入（T1、T1b、T25，§9）。标题摘要已按 §4.2、§9.5.3 规范化截断。
type NewSourceItem struct {
	Kind         protocol.Kind // task、self、wait
	Title        string
	Summary      string
	Origin       protocol.Origin
	RefKey       string  // 去重键（§5.6 items.push 的 ref、飞书 message_id）
	AssigneeID   *string // 命令行来源的 assign（已校验为已批准的智能体）
	WaitOnLabel  *string
	Reason       string // 写进 item.created 的 data.reason（§5.3 T1）
	Actor        string
	CreatedTitle string // item.created 文案，例如「收到飞书消息」
}

// AlertSpec 是系统提醒的输入（T21，§9.6）。同一 (Code, SubjectID) 至多一个未解决提醒（I-10）。
type AlertSpec struct {
	Code      protocol.AlertCode
	SubjectID string
	Title     string
	Message   string
	Affected  []string
}

// Transitions 是状态机入口（SPEC §5.3 T1–T25，领取 T6/T6b 除外）。由 P03（transitions.go）实现。
// 每个方法在调用方提供的写事务里按 §5 的固定步骤执行：检查（按 §5.10 优先级报错）→ 写字段 →
// 时间线 → version 或 progress_rev → 通知意图与 agent_events。错误为 *protocol.Error。
// UI 方法检查 expected_version（VERSION_CONFLICT，S-37）。返回变更后的事项行。
type Transitions interface {
	CreateManual(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemsCreateParams) (*store.Item, error) // T2、T3、T3b
	CreateFromSource(ctx context.Context, tx store.WriteTx, in NewSourceItem) (*store.Item, error)                        // T1、T1b、T25
	Assign(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemsAssignParams) (*store.Item, error)       // T4
	TakeOver(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemActionParams) (*store.Item, error)      // T5
	Answer(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemsAnswerParams) (*store.Item, error)       // T11
	UserRelease(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemActionParams) (*store.Item, error)   // T14
	Accept(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemActionParams) (*store.Item, error)        // T15
	Reject(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemsRejectParams) (*store.Item, error)       // T16
	Snooze(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemsSnoozeParams) (*store.Item, error)       // T17
	Wake(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemActionParams) (*store.Item, error)          // T18（手动）、T19
	WakeDue(ctx context.Context, tx store.WriteTx, item *store.Item) error                                                // T18（到点，计时器调用）
	Reopen(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemActionParams) (*store.Item, error)        // T20
	Dismiss(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemActionParams) (*store.Item, error)       // T24

	Track(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.TasksTrackParams) (item *store.Item, lease string, err error) // T7
	Plan(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.TasksPlanParams) (*store.Item, error)                          // T8
	Progress(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.TasksProgressParams) (*store.Item, error)                  // T8
	Update(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.TasksUpdateParams) (*store.Item, error)                      // T9
	Ask(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.TasksAskParams) (*store.Item, error)                            // T10
	Submit(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.TasksSubmitParams) (*store.Item, error)                      // T12
	AgentRelease(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.TasksReleaseParams) (*store.Item, error)               // T13
	LaunchResearch(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ResearchLaunchParams) (*store.Item, error)           // AM-041
	IgnoreResearch(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ResearchIgnoreParams) error                          // AM-041

	RaiseAlert(ctx context.Context, tx store.WriteTx, in AlertSpec) (*store.Item, error)                       // T21
	ResolveAlert(ctx context.Context, tx store.WriteTx, code protocol.AlertCode, subjectID, text string) error // T22
	RemoveHolder(ctx context.Context, tx store.WriteTx, clientID string) error                                 // T23 的事项部分
}

// Leases 是会话租约（SPEC §5.9、§4.1.6）。由 P03（leases.go）实现。
type Leases interface {
	// Issue 签发租约：32 字节随机数 base64url；claim_gen+1；只存哈希；设置 item.LeaseHash。返回原文。
	Issue(ctx context.Context, tx store.WriteTx, item *store.Item, clientID string) (lease string, err error)
	// End 结束当前有效租约并清空 item.LeaseHash。
	End(ctx context.Context, tx store.WriteTx, item *store.Item, reason protocol.LeaseEndReason) error
	// Check 校验持有者方法的 lease：缺少 → BAD_REQUEST(field=lease)；不是当前有效租约 → TASK_NOT_HELD，
	// details.reason 取 end_reason 或 unknown_lease。allowSubmitted 为 true 时，以 submitted 结束的租约也接受（tasks.wait --task）。
	Check(ctx context.Context, tx store.ReadTx, item *store.Item, p Principal, lease string, allowSubmitted bool) error
	// Restore 让以 leaseHash 结束的租约恢复有效（撤销 T14、T24，§5.7）。
	Restore(ctx context.Context, tx store.WriteTx, item *store.Item, leaseHash string) error
}

// Visibility 是智能体可见性（SPEC §5.11）。由 P03（visibility.go）实现。
type Visibility interface {
	// CanSee 判断智能体能否看到事项（lease 为请求里带的租约，可为空）。
	CanSee(ctx context.Context, tx store.ReadTx, p Principal, item *store.Item, lease string) (bool, error)
	// GetVisible 解析任务编号（三种写法）并取事项；看不到或不存在一律返回 NOT_FOUND。
	GetVisible(ctx context.Context, tx store.ReadTx, p Principal, taskID, lease string) (*store.Item, error)
}

// Views 把存储行投影成协议视图（SPEC §6.4）。由 P03（visibility.go）实现；
// ItemView.eligibility_label 调用 Eligibility.Label（P07）。
type Views interface {
	ItemView(ctx context.Context, tx store.ReadTx, item *store.Item, withTimeline bool) (protocol.ItemView, error)
	// TaskView 按 §6.4 填写 untrusted_fields、held_by_me、本轮 exchanges、上一轮 previous_submission。
	TaskView(ctx context.Context, tx store.ReadTx, item *store.Item, p Principal) (protocol.TaskView, error)
	ClientRef(ctx context.Context, tx store.ReadTx, clientID string) (*protocol.ClientRef, error)
	ClientView(ctx context.Context, tx store.ReadTx, c *store.Client) (protocol.ClientView, error)
	SourceView(ctx context.Context, tx store.ReadTx, s *store.Source) (protocol.SourceView, error)
	ServiceView(ctx context.Context, tx store.ReadTx) (protocol.ServiceView, error)
}

// Timeline 追加时间线事件（SPEC §4.1.7、I-5）。由 P03（timeline.go）实现。
type Timeline interface {
	Append(ctx context.Context, tx store.WriteTx, item *store.Item, actor string, typ protocol.TimelineType, text string, data protocol.Object) error
}

// Eligibility 是领取资格与顺序（SPEC §5.8、I-3、I-11）。由 P07（eligibility.go）实现。
type Eligibility interface {
	Eligible(ctx context.Context, tx store.ReadTx, item *store.Item, agent *store.Client) (bool, error)
	// Order 按 §5.8 的顺序返回智能体可领的事项（最多 limit 条，limit<=0 表示不限）。
	Order(ctx context.Context, tx store.ReadTx, agent *store.Client, limit int) ([]*store.Item, error)
	// Label 返回待领取行的 eligibility_label；非 pending 事项返回 nil。
	Label(ctx context.Context, tx store.ReadTx, item *store.Item) (*string, error)
	// TestItem 计算 debug.test_item：只算资格，不建事项（M-31）。
	TestItem(ctx context.Context, tx store.ReadTx, sourceID string) (*protocol.DebugTestItemResult, error)
}

// Claims 是领取（SPEC §18.3，T6、T6b）。由 P07（claim.go）实现。
type Claims interface {
	// ClaimOnce 在一个写事务里尝试一次领取（含 next、takeover、持有者幂等再领取）。
	ClaimOnce(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.TasksClaimParams) (item *store.Item, lease string, err error)
}

// Waits 是等待（SPEC §18.4、§6.7、§18.3 的 next --wait）。由 P07（wait.go）实现。
type Waits interface {
	// Wait 实现 tasks.wait（阻塞，自行开只读事务）。
	Wait(ctx context.Context, p Principal, in *protocol.TasksWaitParams) (*protocol.TasksWaitResult, error)
	// WaitClaimable 阻塞到“可能出现 A 可领的事项”或 deadline；判断与登记在同一临界区（W-01）。
	WaitClaimable(ctx context.Context, p Principal, deadline time.Time) error
	// OnCommit 在每次提交后调用，唤醒条件可能已满足的等待者。
	OnCommit(c store.Commit)
}

// MutationFunc 是在写事务里执行的业务函数。result 嵌入 protocol.MutationResult（实现 CursorSetter）。
type MutationFunc func(ctx context.Context, tx store.WriteTx) (result any, err error)

// Mutator 执行一次变更（SPEC §18.2 mutation 分支）：同事务幂等（§5.6）→ 业务 → 填 cursor →
// 写幂等记录 → 提交 → PublishCommit。返回序列化后的 result（幂等重放时原样返回已存结果）。
// requestID 为空时不做幂等。info.Idempotent=false 的方法（clients.register、items.reply_source）不做幂等。
// fn 返回 Uncached 包装的错误时：回滚、不缓存。字段级参数校验在调用 Mutate 之前完成（rpc Handler.Validate），
// 所以 BAD_REQUEST 不会进缓存（§5.10 第 5 级先于第 6 级）。
// 由 P08（idempotency.go）实现；空实现是不带幂等的基本执行器，保证第 1 波能跑通。
type Mutator interface {
	Mutate(ctx context.Context, p Principal, info *protocol.MethodInfo, requestID string, rawParams json.RawMessage, fn MutationFunc) (json.RawMessage, error)
}

// UndoAction 是可撤销动作（SPEC §5.7）。
type UndoAction string

// UndoAction 取值（SPEC §5.7）。
const (
	UndoAssign       UndoAction = "assign"        // T4
	UndoTakeOver     UndoAction = "take_over"     // T5
	UndoUserRelease  UndoAction = "user_release"  // T14
	UndoAccept       UndoAction = "accept"        // T15
	UndoReject       UndoAction = "reject"        // T16
	UndoSnooze       UndoAction = "snooze"        // T17
	UndoWake         UndoAction = "wake"          // T18（手动）、T19
	UndoDismiss      UndoAction = "dismiss"       // T24
	UndoRouteAdd     UndoAction = "route_add"     // 反向操作类
	UndoRouteRemove  UndoAction = "route_remove"  // 反向操作类
	UndoSetAccepting UndoAction = "set_accepting" // 反向操作类
)

// UndoDraft 是撤销快照草稿：动作前由 Snapshot 生成，动作后交给 Record（§5.7）。
type UndoDraft struct {
	Action  UndoAction
	Seqs    []int64
	Payload json.RawMessage // 由实现定义（改动前的事项与租约快照）
}

// Undo 是撤销（SPEC §5.7、§18.9）。由 P08（undo.go）实现。
// 中性空实现：Snapshot 返回只有 Action/Seqs 的草稿，Record/RecordInverse 返回空 token，Apply 返回 not implemented。
type Undo interface {
	Snapshot(ctx context.Context, tx store.WriteTx, action UndoAction, seqs ...int64) (*UndoDraft, error)
	Record(ctx context.Context, tx store.WriteTx, draft *UndoDraft) (token string, err error)
	// RecordInverse 登记反向操作类撤销（路由增删、暂停服务）；inverse 描述反向操作。
	RecordInverse(ctx context.Context, tx store.WriteTx, action UndoAction, inverse protocol.Object) (token string, err error)
	// Apply 执行 items.undo：UNDO_EXPIRED、UNDO_CONFLICT，或恢复快照并以 restored 唤醒原智能体。
	Apply(ctx context.Context, tx store.WriteTx, p Principal, token string) error
}

// Clients 是客户端注册与审批（SPEC §6.3、§9.6 CLIENT_APPROVAL）。由 P12（clients.go）实现。
type Clients interface {
	// Register 实现 clients.register 的五种情况；presentedToken 是请求信封里的 token（可为空）。不走幂等缓存。
	Register(ctx context.Context, tx store.WriteTx, presentedToken string, in *protocol.ClientsRegisterParams) (*protocol.ClientsRegisterResult, error)
	// WaitApproval 阻塞到 pending 客户端状态变化或超时（自行开只读事务）。
	WaitApproval(ctx context.Context, p Principal, in *protocol.ClientsWaitApprovalParams) (*protocol.ClientsWaitApprovalResult, error)
	Approve(ctx context.Context, tx store.WriteTx, p Principal, clientID string) error
	// Reject 也可用于 approved 的客户端：效果等同移除，并保留名字的拒绝状态（§6.5.4）。
	Reject(ctx context.Context, tx store.WriteTx, p Principal, clientID string) error
	// Remove 移除客户端（T23；命令行来源同时把来源标为 removed）。
	Remove(ctx context.Context, tx store.WriteTx, p Principal, clientID string) error
	Reissue(ctx context.Context, tx store.WriteTx, p Principal, clientID string) (*protocol.CodeResult, error)
	// ExpirePending 把超过 clients.pending_ttl_hours 的 pending 记录改为 expired，并解决提醒（计时器、启动时调用）。
	ExpirePending(ctx context.Context, tx store.WriteTx, now time.Time) error
	// OnCommit 唤醒 WaitApproval 的等待者。
	OnCommit(c store.Commit)
}

// Sources 是命令行来源与来源健康（SPEC §6.5.3、§9.3、§9.6）。由 P14（sources.go）实现。
type Sources interface {
	Push(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemsPushParams) (*protocol.ItemsPushResult, error)
	Report(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.SourcesReportParams) error
	Pause(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.SourcesPauseParams) error
	Remove(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.SourceIDParams) error
	// SetStatus 更新来源状态，并按 §9.6 产生或解决 SOURCE_AUTH/SOURCE_ERROR 提醒与 blocked 意图（飞书适配器也调用）。
	SetStatus(ctx context.Context, tx store.WriteTx, sourceID string, status protocol.SourceStatus, message string) error
	// EnsureBuiltin 确保 src_manual、src_feishu 两行存在（启动时调用，§4.1.9）。
	EnsureBuiltin(ctx context.Context, tx store.WriteTx) error
}

// DataLife 是归档、导出与清除（SPEC §6.5.4 items.archive、§13.4）。由 P13（datalife.go）实现。
type DataLife interface {
	Archive(ctx context.Context, tx store.ReadTx, in *protocol.ItemsArchiveParams) (*protocol.ItemsArchiveResult, error)
	// Export 分片返回导出 JSON 文本（格式见 §13.4），每片序列化后不超过 rpc.max_line_bytes。
	Export(ctx context.Context, tx store.ReadTx, in *protocol.DataExportParams) (*protocol.DataExportResult, error)
	// Clear 执行 data.clear 的数据库部分与提醒重建；文件与日志的清理在提交后由调用方完成。
	Clear(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.DataClearParams) error
}

// CommitListener 在每次写事务提交后被调用（广播、唤醒、推送通知）。实现 MUST 快速返回、不得阻塞。
type CommitListener interface{ OnCommit(c store.Commit) }

// CommitListenerFunc 把函数适配为 CommitListener。
type CommitListenerFunc func(c store.Commit)

// OnCommit 实现 CommitListener。
func (f CommitListenerFunc) OnCommit(c store.Commit) { f(c) }

// ---- Core ----

// Core 聚合全部业务能力。用 New 构造。
type Core struct {
	Deps

	Transitions Transitions // P03
	Leases      Leases      // P03
	Visibility  Visibility  // P03
	Views       Views       // P03
	Timeline    Timeline    // P03
	Eligibility Eligibility // P07
	Claims      Claims      // P07
	Waits       Waits       // P07
	Mutator     Mutator     // P08
	Undo        Undo        // P08
	Clients     Clients     // P12
	Sources     Sources     // P14
	DataLife    DataLife    // P13
	Research    Research    // AM-041
	mu          sync.Mutex
	listeners   []CommitListener
}

// 构造变量：实现文件在 init() 里替换（见 doc.go）。
var (
	newTransitions = func(c *Core) Transitions { return stubTransitions{} }
	newLeases      = func(c *Core) Leases { return stubLeases{} }
	newVisibility  = func(c *Core) Visibility { return stubVisibility{} }
	newViews       = func(c *Core) Views { return stubViews{} }
	newTimeline    = func(c *Core) Timeline { return stubTimeline{} }
	newEligibility = func(c *Core) Eligibility { return stubEligibility{} }
	newClaims      = func(c *Core) Claims { return stubClaims{} }
	newWaits       = func(c *Core) Waits { return stubWaits{} }
	newMutator     = func(c *Core) Mutator { return basicMutator{c} }
	newUndo        = func(c *Core) Undo { return stubUndo{} }
	newClients     = func(c *Core) Clients { return stubClients{} }
	newSources     = func(c *Core) Sources { return stubSources{} }
	newDataLife    = func(c *Core) DataLife { return stubDataLife{} }
	newResearch    = func(c *Core) Research { return newResearchService(c) }
)

// New 构造 Core，填充缺省依赖，并把 Waits、Clients 注册为提交监听者。
func New(d Deps) *Core {
	if d.Clock == nil {
		d.Clock = NewSystemClock(nil)
	}
	if d.Rand == nil {
		d.Rand = rand.Reader
	}
	if d.Notifier == nil {
		d.Notifier = nopNotifier{}
	}
	if d.Artifacts == nil {
		d.Artifacts = nopArtifacts{}
	}
	if d.Presence == nil {
		d.Presence = nopPresence{}
	}
	if d.Snooze == nil {
		d.Snooze = func(time.Time, *time.Location, protocol.SnoozeOption) (*time.Time, string, error) {
			return nil, "", protocol.ErrNotImplemented("snooze")
		}
	}
	c := &Core{Deps: d}
	c.Transitions = newTransitions(c)
	c.Leases = newLeases(c)
	c.Visibility = newVisibility(c)
	c.Views = newViews(c)
	c.Timeline = newTimeline(c)
	c.Eligibility = newEligibility(c)
	c.Claims = newClaims(c)
	c.Waits = newWaits(c)
	c.Mutator = newMutator(c)
	c.Undo = newUndo(c)
	c.Clients = newClients(c)
	c.Sources = newSources(c)
	c.DataLife = newDataLife(c)
	c.Research = newResearch(c)
	c.AddCommitListener(CommitListenerFunc(c.Waits.OnCommit))
	c.AddCommitListener(CommitListenerFunc(c.Clients.OnCommit))
	if d.Store != nil {
		// 提交回调在写入通道内执行，事件与唤醒严格按 cursor 顺序（§6.6 第 5 步、§18.4）。
		d.Store.SetAfterCommit(c.PublishCommit)
	}
	return c
}

// AddCommitListener 注册提交监听者（订阅广播 P13、通知推送 P11 等）。
func (c *Core) AddCommitListener(l CommitListener) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.listeners = append(c.listeners, l)
}

// PublishCommit 在提交之后通知全部监听者（SPEC §5 末段：提交之后才广播事件、唤醒等待者）。
// 由 store 在写入通道内回调（见 store.Store.SetAfterCommit），调用方不要自己再调。
func (c *Core) PublishCommit(commit store.Commit) {
	c.mu.Lock()
	ls := append([]CommitListener(nil), c.listeners...)
	c.mu.Unlock()
	for _, l := range ls {
		l.OnCommit(commit)
	}
}

// Write 在单写事务里执行系统发起的变更（计时器、来源适配器、启动对账）；提交回调由 store 触发。
// 协议请求的变更走 Mutator（带幂等），不要用它。
func (c *Core) Write(ctx context.Context, fn func(tx store.WriteTx) error) (store.Commit, error) {
	return c.Store.Write(ctx, fn)
}

// uncached 标记“不进幂等缓存、并回滚事务”的错误。
type uncached struct{ err *protocol.Error }

func (u uncached) Error() string { return u.err.Error() }
func (u uncached) Unwrap() error { return u.err }

// Uncached 包装一个业务错误，让 Mutator 既不缓存它也不提交事务（§5.6 只缓存最终结果）。
// 用于同一 request_id 会重复尝试的场景，例如 tasks.claim next+wait_s 循环中间的 NO_TASK_AVAILABLE（§18.3）。
// 线上仍表现为被包装的错误（errors.As 可取出 *protocol.Error）。
func Uncached(e *protocol.Error) error { return uncached{e} }

// IsUncached 报告 err 是否由 Uncached 包装。
func IsUncached(err error) bool { var u uncached; return errors.As(err, &u) }

// ---- 公共工具（无业务语义） ----

// NewID 返回 prefix + ULID（§4.1.5 art_、§4.1.8 cli_ 等）。
func (c *Core) NewID(prefix string) string {
	return prefix + ulid.MustNew(ulid.Timestamp(c.Clock.Now()), c.Rand).String()
}

// RandomToken 返回 n 字节 CSPRNG 随机数的 base64url（无填充）编码（§5.9 租约 32 字节、§17.2）。
func (c *Core) RandomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := io.ReadFull(c.Rand, b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// HashSecret 返回 token、租约、码的 SHA-256（hex）。服务端只存哈希（§17.2）。
func HashSecret(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// SecretEqual 用常量时间比较两个哈希或秘密（CR-1）。
func SecretEqual(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// ---- 空实现 ----

func ni(what string) error { return protocol.ErrNotImplemented(what) }

type stubTransitions struct{}

func (stubTransitions) CreateManual(context.Context, store.WriteTx, Principal, *protocol.ItemsCreateParams) (*store.Item, error) {
	return nil, ni("Transitions.CreateManual")
}
func (stubTransitions) CreateFromSource(context.Context, store.WriteTx, NewSourceItem) (*store.Item, error) {
	return nil, ni("Transitions.CreateFromSource")
}
func (stubTransitions) Assign(context.Context, store.WriteTx, Principal, *protocol.ItemsAssignParams) (*store.Item, error) {
	return nil, ni("Transitions.Assign")
}
func (stubTransitions) TakeOver(context.Context, store.WriteTx, Principal, *protocol.ItemActionParams) (*store.Item, error) {
	return nil, ni("Transitions.TakeOver")
}
func (stubTransitions) Answer(context.Context, store.WriteTx, Principal, *protocol.ItemsAnswerParams) (*store.Item, error) {
	return nil, ni("Transitions.Answer")
}
func (stubTransitions) UserRelease(context.Context, store.WriteTx, Principal, *protocol.ItemActionParams) (*store.Item, error) {
	return nil, ni("Transitions.UserRelease")
}
func (stubTransitions) Accept(context.Context, store.WriteTx, Principal, *protocol.ItemActionParams) (*store.Item, error) {
	return nil, ni("Transitions.Accept")
}
func (stubTransitions) Reject(context.Context, store.WriteTx, Principal, *protocol.ItemsRejectParams) (*store.Item, error) {
	return nil, ni("Transitions.Reject")
}
func (stubTransitions) Snooze(context.Context, store.WriteTx, Principal, *protocol.ItemsSnoozeParams) (*store.Item, error) {
	return nil, ni("Transitions.Snooze")
}
func (stubTransitions) Wake(context.Context, store.WriteTx, Principal, *protocol.ItemActionParams) (*store.Item, error) {
	return nil, ni("Transitions.Wake")
}
func (stubTransitions) WakeDue(context.Context, store.WriteTx, *store.Item) error {
	return ni("Transitions.WakeDue")
}
func (stubTransitions) Reopen(context.Context, store.WriteTx, Principal, *protocol.ItemActionParams) (*store.Item, error) {
	return nil, ni("Transitions.Reopen")
}
func (stubTransitions) Dismiss(context.Context, store.WriteTx, Principal, *protocol.ItemActionParams) (*store.Item, error) {
	return nil, ni("Transitions.Dismiss")
}
func (stubTransitions) Track(context.Context, store.WriteTx, Principal, *protocol.TasksTrackParams) (*store.Item, string, error) {
	return nil, "", ni("Transitions.Track")
}
func (stubTransitions) Plan(context.Context, store.WriteTx, Principal, *protocol.TasksPlanParams) (*store.Item, error) {
	return nil, ni("Transitions.Plan")
}
func (stubTransitions) Progress(context.Context, store.WriteTx, Principal, *protocol.TasksProgressParams) (*store.Item, error) {
	return nil, ni("Transitions.Progress")
}
func (stubTransitions) Update(context.Context, store.WriteTx, Principal, *protocol.TasksUpdateParams) (*store.Item, error) {
	return nil, ni("Transitions.Update")
}
func (stubTransitions) Ask(context.Context, store.WriteTx, Principal, *protocol.TasksAskParams) (*store.Item, error) {
	return nil, ni("Transitions.Ask")
}
func (stubTransitions) Submit(context.Context, store.WriteTx, Principal, *protocol.TasksSubmitParams) (*store.Item, error) {
	return nil, ni("Transitions.Submit")
}
func (stubTransitions) AgentRelease(context.Context, store.WriteTx, Principal, *protocol.TasksReleaseParams) (*store.Item, error) {
	return nil, ni("Transitions.AgentRelease")
}
func (stubTransitions) LaunchResearch(context.Context, store.WriteTx, Principal, *protocol.ResearchLaunchParams) (*store.Item, error) {
	return nil, ni("Transitions.LaunchResearch")
}
func (stubTransitions) IgnoreResearch(context.Context, store.WriteTx, Principal, *protocol.ResearchIgnoreParams) error {
	return ni("Transitions.IgnoreResearch")
}
func (stubTransitions) RaiseAlert(context.Context, store.WriteTx, AlertSpec) (*store.Item, error) {
	return nil, ni("Transitions.RaiseAlert")
}
func (stubTransitions) ResolveAlert(context.Context, store.WriteTx, protocol.AlertCode, string, string) error {
	return ni("Transitions.ResolveAlert")
}
func (stubTransitions) RemoveHolder(context.Context, store.WriteTx, string) error {
	return ni("Transitions.RemoveHolder")
}

type stubLeases struct{}

func (stubLeases) Issue(context.Context, store.WriteTx, *store.Item, string) (string, error) {
	return "", ni("Leases.Issue")
}
func (stubLeases) End(context.Context, store.WriteTx, *store.Item, protocol.LeaseEndReason) error {
	return ni("Leases.End")
}
func (stubLeases) Check(context.Context, store.ReadTx, *store.Item, Principal, string, bool) error {
	return ni("Leases.Check")
}
func (stubLeases) Restore(context.Context, store.WriteTx, *store.Item, string) error {
	return ni("Leases.Restore")
}

type stubVisibility struct{}

func (stubVisibility) CanSee(context.Context, store.ReadTx, Principal, *store.Item, string) (bool, error) {
	return false, ni("Visibility.CanSee")
}
func (stubVisibility) GetVisible(context.Context, store.ReadTx, Principal, string, string) (*store.Item, error) {
	return nil, ni("Visibility.GetVisible")
}

type stubViews struct{}

func (stubViews) ItemView(context.Context, store.ReadTx, *store.Item, bool) (protocol.ItemView, error) {
	return protocol.ItemView{}, ni("Views.ItemView")
}
func (stubViews) TaskView(context.Context, store.ReadTx, *store.Item, Principal) (protocol.TaskView, error) {
	return protocol.TaskView{}, ni("Views.TaskView")
}
func (stubViews) ClientRef(context.Context, store.ReadTx, string) (*protocol.ClientRef, error) {
	return nil, ni("Views.ClientRef")
}
func (stubViews) ClientView(context.Context, store.ReadTx, *store.Client) (protocol.ClientView, error) {
	return protocol.ClientView{}, ni("Views.ClientView")
}
func (stubViews) SourceView(context.Context, store.ReadTx, *store.Source) (protocol.SourceView, error) {
	return protocol.SourceView{}, ni("Views.SourceView")
}
func (stubViews) ServiceView(context.Context, store.ReadTx) (protocol.ServiceView, error) {
	return protocol.ServiceView{}, ni("Views.ServiceView")
}

type stubTimeline struct{}

func (stubTimeline) Append(context.Context, store.WriteTx, *store.Item, string, protocol.TimelineType, string, protocol.Object) error {
	return ni("Timeline.Append")
}

// stubEligibility：Label 为中性（nil），其余 not implemented。
type stubEligibility struct{}

func (stubEligibility) Eligible(context.Context, store.ReadTx, *store.Item, *store.Client) (bool, error) {
	return false, ni("Eligibility.Eligible")
}
func (stubEligibility) Order(context.Context, store.ReadTx, *store.Client, int) ([]*store.Item, error) {
	return nil, ni("Eligibility.Order")
}
func (stubEligibility) Label(context.Context, store.ReadTx, *store.Item) (*string, error) {
	return nil, nil
}
func (stubEligibility) TestItem(context.Context, store.ReadTx, string) (*protocol.DebugTestItemResult, error) {
	return nil, ni("Eligibility.TestItem")
}

type stubClaims struct{}

func (stubClaims) ClaimOnce(context.Context, store.WriteTx, Principal, *protocol.TasksClaimParams) (*store.Item, string, error) {
	return nil, "", ni("Claims.ClaimOnce")
}

// stubWaits：OnCommit 为中性（no-op）。
type stubWaits struct{}

func (stubWaits) Wait(context.Context, Principal, *protocol.TasksWaitParams) (*protocol.TasksWaitResult, error) {
	return nil, ni("Waits.Wait")
}
func (stubWaits) WaitClaimable(context.Context, Principal, time.Time) error {
	return ni("Waits.WaitClaimable")
}
func (stubWaits) OnCommit(store.Commit) {}

// basicMutator 是不带幂等的基本执行器：Write → fn → 填 cursor → 提交 → PublishCommit。
// 业务错误让事务回滚。P08 用同事务幂等的实现替换它（§5.6、§18.2）。
type basicMutator struct{ c *Core }

func (m basicMutator) Mutate(ctx context.Context, _ Principal, _ *protocol.MethodInfo, _ string, _ json.RawMessage, fn MutationFunc) (json.RawMessage, error) {
	var out json.RawMessage
	commit, err := m.c.Store.Write(ctx, func(tx store.WriteTx) error {
		res, err := fn(ctx, tx)
		if err != nil {
			return err
		}
		if cs, ok := res.(protocol.CursorSetter); ok {
			cs.SetCursor(tx.Cursor())
		}
		out, err = json.Marshal(res)
		return err
	})
	_ = commit // 提交回调已由 store 触发
	if err != nil {
		return nil, err
	}
	return out, nil
}

// stubUndo：Snapshot/Record/RecordInverse 为中性，Apply not implemented。
type stubUndo struct{}

func (stubUndo) Snapshot(_ context.Context, _ store.WriteTx, a UndoAction, seqs ...int64) (*UndoDraft, error) {
	return &UndoDraft{Action: a, Seqs: seqs}, nil
}
func (stubUndo) Record(context.Context, store.WriteTx, *UndoDraft) (string, error) { return "", nil }
func (stubUndo) RecordInverse(context.Context, store.WriteTx, UndoAction, protocol.Object) (string, error) {
	return "", nil
}
func (stubUndo) Apply(context.Context, store.WriteTx, Principal, string) error {
	return ni("Undo.Apply")
}

// stubClients：OnCommit 为中性（no-op）。
type stubClients struct{}

func (stubClients) Register(context.Context, store.WriteTx, string, *protocol.ClientsRegisterParams) (*protocol.ClientsRegisterResult, error) {
	return nil, ni("Clients.Register")
}
func (stubClients) WaitApproval(context.Context, Principal, *protocol.ClientsWaitApprovalParams) (*protocol.ClientsWaitApprovalResult, error) {
	return nil, ni("Clients.WaitApproval")
}
func (stubClients) Approve(context.Context, store.WriteTx, Principal, string) error {
	return ni("Clients.Approve")
}
func (stubClients) Reject(context.Context, store.WriteTx, Principal, string) error {
	return ni("Clients.Reject")
}
func (stubClients) Remove(context.Context, store.WriteTx, Principal, string) error {
	return ni("Clients.Remove")
}
func (stubClients) Reissue(context.Context, store.WriteTx, Principal, string) (*protocol.CodeResult, error) {
	return nil, ni("Clients.Reissue")
}
func (stubClients) ExpirePending(context.Context, store.WriteTx, time.Time) error {
	return ni("Clients.ExpirePending")
}
func (stubClients) OnCommit(store.Commit) {}

type stubSources struct{}

func (stubSources) Push(context.Context, store.WriteTx, Principal, *protocol.ItemsPushParams) (*protocol.ItemsPushResult, error) {
	return nil, ni("Sources.Push")
}
func (stubSources) Report(context.Context, store.WriteTx, Principal, *protocol.SourcesReportParams) error {
	return ni("Sources.Report")
}
func (stubSources) Pause(context.Context, store.WriteTx, Principal, *protocol.SourcesPauseParams) error {
	return ni("Sources.Pause")
}
func (stubSources) Remove(context.Context, store.WriteTx, Principal, *protocol.SourceIDParams) error {
	return ni("Sources.Remove")
}
func (stubSources) SetStatus(context.Context, store.WriteTx, string, protocol.SourceStatus, string) error {
	return ni("Sources.SetStatus")
}
func (stubSources) EnsureBuiltin(context.Context, store.WriteTx) error {
	return ni("Sources.EnsureBuiltin")
}

type stubDataLife struct{}

func (stubDataLife) Archive(context.Context, store.ReadTx, *protocol.ItemsArchiveParams) (*protocol.ItemsArchiveResult, error) {
	return nil, ni("DataLife.Archive")
}
func (stubDataLife) Export(context.Context, store.ReadTx, *protocol.DataExportParams) (*protocol.DataExportResult, error) {
	return nil, ni("DataLife.Export")
}
func (stubDataLife) Clear(context.Context, store.WriteTx, Principal, *protocol.DataClearParams) error {
	return ni("DataLife.Clear")
}

// 中性的注入依赖空实现。
type nopNotifier struct{}

func (nopNotifier) Intent(context.Context, store.WriteTx, Intent) error { return nil }

type nopArtifacts struct{}

func (nopArtifacts) Attach(_ context.Context, _ store.WriteTx, _ *store.Item, _ string, ids []string) ([]*store.Artifact, error) {
	if len(ids) > 0 {
		return nil, protocol.NewError(protocol.CodeArtifactInvalid, "")
	}
	return nil, nil
}
func (nopArtifacts) DropUnattached(context.Context, store.WriteTx, *store.Item, int64) error {
	return nil
}
func (nopArtifacts) RestoreOrphaned(context.Context, store.WriteTx, *store.Item, int64) error {
	return nil
}

type nopPresence struct{}

func (nopPresence) Touch(string)                  {}
func (nopPresence) BeginWait(string) (end func()) { return func() {} }
func (nopPresence) Online(string) bool            { return false }
