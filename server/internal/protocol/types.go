package protocol

// Id 是事项编号的规范形式 task_NNN（SPEC §6.4 `type Id`、§4.2）。
type Id = string

// Kind 是事项类型（SPEC §6.4、§4.1.1）。
type Kind string

// Kind 取值（SPEC §4.1.1）。
const (
	KindTask  Kind = "task"
	KindSelf  Kind = "self"
	KindWait  Kind = "wait"
	KindAlert Kind = "alert"
)

// State 是事项状态（SPEC §6.4、§5.1）。
type State string

// State 取值（SPEC §5.1）。
const (
	StatePending        State = "pending"
	StateInProgress     State = "in_progress"
	StateWaitingInput   State = "waiting_input"
	StateAwaitingReview State = "awaiting_review"
	StateTodo           State = "todo"
	StateAlertOpen      State = "alert_open"
	StateSnoozed        State = "snoozed"
	StateWaitingOn      State = "waiting_on"
	StateDone           State = "done"
	StateResolved       State = "resolved"
)

// AllStates 按 SPEC §5.1 表格顺序列出全部状态。
var AllStates = []State{StatePending, StateInProgress, StateWaitingInput, StateAwaitingReview, StateTodo,
	StateAlertOpen, StateSnoozed, StateWaitingOn, StateDone, StateResolved}

// Group 是分组（SPEC §6.4、§5.2）。
type Group string

// Group 取值（SPEC §5.2）。
const (
	GroupNeed    Group = "need"
	GroupPending Group = "pending"
	GroupRunning Group = "running"
	GroupLater   Group = "later"
	GroupDone    Group = "done"
	GroupHidden  Group = "hidden"
)

// GroupOf 返回状态所属分组（SPEC §5.1、§5.2）。这是纯映射，不含业务判断。
func GroupOf(s State) Group {
	switch s {
	case StateWaitingInput, StateAwaitingReview, StateTodo, StateAlertOpen:
		return GroupNeed
	case StatePending:
		return GroupPending
	case StateInProgress:
		return GroupRunning
	case StateSnoozed, StateWaitingOn:
		return GroupLater
	case StateDone:
		return GroupDone
	default:
		return GroupHidden
	}
}

// Trust 是事项来源的信任级别（SPEC §6.4、§4.1.1 origin.trust）。
type Trust string

// Trust 取值（SPEC §4.1.1）。
const (
	TrustOwner      Trust = "owner"
	TrustThirdParty Trust = "third_party"
	TrustAgent      Trust = "agent"
)

// ContentTrust 表示标题、摘要文字是否来自第三方（SPEC §4.1.1 origin.content_trust）。
type ContentTrust string

// ContentTrust 取值（SPEC §4.1.1）。
const (
	ContentTrustOwner      ContentTrust = "owner"
	ContentTrustThirdParty ContentTrust = "third_party"
)

// SourceType 是事项来源类型（SPEC §6.4 Origin.source_type；SourceView.type 不含 agent）。
type SourceType string

// SourceType 取值（SPEC §4.1.1、§4.1.9）。
const (
	SourceTypeManual SourceType = "manual"
	SourceTypeCLI    SourceType = "cli"
	SourceTypeFeishu SourceType = "feishu"
	SourceTypeAgent  SourceType = "agent"
	SourceTypeFolo   SourceType = "folo"
)

// 固定来源 ID（SPEC §4.1.9）。命令行来源为 SourceIDCLIPrefix + client_id。
const (
	SourceIDManual    = "src_manual"
	SourceIDFeishu    = "src_feishu"
	SourceIDCLIPrefix = "src_cli_"
)

// SnoozeOption 是搁置选项键（SPEC §6.4、§5.5）。
type SnoozeOption string

// SnoozeOption 取值（SPEC §5.5）。
const (
	Snooze10m      SnoozeOption = "10m"
	Snooze1h       SnoozeOption = "1h"
	SnoozeTonight  SnoozeOption = "tonight"
	SnoozeTomorrow SnoozeOption = "tomorrow"
)

// AlertCode 是系统提醒代码（SPEC §6.4、§9.6）。
type AlertCode string

// AlertCode 取值（SPEC §9.6）。
const (
	AlertSourceAuth     AlertCode = "SOURCE_AUTH"
	AlertSourceError    AlertCode = "SOURCE_ERROR"
	AlertClientApproval AlertCode = "CLIENT_APPROVAL"
)

// StepStatus 是计划步骤状态（SPEC §6.4 Step.status、§4.1.2）。
type StepStatus string

// StepStatus 取值（SPEC §4.1.2）。
const (
	StepTodo  StepStatus = "todo"
	StepDoing StepStatus = "doing"
	StepDone  StepStatus = "done"
)

// OpenPolicy 是成果文件的打开策略（SPEC §6.4 ArtifactMeta.open_policy、§13.3、§17.5）。
type OpenPolicy string

// OpenPolicy 取值（SPEC §13.3）。
const (
	OpenPreview    OpenPolicy = "preview"
	OpenRevealOnly OpenPolicy = "reveal_only"
)

// ResumeTemplate 是「回到 X」的模板名（SPEC §6.4 Resume.template、§8.3）。
type ResumeTemplate string

// ResumeTemplate 取值（SPEC §8.3）。
const (
	ResumeCindy      ResumeTemplate = "cindy"
	ResumeClaudeCode ResumeTemplate = "claude-code"
	ResumeCodex      ResumeTemplate = "codex"
)

// CloseReason 是闭环原因（SPEC §6.4 ItemView.close_reason、§4.1.1）。
type CloseReason string

// CloseReason 取值（SPEC §4.1.1）。
const (
	CloseAccepted  CloseReason = "accepted"
	CloseDismissed CloseReason = "dismissed"
)

// ClientKind 是客户端类型（SPEC §6.4 ClientView.kind、§4.1.8）。
type ClientKind string

// ClientKind 取值（SPEC §4.1.8）。
const (
	ClientAgent  ClientKind = "agent"
	ClientSource ClientKind = "source"
)

// ClientState 是客户端记录状态（SPEC §4.1.8）。ClientView 不会出现 removed（§6.4）。
type ClientState string

// ClientState 取值（SPEC §4.1.8）。
const (
	ClientPending  ClientState = "pending"
	ClientApproved ClientState = "approved"
	ClientRejected ClientState = "rejected"
	ClientRemoved  ClientState = "removed"
	ClientExpired  ClientState = "expired"
)

// SourceStatus 是来源状态（SPEC §4.1.9；SourceView.status 在线上是 string）。
type SourceStatus = string

// SourceStatus 取值（SPEC §4.1.9）。
const (
	SourceOK                SourceStatus = "ok"
	SourcePaused            SourceStatus = "paused"
	SourceDisconnected      SourceStatus = "disconnected"
	SourceAuthFailed        SourceStatus = "auth_failed"
	SourceSecretUnavailable SourceStatus = "secret_unavailable"
	SourceError             SourceStatus = "error"
	SourceUnconfigured      SourceStatus = "unconfigured"
	SourceRemoved           SourceStatus = "removed"
)

// ServiceMode 是服务运行模式（SPEC §6.4 ServiceView.mode、§16 F8）。
type ServiceMode string

// ServiceMode 取值（SPEC §16 F8）。
const (
	ModeNormal   ServiceMode = "normal"
	ModeDegraded ServiceMode = "degraded"
)

// LeaseEndReason 是租约结束原因（SPEC §4.1.6），也是 TASK_NOT_HELD 的 details.reason（§5.9）。
type LeaseEndReason string

// LeaseEndReason 取值（SPEC §4.1.6、§5.9）。
const (
	LeaseSubmitted     LeaseEndReason = "submitted"
	LeaseReleased      LeaseEndReason = "released"
	LeaseUserReleased  LeaseEndReason = "user_released"
	LeaseDismissed     LeaseEndReason = "dismissed"
	LeaseTakenOver     LeaseEndReason = "taken_over"
	LeaseClientRemoved LeaseEndReason = "client_removed"
	// LeaseReissued：同一请求重放时旧租约被换成新租约（AM-002 P00-21 的重放轮换、AM-008）。
	LeaseReissued LeaseEndReason = "reissued"
	// LeaseUnknown 只用于 TASK_NOT_HELD 的 details.reason：这个 lease 从来不属于该事项（§5.9）。
	LeaseUnknown LeaseEndReason = "unknown_lease"
)

// UntrustedField 是 TaskView.untrusted_fields 的取值（SPEC §6.4、§17.6）。
type UntrustedField string

// UntrustedField 取值（SPEC §6.4）。
const (
	UntrustedTitle           UntrustedField = "title"
	UntrustedSummary         UntrustedField = "summary"
	UntrustedSenderLabel     UntrustedField = "origin.sender_label"
	UntrustedResearchSources UntrustedField = "research.sources"
)

// ClientRef 是对客户端的引用（SPEC §6.4 ClientRef）。
type ClientRef struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Letter      string `json:"letter"`
	Removed     bool   `json:"removed"`
}

// OriginRef 是来源私有引用（SPEC §6.4 Origin.ref，§4.1.1、§9.4.4）。四个字段都可缺省。
type OriginRef struct {
	ChatID    *string `json:"chat_id,omitempty"`
	MessageID *string `json:"message_id,omitempty"`
	RootID    *string `json:"root_id,omitempty"`
	Key       *string `json:"key,omitempty"`
}

// Origin 是事项的来源信息（SPEC §6.4 Origin、§4.1.1）。
type Origin struct {
	SourceID     *string      `json:"source_id"`
	SourceType   SourceType   `json:"source_type"`
	ChannelLabel string       `json:"channel_label"`
	SenderLabel  *string      `json:"sender_label"`
	URL          *string      `json:"url"`
	Ref          *OriginRef   `json:"ref"`
	Trust        Trust        `json:"trust"`
	ContentTrust ContentTrust `json:"content_trust"`
	ReceivedAt   Time         `json:"received_at"`
}

// Step 是计划步骤（SPEC §6.4 Step、§4.1.2）。
type Step struct {
	Index  int        `json:"index"`
	Title  string     `json:"title"`
	Status StepStatus `json:"status"`
}

// Exchange 是一次问答（SPEC §6.4 Exchange、§4.1.3）。
type Exchange struct {
	Round      int          `json:"round"`
	Seq        int          `json:"seq"`
	Question   string       `json:"question"`
	Choices    List[string] `json:"choices"`
	AskedAt    Time         `json:"asked_at"`
	Answer     *string      `json:"answer"`
	AnsweredAt *Time        `json:"answered_at"`
	Withdrawn  bool         `json:"withdrawn"`
}

// ArtifactMeta 是成果文件元数据（SPEC §6.4 ArtifactMeta、§4.1.5）。
type ArtifactMeta struct {
	ID         string     `json:"id"`
	Round      int        `json:"round"`
	Name       string     `json:"name"`
	Size       int64      `json:"size"`
	SHA256     string     `json:"sha256"`
	UTI        string     `json:"uti"`
	OpenPolicy OpenPolicy `json:"open_policy"`
	Missing    bool       `json:"missing"`
}

// Submission 是一次提交（SPEC §6.4 Submission、§4.1.4）。
type Submission struct {
	Round       int                `json:"round"`
	Summary     string             `json:"summary"`
	Artifacts   List[ArtifactMeta] `json:"artifacts"`
	SubmittedAt Time               `json:"submitted_at"`
	By          ClientRef          `json:"by"`
}

// Resume 是「回到 X」的目标（SPEC §6.4 Resume、§8.3）。
type Resume struct {
	Template  ResumeTemplate `json:"template"`
	SessionID string         `json:"session_id"`
	Cwd       *string        `json:"cwd"`
}

// TimelineType 是时间线事件类型（SPEC §6.4 TimelineType、§5.3 最后一列）。
type TimelineType string

// TimelineType 取值（SPEC §6.4）。
const (
	TLItemCreated         TimelineType = "item.created"
	TLItemQueued          TimelineType = "item.queued"
	TLItemAssigned        TimelineType = "item.assigned"
	TLItemUnassigned      TimelineType = "item.unassigned"
	TLItemTakenOver       TimelineType = "item.taken_over"
	TLTaskClaimed         TimelineType = "task.claimed"
	TLTaskTakenOver       TimelineType = "task.taken_over"
	TLTaskTracked         TimelineType = "task.tracked"
	TLTaskPlanSet         TimelineType = "task.plan_set"
	TLTaskStepDone        TimelineType = "task.step_done"
	TLTaskUpdated         TimelineType = "task.updated"
	TLTaskAsked           TimelineType = "task.asked"
	TLTaskAnswered        TimelineType = "task.answered"
	TLTaskSubmitted       TimelineType = "task.submitted"
	TLItemAwaitingReview  TimelineType = "item.awaiting_review"
	TLTaskReleasedByAgent TimelineType = "task.released_by_agent"
	TLTaskReleasedByUser  TimelineType = "task.released_by_user"
	TLItemAccepted        TimelineType = "item.accepted"
	TLItemRejected        TimelineType = "item.rejected"
	TLItemSnoozed         TimelineType = "item.snoozed"
	TLItemWoken           TimelineType = "item.woken"
	TLItemReopened        TimelineType = "item.reopened"
	TLItemDismissed       TimelineType = "item.dismissed"
	TLTaskHolderRemoved   TimelineType = "task.holder_removed"
	TLAlertRaised         TimelineType = "alert.raised"
	TLAlertResolved       TimelineType = "alert.resolved"
	TLItemReplySent       TimelineType = "item.reply_sent"
)

// AllTimelineTypes 按 SPEC §6.4 顺序列出全部时间线类型。
var AllTimelineTypes = []TimelineType{
	TLItemCreated, TLItemQueued, TLItemAssigned, TLItemUnassigned, TLItemTakenOver,
	TLTaskClaimed, TLTaskTakenOver, TLTaskTracked, TLTaskPlanSet, TLTaskStepDone,
	TLTaskUpdated, TLTaskAsked, TLTaskAnswered, TLTaskSubmitted, TLItemAwaitingReview,
	TLTaskReleasedByAgent, TLTaskReleasedByUser, TLItemAccepted, TLItemRejected,
	TLItemSnoozed, TLItemWoken, TLItemReopened, TLItemDismissed, TLTaskHolderRemoved,
	TLAlertRaised, TLAlertResolved, TLItemReplySent,
}

// TimelineData 是时间线事件的 data（SPEC §6.4 TimelineEvent.data）：必填对象，nil 序列化为 {}。
// 已知键见 TimelineData* 常量；其余键自由（`[k: string]: unknown`）。
type TimelineData map[string]any

// TimelineEvent.data 的已知键（SPEC §6.4）。
const (
	TimelineDataReason = "reason"
	TimelineDataRound  = "round"
	TimelineDataBy     = "by"
	TimelineDataOption = "option"
)

// TimelineEvent 是时间线事件（SPEC §6.4 TimelineEvent、§4.1.7）。
// actor 取值：`user`、`agent:<client_id>`、`source:<source_id>`、`system`（§4.1.7）。
type TimelineEvent struct {
	Seq   int64        `json:"seq"`
	At    Time         `json:"at"`
	Actor string       `json:"actor"`
	Type  TimelineType `json:"type"`
	Text  string       `json:"text"`
	Data  TimelineData `json:"data"`
}

// SnoozeView 是 ItemView.snooze（SPEC §6.4、§4.1.1 snooze）。
type SnoozeView struct {
	Until       *Time         `json:"until"`
	Option      *SnoozeOption `json:"option"`
	Label       string        `json:"label"`
	ResumeState State         `json:"resume_state"`
}

// AlertView 是 ItemView.alert（SPEC §6.4、§4.1.1 alert、§9.6）。
type AlertView struct {
	Code      AlertCode    `json:"code"`
	SubjectID string       `json:"subject_id"`
	Message   string       `json:"message"`
	Affected  List[string] `json:"affected"`
}

// ItemView 是给 App 的事项视图（SPEC §6.4 ItemView）。
// Timeline 只在 items.get 中返回（`timeline?`），其他场合为 nil 并被省略。
type ItemView struct {
	ID               Id                   `json:"id"`
	Kind             Kind                 `json:"kind"`
	State            State                `json:"state"`
	Group            Group                `json:"group"`
	Title            string               `json:"title"`
	Summary          string               `json:"summary"`
	Origin           Origin               `json:"origin"`
	Research         *ResearchBriefView   `json:"research,omitempty"`
	Assignee         *ClientRef           `json:"assignee"`
	Holder           *ClientRef           `json:"holder"`
	Executor         *ClientRef           `json:"executor"`
	Round            int                  `json:"round"`
	Plan             List[Step]           `json:"plan"`
	ProgressText     string               `json:"progress_text"`
	ProgressAt       *Time                `json:"progress_at"`
	ProgressRev      int64                `json:"progress_rev"`
	Question         *Exchange            `json:"question"`
	ReworkFeedback   *string              `json:"rework_feedback"`
	Submissions      List[Submission]     `json:"submissions"`
	Resume           *Resume              `json:"resume"`
	Snooze           *SnoozeView          `json:"snooze"`
	WaitOnLabel      *string              `json:"wait_on_label"`
	Alert            *AlertView           `json:"alert"`
	Tracked          bool                 `json:"tracked"`
	EligibilityLabel *string              `json:"eligibility_label"`
	CloseReason      *CloseReason         `json:"close_reason"`
	CreatedAt        Time                 `json:"created_at"`
	UpdatedAt        Time                 `json:"updated_at"`
	StateEnteredAt   Time                 `json:"state_entered_at"`
	GroupEnteredAt   Time                 `json:"group_entered_at"`
	ClosedAt         *Time                `json:"closed_at"`
	Version          int64                `json:"version"`
	Timeline         *List[TimelineEvent] `json:"timeline,omitempty"`
}

// TaskOrigin 是 TaskView.origin（SPEC §6.4）：智能体能看到的来源信息子集。
type TaskOrigin struct {
	SourceType   string  `json:"source_type"`
	ChannelLabel string  `json:"channel_label"`
	SenderLabel  *string `json:"sender_label"`
	URL          *string `json:"url"`
	Ref          *Object `json:"ref"`
	Trust        Trust   `json:"trust"`
}

// TaskView 是给智能体的任务视图（SPEC §6.4 TaskView）。不含 self/wait/alert 类信息。
type TaskView struct {
	ID                 Id                   `json:"id"`
	State              State                `json:"state"`
	Round              int                  `json:"round"`
	Title              string               `json:"title"`
	Summary            string               `json:"summary"`
	UntrustedFields    List[UntrustedField] `json:"untrusted_fields"`
	Origin             TaskOrigin           `json:"origin"`
	Research           *ResearchBriefView   `json:"research,omitempty"`
	Assignee           *string              `json:"assignee"`
	HeldByMe           bool                 `json:"held_by_me"`
	Plan               List[Step]           `json:"plan"`
	ProgressText       string               `json:"progress_text"`
	Exchanges          List[Exchange]       `json:"exchanges"`
	ReworkFeedback     *string              `json:"rework_feedback"`
	PreviousSubmission *Submission          `json:"previous_submission"`
	CreatedAt          Time                 `json:"created_at"`
}

// ClientView 是客户端视图（SPEC §6.4 ClientView）。online 对命令行来源为 null。
type ClientView struct {
	ID               string          `json:"id"`
	Kind             ClientKind      `json:"kind"`
	Name             string          `json:"name"`
	DisplayName      string          `json:"display_name"`
	Letter           string          `json:"letter"`
	State            ClientViewState `json:"state"`
	Online           *bool           `json:"online"`
	LastSeenAt       *Time           `json:"last_seen_at"`
	HeldCount        int             `json:"held_count"`
	TrackedOpenCount int             `json:"tracked_open_count"`
	CreatedAt        Time            `json:"created_at"`
	ApprovedAt       *Time           `json:"approved_at"`
}

// FeishuView 是 SourceView.feishu（SPEC §6.4）。只有 src_feishu 带这个字段。
type FeishuView struct {
	AppID         *string `json:"app_id"`
	SecretSet     bool    `json:"secret_set"`
	BotName       *string `json:"bot_name"`
	TenantName    *string `json:"tenant_name"`
	OwnerLabel    *string `json:"owner_label"`
	PairingActive bool    `json:"pairing_active"`
}

// SourceView 是来源视图（SPEC §6.4 SourceView、§4.1.9）。
type SourceView struct {
	ID            string         `json:"id"`
	Type          SourceViewType `json:"type"`
	DisplayName   string         `json:"display_name"`
	Letter        string         `json:"letter"`
	Status        SourceStatus   `json:"status"`
	StatusMessage string         `json:"status_message"`
	LastEventAt   *Time          `json:"last_event_at"`
	Routable      bool           `json:"routable"`
	Config        Object         `json:"config"`
	Feishu        *FeishuView    `json:"feishu,omitempty"`
}

// Counts 是各分组计数（SPEC §6.4 Counts、§5.2）。
type Counts struct {
	Need    int `json:"need"`
	Pending int `json:"pending"`
	Running int `json:"running"`
	Later   int `json:"later"`
}

// ServiceView 是服务状态视图（SPEC §6.4 ServiceView）。
type ServiceView struct {
	Accepting      bool        `json:"accepting"`
	Mode           ServiceMode `json:"mode"`
	DegradedReason *string     `json:"degraded_reason"`
	ServerVersion  string      `json:"server_version"`
}

// Settings 是用户设置（SPEC §6.4 Settings、§14.2）：值只能是 bool、string 或 number。
// 必填对象，nil 序列化为 {}。键见 Setting* 常量。
type Settings map[string]any

// LogLine 是活动记录的一行（SPEC §6.4 LogLine、§15）。
type LogLine struct {
	At   Time   `json:"at"`
	Text string `json:"text"`
}

// NotifyCategory 是通知类别（SPEC §6.4 Notify.category、§12.2）。线上类型为 string。
type NotifyCategory = string

// NotifyCategory 取值（SPEC §12.2）。
const (
	NotifyReview    NotifyCategory = "review"
	NotifyInput     NotifyCategory = "input"
	NotifyBlocked   NotifyCategory = "blocked"
	NotifyWaitReply NotifyCategory = "wait_reply"
	NotifySnoozeDue NotifyCategory = "snooze_due"
	NotifyApproval  NotifyCategory = "approval"
	NotifyRemind24  NotifyCategory = "remind24"
	// NotifySummary 是汇总类通知（免打扰结束、合并摘要、离开期间，§12.3、§12.4）。
	// SPEC §12.2 没有为汇总通知命名类别，此值为 P00 的实现选择，见变更申请。
	NotifySummary NotifyCategory = "summary"
)

// Notify 是推给 App 的一条通知（SPEC §6.4 Notify、§12）。
type Notify struct {
	ID       string         `json:"id"`
	Category NotifyCategory `json:"category"`
	ItemID   *Id            `json:"item_id"`
	Title    string         `json:"title"`
	Body     string         `json:"body"`
}

// Route 是一条路由（SPEC §4.1.10、§6.6 routes）。
type Route struct {
	SourceID string `json:"source_id"`
	ClientID string `json:"client_id"`
}

// 用户设置键（SPEC §14.2、§9.5.1、§12.2）。
const (
	SettingServiceAccepting       = "service.accepting"
	SettingRulesMention           = "rules.mention"
	SettingRulesFavorite          = "rules.favorite"
	SettingRulesTrackAgentTasks   = "rules.track_agent_tasks"
	SettingRulesQuietGroup        = "rules.quiet_group"
	SettingRulesRequireReview     = "rules.require_review"
	SettingNotifyReview           = "notify.review"
	SettingNotifyInput            = "notify.input"
	SettingNotifyFail             = "notify.fail"
	SettingNotifySnooze           = "notify.snooze"
	SettingNotifyRemind24         = "notify.remind24"
	SettingNotifyDND              = "notify.dnd"
	SettingNotifyReply            = "notify.reply"
	SettingNotifyDNDFrom          = "notify.dnd_from"
	SettingNotifyDNDTo            = "notify.dnd_to"
	SettingNotifyDigest           = "notify.digest"
	SettingNotifyDigestFreq       = "notify.digest_freq"
	SettingNotifyOfflineAlertMin  = "notify.offline_alert_minutes"
	SettingPrivacyStoreSummary    = "privacy.store_summary"
	SettingPrivacyRetention       = "privacy.retention"
	SettingFeishuListenGroup      = "feishu.listen.group"
	SettingFeishuListenDM         = "feishu.listen.dm"
	SettingFeishuListenAt         = "feishu.listen.at"
	SettingFeishuListenKeywordsOn = "feishu.listen.keywords_enabled"
	SettingFeishuListenThread     = "feishu.listen.thread"
	SettingFeishuKeywords         = "feishu.keywords"
	SettingFeishuFavoriteEmoji    = "feishu.favorite_emoji"
	SettingFeishuDMFromOthers     = "feishu.dm_from_others"
	SettingFeishuIncludeBotMsgs   = "feishu.include_bot_messages"
)

// ClientViewState restricts ClientView.State to its wire domain (§6.4–6.5).
type ClientViewState string

const (
	ClientViewStatePending  ClientViewState = "pending"
	ClientViewStateApproved ClientViewState = "approved"
	ClientViewStateRejected ClientViewState = "rejected"
	ClientViewStateExpired  ClientViewState = "expired"
)

// SourceViewType restricts SourceView.Type to its wire domain (§6.4–6.5).
type SourceViewType string

const (
	SourceViewTypeManual SourceViewType = "manual"
	SourceViewTypeCLI    SourceViewType = "cli"
	SourceViewTypeFeishu SourceViewType = "feishu"
	SourceViewTypeFolo   SourceViewType = "folo"
)

// ReportStatus restricts SourcesReportParams.Status to its wire domain (§6.4–6.5).
type ReportStatus string

const (
	ReportStatusOK         ReportStatus = "ok"
	ReportStatusAuthFailed ReportStatus = "auth_failed"
	ReportStatusError      ReportStatus = "error"
)

// PushKind restricts ItemsPushParams.Kind to its wire domain (§6.4–6.5).
type PushKind string

const (
	PushKindTask PushKind = "task"
	PushKindSelf PushKind = "self"
	PushKindWait PushKind = "wait"
)
