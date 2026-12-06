package protocol

// Method 是协议方法名（SPEC §6.5）。
type Method string

// 公共方法（SPEC §6.5.5、§6.3）。
const (
	MethodHello               Method = "hello"
	MethodStatus              Method = "status"
	MethodClientsRegister     Method = "clients.register"
	MethodClientsWaitApproval Method = "clients.wait_approval"
)

// 智能体方法（SPEC §6.5.1）。
const (
	MethodTasksList       Method = "tasks.list"
	MethodTasksClaim      Method = "tasks.claim"
	MethodTasksWait       Method = "tasks.wait"
	MethodTasksGet        Method = "tasks.get"
	MethodTasksPlan       Method = "tasks.plan"
	MethodTasksProgress   Method = "tasks.progress"
	MethodTasksUpdate     Method = "tasks.update"
	MethodTasksAsk        Method = "tasks.ask"
	MethodTasksSubmit     Method = "tasks.submit"
	MethodTasksRelease    Method = "tasks.release"
	MethodTasksTrack      Method = "tasks.track"
	MethodAgentsHeartbeat Method = "agents.heartbeat"
)

// 成果上传方法（SPEC §6.5.2）。
const (
	MethodArtifactsBegin  Method = "artifacts.begin"
	MethodArtifactsChunk  Method = "artifacts.chunk"
	MethodArtifactsCommit Method = "artifacts.commit"
)

// 来源方法（SPEC §6.5.3）。
const (
	MethodItemsPush     Method = "items.push"
	MethodSourcesReport Method = "sources.report"
)

// UI 方法（SPEC §6.5.4）。
const (
	MethodSubscribe           Method = "subscribe"
	MethodNotifyAck           Method = "notify.ack"
	MethodItemsGet            Method = "items.get"
	MethodItemsArchive        Method = "items.archive"
	MethodItemsCreate         Method = "items.create"
	MethodItemsAssign         Method = "items.assign"
	MethodItemsTakeOver       Method = "items.take_over"
	MethodItemsRelease        Method = "items.release"
	MethodItemsAccept         Method = "items.accept"
	MethodItemsDismiss        Method = "items.dismiss"
	MethodItemsWake           Method = "items.wake"
	MethodItemsReopen         Method = "items.reopen"
	MethodItemsAnswer         Method = "items.answer"
	MethodItemsReject         Method = "items.reject"
	MethodItemsSnooze         Method = "items.snooze"
	MethodItemsUndo           Method = "items.undo"
	MethodItemsReplySource    Method = "items.reply_source"
	MethodItemsArtifactPath   Method = "items.artifact_path"
	MethodClientsApprove      Method = "clients.approve"
	MethodClientsReject       Method = "clients.reject"
	MethodClientsRemove       Method = "clients.remove"
	MethodClientsReissue      Method = "clients.reissue"
	MethodRoutesAdd           Method = "routes.add"
	MethodRoutesRemove        Method = "routes.remove"
	MethodServiceSetAccepting Method = "service.set_accepting"
	MethodSettingsGet         Method = "settings.get"
	MethodSettingsPatch       Method = "settings.patch"
	MethodFeishuConfigure     Method = "feishu.configure"
	MethodFeishuTest          Method = "feishu.test"
	MethodFeishuPause         Method = "feishu.pause"
	MethodFeishuPairingCode   Method = "feishu.pairing_code"
	MethodFeishuConfirmOwner  Method = "feishu.confirm_owner"
	MethodFeishuUnbind        Method = "feishu.unbind"
	MethodSourcesPause        Method = "sources.pause"
	MethodSourcesRemove       Method = "sources.remove"
	MethodDataExport          Method = "data.export"
	MethodDataClear           Method = "data.clear"
	MethodDebugTestItem       Method = "debug.test_item"
	MethodLogTail             Method = "log.tail"
)

// Role 是调用方身份的位集合（SPEC §6.3 权限矩阵的列）。
type Role uint8

// Role 取值（SPEC §6.3）。RolePending 指持有 pending 状态 token 的调用方。
const (
	RoleAnonymous Role = 1 << iota
	RoleUI
	RoleAgent
	RoleSource
	RolePending
)

// RoleAll 是所有身份。
const RoleAll = RoleAnonymous | RoleUI | RoleAgent | RoleSource | RolePending

// MethodInfo 描述一个方法的冻结属性（SPEC §6.3、§6.5、§5.4、§5.6）。
type MethodInfo struct {
	Name Method
	// Roles 是允许调用的身份（SPEC §6.3 权限矩阵）。不在其中：匿名得 UNAUTHENTICATED，
	// pending 得 CLIENT_PENDING_APPROVAL，其他得 FORBIDDEN（§5.10 第 2–3 级）。
	Roles Role
	// Mutation 表示变更方法：在单写事务里执行，成功结果带 cursor（SPEC §6.2、§6.7）。
	Mutation bool
	// Idempotent 表示接受 request_id 并走同事务幂等（SPEC §5.6）。clients.register 例外（§6.3）。
	Idempotent bool
	// Blocking 表示可能长时间占住连接（SPEC §6.1）：tasks.wait、clients.wait_approval、subscribe，
	// 以及带 wait_s>0 的 tasks.claim。
	Blocking bool
	// PauseGated 表示受 §5.4 暂停约束的入口（具体条件由 handler 判断：claim 的 takeover、wait 的 task_id 除外）。
	PauseGated bool
	// NewParams、NewResult 返回参数、结果类型的新指针（SPEC §6.5），用于解析和金样例。
	NewParams func() any
	NewResult func() any
}

func m[P, R any](name Method, roles Role, mutation, idem bool) MethodInfo {
	return MethodInfo{Name: name, Roles: roles, Mutation: mutation, Idempotent: idem,
		NewParams: func() any { return new(P) }, NewResult: func() any { return new(R) }}
}

func blocking(mi MethodInfo) MethodInfo   { mi.Blocking = true; return mi }
func pauseGated(mi MethodInfo) MethodInfo { mi.PauseGated = true; return mi }

const (
	roleWaitApproval = RolePending | RoleAgent | RoleSource
)

// Methods 是全部方法的冻结登记表（SPEC §6.5），顺序与 SPEC 一致。
var Methods = []MethodInfo{
	// §6.5.5 Common 与 §6.3
	m[HelloParams, HelloResult](MethodHello, RoleAll, false, false),
	m[StatusParams, StatusResult](MethodStatus, RoleAll, false, false),
	m[ClientsRegisterParams, ClientsRegisterResult](MethodClientsRegister, RoleAll, true, false),
	blocking(m[ClientsWaitApprovalParams, ClientsWaitApprovalResult](MethodClientsWaitApproval, roleWaitApproval, false, false)),
	// §6.5.1 Agent
	m[TasksListParams, TasksListResult](MethodTasksList, RoleAgent, false, false),
	pauseGated(blocking(m[TasksClaimParams, TaskLeaseResult](MethodTasksClaim, RoleAgent, true, true))),
	pauseGated(blocking(m[TasksWaitParams, TasksWaitResult](MethodTasksWait, RoleAgent, false, false))),
	m[TasksGetParams, TasksGetResult](MethodTasksGet, RoleAgent, false, false),
	m[TasksPlanParams, TaskResult](MethodTasksPlan, RoleAgent, true, true),
	m[TasksProgressParams, TaskResult](MethodTasksProgress, RoleAgent, true, true),
	m[TasksUpdateParams, TaskResult](MethodTasksUpdate, RoleAgent, true, true),
	m[TasksAskParams, TaskResult](MethodTasksAsk, RoleAgent, true, true),
	m[TasksSubmitParams, TaskResult](MethodTasksSubmit, RoleAgent, true, true),
	m[TasksReleaseParams, TaskResult](MethodTasksRelease, RoleAgent, true, true),
	pauseGated(m[TasksTrackParams, TaskLeaseResult](MethodTasksTrack, RoleAgent, true, true)),
	m[EmptyParams, AgentsHeartbeatResult](MethodAgentsHeartbeat, RoleAgent, false, false),
	// §6.5.2 Artifacts
	m[ArtifactsBeginParams, ArtifactsBeginResult](MethodArtifactsBegin, RoleAgent, true, true),
	m[ArtifactsChunkParams, ArtifactsChunkResult](MethodArtifactsChunk, RoleAgent, true, true),
	m[ArtifactsCommitParams, ArtifactsCommitResult](MethodArtifactsCommit, RoleAgent, true, true),
	// §6.5.3 Source
	m[ItemsPushParams, ItemsPushResult](MethodItemsPush, RoleSource, true, true),
	m[SourcesReportParams, MutationResult](MethodSourcesReport, RoleSource, true, true),
	// §6.5.4 UI
	blocking(m[SubscribeParams, SubscribeResult](MethodSubscribe, RoleUI, false, false)),
	m[NotifyAckParams, MutationResult](MethodNotifyAck, RoleUI, true, true),
	m[ItemsGetParams, ItemsGetResult](MethodItemsGet, RoleUI, false, false),
	m[ItemsArchiveParams, ItemsArchiveResult](MethodItemsArchive, RoleUI, false, false),
	m[ItemsCreateParams, ItemsCreateResult](MethodItemsCreate, RoleUI, true, true),
	m[ItemsAssignParams, UndoResult](MethodItemsAssign, RoleUI, true, true),
	m[ItemActionParams, UndoResult](MethodItemsTakeOver, RoleUI, true, true),
	m[ItemActionParams, UndoResult](MethodItemsRelease, RoleUI, true, true),
	m[ItemActionParams, UndoResult](MethodItemsAccept, RoleUI, true, true),
	m[ItemActionParams, UndoResult](MethodItemsDismiss, RoleUI, true, true),
	m[ItemActionParams, UndoResult](MethodItemsWake, RoleUI, true, true),
	m[ItemActionParams, MutationResult](MethodItemsReopen, RoleUI, true, true),
	m[ItemsAnswerParams, MutationResult](MethodItemsAnswer, RoleUI, true, true),
	m[ItemsRejectParams, UndoResult](MethodItemsReject, RoleUI, true, true),
	m[ItemsSnoozeParams, UndoResult](MethodItemsSnooze, RoleUI, true, true),
	m[ItemsUndoParams, MutationResult](MethodItemsUndo, RoleUI, true, true),
	// reply_source 的幂等由 Outbound 记录（id=request_id）承担，不走 §5.6 的幂等缓存（§9.7、§18.11）。
	m[ItemsReplySourceParams, ItemsReplySourceResult](MethodItemsReplySource, RoleUI, true, false),
	m[ItemsArtifactPathParams, ItemsArtifactPathResult](MethodItemsArtifactPath, RoleUI, false, false),
	m[ClientIDParams, MutationResult](MethodClientsApprove, RoleUI, true, true),
	m[ClientIDParams, MutationResult](MethodClientsReject, RoleUI, true, true),
	m[ClientIDParams, MutationResult](MethodClientsRemove, RoleUI, true, true),
	m[ClientIDParams, CodeResult](MethodClientsReissue, RoleUI, true, true),
	m[RouteParams, UndoResult](MethodRoutesAdd, RoleUI, true, true),
	m[RouteParams, UndoResult](MethodRoutesRemove, RoleUI, true, true),
	m[ServiceSetAcceptingParams, UndoResult](MethodServiceSetAccepting, RoleUI, true, true),
	m[EmptyParams, SettingsResult](MethodSettingsGet, RoleUI, false, false),
	m[SettingsPatchParams, SettingsPatchResult](MethodSettingsPatch, RoleUI, true, true),
	m[FeishuConfigureParams, MutationResult](MethodFeishuConfigure, RoleUI, true, true),
	m[EmptyParams, FeishuTestResult](MethodFeishuTest, RoleUI, false, false),
	m[FeishuPauseParams, MutationResult](MethodFeishuPause, RoleUI, true, true),
	m[MutationParams, CodeResult](MethodFeishuPairingCode, RoleUI, true, true),
	m[FeishuConfirmOwnerParams, MutationResult](MethodFeishuConfirmOwner, RoleUI, true, true),
	m[MutationParams, MutationResult](MethodFeishuUnbind, RoleUI, true, true),
	m[SourcesPauseParams, MutationResult](MethodSourcesPause, RoleUI, true, true),
	m[SourceIDParams, MutationResult](MethodSourcesRemove, RoleUI, true, true),
	m[DataExportParams, DataExportResult](MethodDataExport, RoleUI, false, false),
	m[DataClearParams, MutationResult](MethodDataClear, RoleUI, true, true),
	m[DebugTestItemParams, DebugTestItemResult](MethodDebugTestItem, RoleUI, false, false),
	m[LogTailParams, LogTailResult](MethodLogTail, RoleUI, false, false),
	// Folo 研究流程（AM-041）：只读候选与三个 UI 幂等变更；handler 在 W1 接入。
	m[ResearchListParams, ResearchListResult](MethodResearchList, RoleUI, false, false),
	m[ResearchLaunchParams, ResearchLaunchResult](MethodResearchLaunch, RoleUI, true, true),
	m[ResearchIgnoreParams, MutationResult](MethodResearchIgnore, RoleUI, true, true),
	m[FoloPauseParams, MutationResult](MethodFoloPause, RoleUI, true, true),
}

var methodIndex = func() map[Method]*MethodInfo {
	idx := make(map[Method]*MethodInfo, len(Methods))
	for i := range Methods {
		idx[Methods[i].Name] = &Methods[i]
	}
	return idx
}()

// LookupMethod 返回方法的冻结属性；未知方法返回 nil（对应 METHOD_NOT_FOUND，SPEC §5.10 第 1 级）。
func LookupMethod(name Method) *MethodInfo { return methodIndex[name] }

// ---- 通用参数与结果 ----
//
// 必填且“零值有意义”的标量（expected_version、accepting、paused、accept）用不带 omitempty 的指针：
// 缺省解析为 nil，handler 的参数校验据此返回 BAD_REQUEST(field=…)，而不是把缺省当成 0 或 false（§6.4、§5.10 第 5 级）。

// EmptyParams 是无参数方法的参数 `{}`（SPEC §6.5）。
type EmptyParams struct{}

// MutationParams 是所有幂等变更方法都接受的参数（SPEC §5.6）：request_id 1–64 字符，可缺省。
type MutationParams struct {
	RequestID string `json:"request_id,omitempty"`
}

// RequestKey exposes the decoded idempotency key to dispatch (§5.6).
func (p MutationParams) RequestKey() string { return p.RequestID }

// MutationResult 是所有变更方法结果都带的字段（SPEC §6.2）：事务提交后的全局 event_cursor。
type MutationResult struct {
	Cursor int64 `json:"cursor"`
}

// UndoResult 是可撤销动作的结果（SPEC §5.7）：undo_token 有效期 undo.window_ms。
type UndoResult struct {
	UndoToken string `json:"undo_token"`
	MutationResult
}

// CodeResult 是生成一次性码的结果（SPEC §6.5.4 clients.reissue、feishu.pairing_code）。
type CodeResult struct {
	Code      string `json:"code"`
	ExpiresAt Time   `json:"expires_at"`
	MutationResult
}

// ---- §6.5.5 Common ----

// HelloClient 是 hello 的 client 参数（SPEC §6.5.5）。kind 取值：`app`、`cli`（P00 选择，见变更申请）。
type HelloClient struct {
	Kind     string       `json:"kind"`
	Version  string       `json:"version"`
	Features List[string] `json:"features,omitempty"`
}

// HelloParams 是 hello 的参数（SPEC §6.5.5）。
type HelloParams struct {
	Client HelloClient `json:"client"`
}

// ProtocolRange 是协议版本范围（SPEC §6.5.5、§6.9）。
type ProtocolRange struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

// HelloService 是 hello 结果里的服务状态（SPEC §6.5.5）。
type HelloService struct {
	Accepting bool        `json:"accepting"`
	Mode      ServiceMode `json:"mode"`
}

// HelloResult 是 hello 的结果（SPEC §6.5.5）。
// instance_id 是 P00 增补（§4.1.12 Meta.instance_id，CLI 按实例存凭据需要，§7.1），见变更申请。
type HelloResult struct {
	ServerVersion string        `json:"server_version"`
	Protocol      ProtocolRange `json:"protocol"`
	Service       HelloService  `json:"service"`
	InstanceID    *string       `json:"instance_id"`        // 降级模式下为 null（AM-005）
	Features      List[string]  `json:"features,omitempty"` // AM-041：服务端已实现的能力；旧服务缺省
}

// StatusParams 是 status 的参数（SPEC §6.5.5）。
type StatusParams = EmptyParams

// StatusAgent 是 status 结果里的智能体在线情况（SPEC §6.5.5）。
type StatusAgent struct {
	Name   string `json:"name"`
	Online bool   `json:"online"`
}

// StatusSource 是 status 结果里的来源状态（SPEC §6.5.5）。
type StatusSource struct {
	ID     string       `json:"id"`
	Status SourceStatus `json:"status"`
}

// StatusResult 是 status 的结果（SPEC §6.5.5、§15）。匿名调用时，Accepting 及其后字段全部缺省。
type StatusResult struct {
	Healthy        bool                `json:"healthy"`
	Mode           ServiceMode         `json:"mode"`
	DegradedReason *string             `json:"degraded_reason"`
	ServerVersion  string              `json:"server_version"`
	UptimeS        int64               `json:"uptime_s"`
	Accepting      *bool               `json:"accepting,omitempty"`
	Socket         *string             `json:"socket,omitempty"`
	DataDir        *string             `json:"data_dir,omitempty"`
	Counts         *Counts             `json:"counts,omitempty"`
	Agents         *List[StatusAgent]  `json:"agents,omitempty"`
	Sources        *List[StatusSource] `json:"sources,omitempty"`
}

// ClientsRegisterParams 是 clients.register 的参数（SPEC §6.3）。不走幂等缓存。
type ClientsRegisterParams struct {
	Kind          ClientKind `json:"kind"`
	Name          string     `json:"name"`
	DisplayName   *string    `json:"display_name,omitempty"`
	Letter        *string    `json:"letter,omitempty"`
	ClientVersion *string    `json:"client_version,omitempty"`
	ReissueCode   *string    `json:"reissue_code,omitempty"`
}

// ClientsRegisterResult 是 clients.register 的结果（SPEC §6.3）。
// token 只在新建记录和重新发放凭据时返回；“token 匹配、返回当前状态”的情况下缺省。
type ClientsRegisterResult struct {
	CredentialGen int         `json:"credential_gen"` // §7.1：凭据丢失后重新发放时也可保存服务端代数。
	ClientID      string      `json:"client_id"`
	State         ClientState `json:"state"`
	Token         string      `json:"token,omitempty"`
	MutationResult
}

// ClientsWaitApprovalParams 是 clients.wait_approval 的参数（SPEC §6.3）：timeout_s ≤ 300。
type ClientsWaitApprovalParams struct {
	TimeoutS int `json:"timeout_s"`
}

// ClientsWaitApprovalResult 是 clients.wait_approval 的结果（SPEC §6.3）。
type ClientsWaitApprovalResult struct {
	State ClientState `json:"state"`
}

// ---- §6.5.1 Agent ----

// TaskScope 是 tasks.list 的范围（SPEC §6.5.1）。
type TaskScope string

// TaskScope 取值（SPEC §6.5.1）。
const (
	ScopeClaimable TaskScope = "claimable"
	ScopeMine      TaskScope = "mine"
	ScopeAll       TaskScope = "all"
)

// TasksListMax 是 tasks.list 最多返回的条数（SPEC §6.5.1）。
const TasksListMax = 200

// TasksListParams 是 tasks.list 的参数（SPEC §6.5.1）。
type TasksListParams struct {
	Scope TaskScope `json:"scope,omitempty"`
}

// TasksListResult 是 tasks.list 的结果（SPEC §6.5.1）。
type TasksListResult struct {
	Tasks List[TaskView] `json:"tasks"`
}

// TasksClaimParams 是 tasks.claim 的参数（SPEC §6.5.1、§18.3）。
// lease 为 P00 增补：§5.6 / §18.3 的“持有者再次领取返回原租约”需要客户端出示原租约，见变更申请。
type TasksClaimParams struct {
	MutationParams
	TaskID   *string `json:"task_id,omitempty"`
	Next     *bool   `json:"next,omitempty"`
	WaitS    *int    `json:"wait_s,omitempty"`
	Resume   *Resume `json:"resume,omitempty"`
	Takeover *bool   `json:"takeover,omitempty"`
	Lease    *string `json:"lease,omitempty"`
}

// TaskLeaseResult 是 tasks.claim、tasks.track 的结果（SPEC §6.5.1）：lease 原文只返回这一次（§5.9）。
type TaskLeaseResult struct {
	Task  TaskView `json:"task"`
	Lease string   `json:"lease"`
	MutationResult
}

// WaitReason 是 tasks.wait 的返回原因（SPEC §6.5.1）。
type WaitReason string

// WaitReason 取值（SPEC §6.5.1）。
const (
	WaitClaimable     WaitReason = "claimable"
	WaitRework        WaitReason = "rework"
	WaitAnswered      WaitReason = "answered"
	WaitRejected      WaitReason = "rejected"
	WaitAccepted      WaitReason = "accepted"
	WaitUserReleased  WaitReason = "user_released"
	WaitDismissed     WaitReason = "dismissed"
	WaitTakenOver     WaitReason = "taken_over"
	WaitClientRemoved WaitReason = "client_removed"
	WaitRestored      WaitReason = "restored"
	WaitTimeout       WaitReason = "timeout"
)

// TasksWaitParams 是 tasks.wait 的参数（SPEC §6.5.1、§18.4）。
type TasksWaitParams struct {
	TaskID      *string `json:"task_id,omitempty"`
	Lease       *string `json:"lease,omitempty"`
	AfterCursor *int64  `json:"after_cursor,omitempty"`
	TimeoutS    *int    `json:"timeout_s,omitempty"`
}

// TasksWaitResult 是 tasks.wait 的结果（SPEC §6.5.1）。超时时 task 为 null，reason 为 timeout。
type TasksWaitResult struct {
	Task   *TaskView  `json:"task"`
	Reason WaitReason `json:"reason"`
	Cursor int64      `json:"cursor"`
}

// TasksGetParams 是 tasks.get 的参数（SPEC §6.5.1）。
type TasksGetParams struct {
	TaskID string `json:"task_id"`
}

// TasksGetResult 是 tasks.get 的结果（SPEC §6.5.1）。
type TasksGetResult struct {
	Task TaskView `json:"task"`
}

// TaskResult 是持有者变更方法的结果（SPEC §6.5.1 `→ {task}`，加 cursor）。
type TaskResult struct {
	Task TaskView `json:"task"`
	MutationResult
}

// TasksPlanParams 是 tasks.plan 的参数（SPEC §6.5.1）：steps 1–20 条。
type TasksPlanParams struct {
	MutationParams
	TaskID string       `json:"task_id"`
	Lease  string       `json:"lease"`
	Steps  List[string] `json:"steps"`
}

// TasksProgressParams 是 tasks.progress 的参数（SPEC §6.5.1）。
type TasksProgressParams struct {
	MutationParams
	TaskID string  `json:"task_id"`
	Lease  string  `json:"lease"`
	Text   *string `json:"text,omitempty"`
	Step   *int    `json:"step,omitempty"`
	Done   *bool   `json:"done,omitempty"`
}

// TasksUpdateParams 是 tasks.update 的参数（SPEC §6.5.1）。
type TasksUpdateParams struct {
	MutationParams
	TaskID  string  `json:"task_id"`
	Lease   string  `json:"lease"`
	Title   *string `json:"title,omitempty"`
	Summary *string `json:"summary,omitempty"`
}

// TasksAskParams 是 tasks.ask 的参数（SPEC §6.5.1）：choices ≤4 条。
type TasksAskParams struct {
	MutationParams
	TaskID   string        `json:"task_id"`
	Lease    string        `json:"lease"`
	Question string        `json:"question"`
	Choices  *List[string] `json:"choices,omitempty"`
}

// TasksSubmitParams 是 tasks.submit 的参数（SPEC §6.5.1、§18.5）。
type TasksSubmitParams struct {
	MutationParams
	TaskID      string        `json:"task_id"`
	Lease       string        `json:"lease"`
	Summary     string        `json:"summary"`
	ArtifactIDs *List[string] `json:"artifact_ids,omitempty"`
}

// TasksReleaseParams 是 tasks.release 的参数（SPEC §6.5.1）：reason ≤200 字符。
type TasksReleaseParams struct {
	MutationParams
	TaskID string  `json:"task_id"`
	Lease  string  `json:"lease"`
	Reason *string `json:"reason,omitempty"`
}

// TasksTrackParams 是 tasks.track 的参数（SPEC §6.5.1、§8.4）。
type TasksTrackParams struct {
	MutationParams
	Title   string  `json:"title"`
	Summary *string `json:"summary,omitempty"`
	Resume  *Resume `json:"resume,omitempty"`
}

// AgentsHeartbeatResult 是 agents.heartbeat 的结果（SPEC §6.5.1）。
type AgentsHeartbeatResult struct {
	ServerTime Time `json:"server_time"`
}

// ---- §6.5.2 Artifacts ----

// ArtifactsBeginParams 是 artifacts.begin 的参数（SPEC §6.5.2）。
type ArtifactsBeginParams struct {
	MutationParams
	TaskID  string `json:"task_id"`
	Lease   string `json:"lease"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
	ExecBit bool   `json:"exec_bit"`
}

// ArtifactsBeginResult 是 artifacts.begin 的结果（SPEC §6.5.2）。
type ArtifactsBeginResult struct {
	UploadID   string `json:"upload_id"`
	ChunkBytes int    `json:"chunk_bytes"`
	MutationResult
}

// ArtifactsChunkParams 是 artifacts.chunk 的参数（SPEC §6.5.2）：data 为 base64。
type ArtifactsChunkParams struct {
	MutationParams
	UploadID string `json:"upload_id"`
	Lease    string `json:"lease"`
	Offset   int64  `json:"offset"`
	Data     string `json:"data"`
}

// ArtifactsChunkResult 是 artifacts.chunk 的结果（SPEC §6.5.2）。
type ArtifactsChunkResult struct {
	Received int64 `json:"received"`
	MutationResult
}

// ArtifactsCommitParams 是 artifacts.commit 的参数（SPEC §6.5.2）。
type ArtifactsCommitParams struct {
	MutationParams
	UploadID string `json:"upload_id"`
	Lease    string `json:"lease"`
}

// ArtifactsCommitResult 是 artifacts.commit 的结果（SPEC §6.5.2）。
type ArtifactsCommitResult struct {
	ArtifactID string `json:"artifact_id"`
	MutationResult
}

// ---- §6.5.3 Source ----

// ItemsPushParams 是 items.push 的参数（SPEC §6.5.3、§9.3）。kind 缺省为 task。
type ItemsPushParams struct {
	MutationParams
	Ref          string   `json:"ref"`
	Title        string   `json:"title"`
	Summary      *string  `json:"summary,omitempty"`
	Kind         PushKind `json:"kind,omitempty"`
	ChannelLabel *string  `json:"channel_label,omitempty"`
	SenderLabel  *string  `json:"sender_label,omitempty"`
	URL          *string  `json:"url,omitempty"`
	Assign       *string  `json:"assign,omitempty"`
	WaitOnLabel  *string  `json:"wait_on_label,omitempty"`
}

// ItemsPushResult 是 items.push 的结果（SPEC §6.5.3、§5.6 自然幂等）。
type ItemsPushResult struct {
	ItemID       Id   `json:"item_id"`
	Deduplicated bool `json:"deduplicated"`
	MutationResult
}

// SourcesReportParams 是 sources.report 的参数（SPEC §6.5.3）：status 为 ok、auth_failed 或 error。
type SourcesReportParams struct {
	MutationParams
	Status  ReportStatus `json:"status"`
	Message *string      `json:"message,omitempty"`
}

// ---- §6.5.4 UI ----

// SubscribeResult 是 subscribe 的成功信封结果：服务先回一个 ok 信封，再推事件（SPEC §6.6；P00 选择，见变更申请）。
type SubscribeResult struct{}

// NotifyAckParams 是 notify.ack 的参数（SPEC §6.5.4、§12.4）。
type NotifyAckParams struct {
	MutationParams
	IDs List[string] `json:"ids"`
}

// ItemsGetParams 是 items.get 的参数（SPEC §6.5.4）。
type ItemsGetParams struct {
	ItemID string `json:"item_id"`
}

// ItemsGetResult 是 items.get 的结果（SPEC §6.5.4）：带完整时间线。
type ItemsGetResult struct {
	Item ItemView `json:"item"`
}

// ArchiveCursor 是归档分页游标（SPEC §6.5.4 items.archive）：按 (closed_at desc, seq desc)。
type ArchiveCursor struct {
	ClosedAt Time  `json:"closed_at"`
	Seq      int64 `json:"seq"`
}

// ItemsArchiveParams 是 items.archive 的参数（SPEC §6.5.4）：limit 1–200。
type ItemsArchiveParams struct {
	Before *ArchiveCursor `json:"before,omitempty"`
	Limit  *int           `json:"limit,omitempty"`
}

// ItemsArchiveResult 是 items.archive 的结果（SPEC §6.5.4）。
type ItemsArchiveResult struct {
	Items List[ItemView] `json:"items"`
	Next  *ArchiveCursor `json:"next"`
}

// AssignToKind 是 items.create 的 assign_to.kind（SPEC §6.5.4）。
type AssignToKind string

// AssignToKind 取值（SPEC §6.5.4，对应 T2、T3、T3b）。
const (
	AssignToSelf  AssignToKind = "self"
	AssignToAgent AssignToKind = "agent"
	AssignToPool  AssignToKind = "pool"
)

// AssignTo 是 items.create 的 assign_to（SPEC §6.5.4）。kind=agent 时 client_id 必填，其余缺省。
type AssignTo struct {
	Kind     AssignToKind `json:"kind"`
	ClientID *string      `json:"client_id,omitempty"`
}

// ItemsCreateParams 是 items.create 的参数（SPEC §6.5.4）：title 1–120。
type ItemsCreateParams struct {
	MutationParams
	Title    string   `json:"title"`
	AssignTo AssignTo `json:"assign_to"`
}

// ItemsCreateResult 是 items.create 的结果（SPEC §6.5.4）。
type ItemsCreateResult struct {
	ItemID Id `json:"item_id"`
	MutationResult
}

// ItemsAssignParams 是 items.assign 的参数（SPEC §6.5.4、T4）：client_id 必填，为 null 表示取消指派；
// 缺省时 ClientID.Present=false，handler 返回 BAD_REQUEST(field=client_id)。
type ItemsAssignParams struct {
	MutationParams
	ItemID          string                `json:"item_id"`
	ClientID        NullableField[string] `json:"client_id"`
	ExpectedVersion *int64                `json:"expected_version" wire:"nonnull"`
}

// ItemActionParams 是 items.take_over/release/accept/dismiss/wake/reopen 的参数（SPEC §6.5.4）。
type ItemActionParams struct {
	MutationParams
	ItemID          string `json:"item_id"`
	ExpectedVersion *int64 `json:"expected_version" wire:"nonnull"`
}

// ItemsAnswerParams 是 items.answer 的参数（SPEC §6.5.4、T11）：text 1–2000。
type ItemsAnswerParams struct {
	MutationParams
	ItemID          string `json:"item_id"`
	Text            string `json:"text"`
	ExpectedVersion *int64 `json:"expected_version" wire:"nonnull"`
}

// ItemsRejectParams 是 items.reject 的参数（SPEC §6.5.4、T16）：feedback 1–1000。
type ItemsRejectParams struct {
	MutationParams
	ItemID          string `json:"item_id"`
	Feedback        string `json:"feedback"`
	ExpectedVersion *int64 `json:"expected_version" wire:"nonnull"`
}

// ItemsSnoozeParams 是 items.snooze 的参数（SPEC §6.5.4、T17、§5.5）。
type ItemsSnoozeParams struct {
	MutationParams
	ItemID          string       `json:"item_id"`
	Option          SnoozeOption `json:"option"`
	ExpectedVersion *int64       `json:"expected_version" wire:"nonnull"`
}

// ItemsUndoParams 是 items.undo 的参数（SPEC §6.5.4、§5.7）。
type ItemsUndoParams struct {
	MutationParams
	UndoToken string `json:"undo_token"`
}

// ItemsReplySourceParams 是 items.reply_source 的参数（SPEC §6.5.4、§9.7）：text 1–2000。
// 这里 request_id 实际必填：它就是 Outbound.id 和飞书幂等键（§9.7）。
type ItemsReplySourceParams struct {
	MutationParams
	ItemID string `json:"item_id"`
	Text   string `json:"text"`
}

// ItemsReplySourceResult 是 items.reply_source 的结果（SPEC §6.5.4）：state 恒为 "sent"。
type ItemsReplySourceResult struct {
	OutboundID string `json:"outbound_id"`
	State      string `json:"state"`
	MutationResult
}

// ItemsArtifactPathParams 是 items.artifact_path 的参数（SPEC §6.5.4）。
type ItemsArtifactPathParams struct {
	ArtifactID string `json:"artifact_id"`
}

// ItemsArtifactPathResult 是 items.artifact_path 的结果（SPEC §6.5.4）。
type ItemsArtifactPathResult struct {
	Path       string     `json:"path"`
	OpenPolicy OpenPolicy `json:"open_policy"`
}

// ClientIDParams 是 clients.approve/reject/remove/reissue 的参数（SPEC §6.5.4）。
type ClientIDParams struct {
	MutationParams
	ClientID string `json:"client_id"`
}

// RouteParams 是 routes.add/remove 的参数（SPEC §6.5.4、§10）。
type RouteParams struct {
	MutationParams
	SourceID string `json:"source_id"`
	ClientID string `json:"client_id"`
}

// ServiceSetAcceptingParams 是 service.set_accepting 的参数（SPEC §6.5.4、§5.4）。
type ServiceSetAcceptingParams struct {
	MutationParams
	Accepting *bool `json:"accepting" wire:"nonnull"`
}

// SettingsResult 是 settings.get 的结果（SPEC §6.5.4）。
type SettingsResult struct {
	Settings Settings `json:"settings"`
}

// SettingsPatchParams 是 settings.patch 的参数（SPEC §6.5.4、§14.2）：整体校验。
type SettingsPatchParams struct {
	MutationParams
	Changes Settings `json:"changes"`
}

// SettingsPatchResult 是 settings.patch 的结果（SPEC §6.5.4）。
type SettingsPatchResult struct {
	Settings Settings `json:"settings"`
	MutationResult
}

// FeishuConfigureParams 是 feishu.configure 的参数（SPEC §6.5.4、§9.4.1）：app_secret 缺省表示不改。
type FeishuConfigureParams struct {
	MutationParams
	AppID     string  `json:"app_id"`
	AppSecret *string `json:"app_secret,omitempty"`
}

// FeishuTestResult 是 feishu.test 的结果（SPEC §6.5.4、§9.4.3）。
type FeishuTestResult struct {
	OK        bool   `json:"ok"`
	LatencyMS *int64 `json:"latency_ms,omitempty"`
	Message   string `json:"message"`
}

// FeishuPauseParams 是 feishu.pause 的参数（SPEC §6.5.4）。
type FeishuPauseParams struct {
	MutationParams
	Paused *bool `json:"paused" wire:"nonnull"`
}

// FeishuConfirmOwnerParams 是 feishu.confirm_owner 的参数（SPEC §6.5.4、§9.4.2）。
type FeishuConfirmOwnerParams struct {
	MutationParams
	OpenID string `json:"open_id"`
	Accept *bool  `json:"accept" wire:"nonnull"`
}

// SourcesPauseParams 是 sources.pause 的参数（SPEC §6.5.4、§9.3）。
type SourcesPauseParams struct {
	MutationParams
	SourceID string `json:"source_id"`
	Paused   *bool  `json:"paused" wire:"nonnull"`
}

// SourceIDParams 是 sources.remove 的参数（SPEC §6.5.4）。
type SourceIDParams struct {
	MutationParams
	SourceID string `json:"source_id"`
}

// DataExportParams 是 data.export 的参数（SPEC §6.5.4、§13.4）。cursor 是导出分片游标，与 event_cursor 无关。
type DataExportParams struct {
	Cursor *string `json:"cursor,omitempty"`
}

// DataExportResult 是 data.export 的结果（SPEC §6.5.4）。
type DataExportResult struct {
	Chunk string  `json:"chunk"`
	Next  *string `json:"next"`
}

// DataClearConfirm 是 data.clear 要求的确认字符串（SPEC §6.5.4）。
const DataClearConfirm = "CLEAR"

// DataClearParams 是 data.clear 的参数（SPEC §6.5.4、§13.4）。
type DataClearParams struct {
	MutationParams
	Confirm string `json:"confirm"`
}

// DebugTestItemParams 是 debug.test_item 的参数（SPEC §6.5.4、§10）。
type DebugTestItemParams struct {
	SourceID string `json:"source_id"`
}

// DebugTestItemResult 是 debug.test_item 的结果（SPEC §6.5.4）。
type DebugTestItemResult struct {
	Eligible List[ClientRef] `json:"eligible"`
	Label    string          `json:"label"`
}

// LogTailParams 是 log.tail 的参数（SPEC §6.5.4）：limit 1–500。
type LogTailParams struct {
	Limit *int `json:"limit,omitempty"`
}

// LogTailResult 是 log.tail 的结果（SPEC §6.5.4）。
type LogTailResult struct {
	Lines List[LogLine] `json:"lines"`
}

// CursorSetter 由所有嵌入 MutationResult 的结果类型实现；变更执行器在事务内用它填写 cursor（SPEC §6.2、§6.7）。
type CursorSetter interface{ SetCursor(cursor int64) }

// SetCursor 实现 CursorSetter。
func (r *MutationResult) SetCursor(cursor int64) { r.Cursor = cursor }
