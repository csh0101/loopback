package core

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func init() {
	newVisibility = func(c *Core) Visibility { return &visibility{c} }
	newViews = func(c *Core) Views { return &views{c} }
}

// ---- 公共小工具（SPEC §5.1、§5.8、§14.2） ----

// EffectiveState 返回判断前置条件用的状态（SPEC §5.3 末段、§18.5）：搁置中的事项取 resume_state。
func EffectiveState(item *store.Item) protocol.State {
	if item.State == protocol.StateSnoozed && item.Snooze != nil {
		return item.Snooze.ResumeState
	}
	return item.State
}

// SettingBool 读取布尔设置，未保存时用 §14.2 的默认值。
func SettingBool(tx store.ReadTx, key string) (bool, error) {
	s, err := tx.Settings()
	if err != nil {
		return false, err
	}
	v, ok := s[key]
	if !ok {
		v = config.DefaultSettings()[key]
	}
	b, _ := v.(bool)
	return b, nil
}

// Accepting 返回 service.accepting（SPEC §5.4）。
func Accepting(tx store.ReadTx) (bool, error) {
	return SettingBool(tx, protocol.SettingServiceAccepting)
}

func strEq(p *string, s string) bool { return p != nil && *p == s }

// EligibleByRule 是 SPEC §5.8 eligible(item, A) 公式（含 I-3、I-11；按 AM-002 不含 item.test）。
// 不考虑服务暂停（暂停只影响领取入口与 eligibility_label）。
func EligibleByRule(tx store.ReadTx, item *store.Item, a *store.Client) (bool, error) {
	return eligibleWith(newRouteCache(tx), item, a)
}

// eligible 优先使用 P07 的 Eligibility.Eligible；第 1 波它还是空实现时退回 §5.8 公式。
func (c *Core) eligible(ctx context.Context, tx store.ReadTx, item *store.Item, a *store.Client) (bool, error) {
	if _, stub := c.Eligibility.(stubEligibility); stub {
		return EligibleByRule(tx, item, a)
	}
	return c.Eligibility.Eligible(ctx, tx, item, a)
}

// ---- 可见性（SPEC §5.11） ----

type visibility struct{ c *Core }

// CanSee 判断智能体能否看到事项（SPEC §5.11）。ui 身份能看到全部；self、wait、alert 类对智能体永远不可见。
func (v *visibility) CanSee(ctx context.Context, tx store.ReadTx, p Principal, item *store.Item, lease string) (bool, error) {
	if p.Role == protocol.RoleUI {
		return true, nil
	}
	if p.Role != protocol.RoleAgent || p.Client == nil || item.Kind != protocol.KindTask {
		return false, nil
	}
	if IsResearchItem(item) && !p.HasFeature(protocol.FeatureResearch) {
		return false, nil
	}
	a := p.Client
	if strEq(item.HolderClientID, a.ID) || strEq(item.AssigneeClientID, a.ID) {
		return true, nil
	}
	if strEq(item.ExecutorClientID, a.ID) {
		switch EffectiveState(item) {
		case protocol.StateAwaitingReview, protocol.StateDone:
			return true, nil
		}
	}
	ok, err := v.c.eligible(ctx, tx, item, a)
	if err != nil || ok {
		return ok, err
	}
	if lease != "" {
		rec, err := tx.LeaseByHash(item.Seq, HashSecret(lease))
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return SecretEqual(rec.ClientID, a.ID), nil
	}
	return false, nil
}

// GetVisible 解析任务编号（task_7、task_007、7，SPEC §4.2）并取事项；看不到或不存在一律 NOT_FOUND（§5.11）。
// 编号写法不合法时返回 BAD_REQUEST(field=task_id)（§5.10 第 5 级）。
func (v *visibility) GetVisible(ctx context.Context, tx store.ReadTx, p Principal, taskID, lease string) (*store.Item, error) {
	seq, err := protocol.ParseItemID(taskID)
	if err != nil {
		return nil, protocol.BadRequest("task_id", "任务编号不合法")
	}
	item, err := tx.Item(seq)
	if errors.Is(err, store.ErrNotFound) {
		return nil, protocol.NewError(protocol.CodeNotFound, "")
	}
	if err != nil {
		return nil, err
	}
	ok, err := v.CanSee(ctx, tx, p, item, lease)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, protocol.NewError(protocol.CodeNotFound, "")
	}
	return item, nil
}

// ---- 视图投影（SPEC §6.4，AM-002 P00-12） ----

type views struct{ c *Core }

// ClientRef 返回客户端引用（SPEC §6.4 ClientRef）。clientID 为空时返回 nil；记录不存在时返回 removed=true 的占位。
func (v *views) ClientRef(_ context.Context, tx store.ReadTx, clientID string) (*protocol.ClientRef, error) {
	if clientID == "" {
		return nil, nil
	}
	cl, err := tx.Client(clientID)
	if errors.Is(err, store.ErrNotFound) {
		return &protocol.ClientRef{ID: clientID, Name: clientID, DisplayName: clientID, Letter: "?", Removed: true}, nil
	}
	if err != nil {
		return nil, err
	}
	return clientRef(cl), nil
}

func clientRef(cl *store.Client) *protocol.ClientRef {
	// 拒绝一个已批准的客户端等同移除记录（§6.5.4），同样显示为「X（已移除）」。
	removed := cl.State == protocol.ClientRemoved || (cl.State == protocol.ClientRejected && cl.ApprovedAt != nil)
	return &protocol.ClientRef{ID: cl.ID, Name: cl.Name, DisplayName: NormalizeText(cl.DisplayName, false), Letter: NormalizeText(cl.Letter, false), Removed: removed}
}

func (v *views) refPtr(ctx context.Context, tx store.ReadTx, id *string) (*protocol.ClientRef, error) {
	if id == nil {
		return nil, nil
	}
	return v.ClientRef(ctx, tx, *id)
}

func exchangeView(e store.Exchange) protocol.Exchange {
	out := protocol.Exchange{Round: e.Round, Seq: e.Seq, Question: e.Question, Choices: protocol.List[string](e.Choices),
		AskedAt: protocol.NewTime(e.AskedAt), Answer: e.Answer, Withdrawn: e.Withdrawn}
	if e.AnsweredAt != nil {
		out.AnsweredAt = protocol.TimePtr(*e.AnsweredAt)
	}
	return out
}

// submissionView 投影一次提交及其成果元数据（SPEC §6.4 Submission、ArtifactMeta）。
// 成果记录已不存在时，用 missing=true 的占位保留这一项，界面显示「成果文件缺失」（§16 F14）。
func (v *views) submissionView(ctx context.Context, tx store.ReadTx, s store.Submission) (protocol.Submission, error) {
	out := protocol.Submission{Round: s.Round, Summary: s.Summary, SubmittedAt: protocol.NewTime(s.SubmittedAt),
		Artifacts: protocol.List[protocol.ArtifactMeta]{}}
	by, err := v.ClientRef(ctx, tx, s.SubmittedBy)
	if err != nil {
		return out, err
	}
	if by != nil {
		out.By = *by
	}
	for _, id := range s.ArtifactIDs {
		a, err := tx.Artifact(id)
		if errors.Is(err, store.ErrNotFound) {
			out.Artifacts = append(out.Artifacts, protocol.ArtifactMeta{ID: id, Round: s.Round, Name: "artifact",
				OpenPolicy: protocol.OpenRevealOnly, Missing: true})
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

// openExchange 返回本轮未回答、未撤回的问答（SPEC §4.1.3：至多一个）。
func openExchange(tx store.ReadTx, item *store.Item) (*store.Exchange, error) {
	exs, err := tx.Exchanges(item.Seq, item.Round)
	if err != nil {
		return nil, err
	}
	for i := len(exs) - 1; i >= 0; i-- {
		if exs[i].Answer == nil && !exs[i].Withdrawn {
			e := exs[i]
			return &e, nil
		}
	}
	return nil, nil
}

// ItemView 投影给 App 的事项视图（SPEC §6.4 ItemView）：group 按 §5.2；submissions 为最近 3 轮、新的在前；
// eligibility_label 调用 Eligibility.Label（P07，只对 pending）；withTimeline 时带完整时间线（items.get）。
func (v *views) ItemView(ctx context.Context, tx store.ReadTx, item *store.Item, withTimeline bool) (protocol.ItemView, error) {
	iv := protocol.ItemView{
		ID: item.ID(), Kind: item.Kind, State: item.State, Group: protocol.GroupOf(item.State),
		Title: NormalizeText(item.Title, false), Summary: item.Summary, Origin: item.Origin, Round: item.Round,
		Plan: protocol.List[protocol.Step](slices.Clone(item.Plan)), ProgressText: item.ProgressText,
		ProgressRev: item.ProgressRev, ReworkFeedback: item.ReworkFeedback, Resume: item.Resume,
		WaitOnLabel: item.WaitOnLabel, Tracked: item.Tracked, CloseReason: item.CloseReason,
		CreatedAt: protocol.NewTime(item.CreatedAt), UpdatedAt: protocol.NewTime(item.UpdatedAt),
		StateEnteredAt: protocol.NewTime(item.StateEnteredAt), GroupEnteredAt: protocol.NewTime(item.GroupEnteredAt),
		Version: item.Version, Submissions: protocol.List[protocol.Submission]{},
	}
	if iv.Plan == nil {
		iv.Plan = protocol.List[protocol.Step]{}
	}
	if brief, ok, err := ResearchBriefOf(item); err != nil {
		return iv, err
	} else if ok {
		iv.Research = &brief
	}
	if item.ProgressAt != nil {
		iv.ProgressAt = protocol.TimePtr(*item.ProgressAt)
	}
	if item.ClosedAt != nil {
		iv.ClosedAt = protocol.TimePtr(*item.ClosedAt)
	}
	var err error
	if iv.Assignee, err = v.refPtr(ctx, tx, item.AssigneeClientID); err != nil {
		return iv, err
	}
	if iv.Holder, err = v.refPtr(ctx, tx, item.HolderClientID); err != nil {
		return iv, err
	}
	if iv.Executor, err = v.refPtr(ctx, tx, item.ExecutorClientID); err != nil {
		return iv, err
	}
	if item.Kind == protocol.KindTask {
		var ex *store.Exchange
		if EffectiveState(item) == protocol.StateWaitingInput { // 只有等待输入时才有“当前问题”
			if ex, err = openExchange(tx, item); err != nil {
				return iv, err
			}
		}
		if ex != nil {
			q := exchangeView(*ex)
			iv.Question = &q
		}
		subs, err := tx.Submissions(item.Seq, 3)
		if err != nil {
			return iv, err
		}
		for _, s := range subs {
			sv, err := v.submissionView(ctx, tx, s)
			if err != nil {
				return iv, err
			}
			iv.Submissions = append(iv.Submissions, sv)
		}
	}
	if item.Snooze != nil {
		sv := &protocol.SnoozeView{Option: item.Snooze.Option, Label: item.Snooze.Label, ResumeState: item.Snooze.ResumeState}
		if item.Snooze.Until != nil {
			sv.Until = protocol.TimePtr(*item.Snooze.Until)
		}
		iv.Snooze = sv
	}
	if item.Alert != nil {
		iv.Alert = &protocol.AlertView{Code: item.Alert.Code, SubjectID: item.Alert.SubjectID, Message: item.Alert.Message,
			Affected: protocol.List[string](slices.Clone(item.Alert.Affected))}
		if iv.Alert.Affected == nil {
			iv.Alert.Affected = protocol.List[string]{}
		}
	}
	if item.State == protocol.StatePending {
		if iv.EligibilityLabel, err = v.c.Eligibility.Label(ctx, tx, item); err != nil {
			return iv, err
		}
	}
	if withTimeline {
		evs, err := tx.Timeline(item.Seq)
		if err != nil {
			return iv, err
		}
		tl := make(protocol.List[protocol.TimelineEvent], 0, len(evs))
		for _, e := range evs {
			tl = append(tl, protocol.TimelineEvent{Seq: e.Seq, At: protocol.NewTime(e.At), Actor: e.Actor, Type: e.Type,
				Text: e.Text, Data: protocol.TimelineData(e.Data)})
		}
		iv.Timeline = &tl
	}
	return iv, nil
}

// TaskView 投影给智能体的任务视图（SPEC §6.4 TaskView、§17.6）：untrusted_fields 按 content_trust 填写；
// held_by_me 表示调用方是当前持有者；exchanges 为本轮全部问答；previous_submission 为上一轮的提交。
func (v *views) TaskView(ctx context.Context, tx store.ReadTx, item *store.Item, p Principal) (protocol.TaskView, error) {
	tv := protocol.TaskView{
		ID: item.ID(), State: item.State, Round: item.Round, Title: NormalizeText(item.Title, false), Summary: item.Summary,
		UntrustedFields: protocol.List[protocol.UntrustedField]{},
		Origin: protocol.TaskOrigin{SourceType: string(item.Origin.SourceType), ChannelLabel: item.Origin.ChannelLabel,
			SenderLabel: item.Origin.SenderLabel, URL: item.Origin.URL, Trust: item.Origin.Trust},
		HeldByMe:     p.ClientID() != "" && strEq(item.HolderClientID, p.ClientID()),
		Plan:         protocol.List[protocol.Step](slices.Clone(item.Plan)),
		ProgressText: item.ProgressText, ReworkFeedback: item.ReworkFeedback,
		Exchanges: protocol.List[protocol.Exchange]{}, CreatedAt: protocol.NewTime(item.CreatedAt),
	}
	if tv.Plan == nil {
		tv.Plan = protocol.List[protocol.Step]{}
	}
	if brief, ok, err := ResearchBriefOf(item); err != nil {
		return tv, err
	} else if ok {
		tv.Research = &brief
		tv.UntrustedFields = append(tv.UntrustedFields, protocol.UntrustedResearchSources)
	}
	if item.Origin.ContentTrust == protocol.ContentTrustThirdParty {
		tv.UntrustedFields = append(tv.UntrustedFields, protocol.UntrustedTitle, protocol.UntrustedSummary)
		if item.Origin.SenderLabel != nil {
			tv.UntrustedFields = append(tv.UntrustedFields, protocol.UntrustedSenderLabel)
		}
	}
	if r := item.Origin.Ref; r != nil {
		obj := protocol.Object{}
		for k, val := range map[string]*string{"chat_id": r.ChatID, "message_id": r.MessageID, "root_id": r.RootID, "key": r.Key} {
			if val != nil {
				obj[k] = *val
			}
		}
		tv.Origin.Ref = &obj
	}
	if item.AssigneeClientID != nil {
		ref, err := v.ClientRef(ctx, tx, *item.AssigneeClientID)
		if err != nil {
			return tv, err
		}
		tv.Assignee = &ref.Name
	}
	exs, err := tx.Exchanges(item.Seq, item.Round)
	if err != nil {
		return tv, err
	}
	for _, e := range exs {
		tv.Exchanges = append(tv.Exchanges, exchangeView(e))
	}
	subs, err := tx.Submissions(item.Seq, 0)
	if err != nil {
		return tv, err
	}
	for _, s := range subs { // 新的在前：第一条 round < 当前轮的就是上一轮
		if s.Round < item.Round {
			sv, err := v.submissionView(ctx, tx, s)
			if err != nil {
				return tv, err
			}
			tv.PreviousSubmission = &sv
			break
		}
	}
	return tv, nil
}

// ClientView 投影客户端视图（SPEC §6.4 ClientView）：online 对命令行来源为 null；held_count 为它持有的
// in_progress、waiting_input、awaiting_review（含相应的 snoozed）事项数（§10 智能体详情条）；
// tracked_open_count 为它执行的、尚未闭环的自登记任务数（§11.9）。
func (v *views) ClientView(_ context.Context, tx store.ReadTx, cl *store.Client) (protocol.ClientView, error) {
	cv := protocol.ClientView{ID: cl.ID, Kind: cl.Kind, Name: cl.Name, DisplayName: NormalizeText(cl.DisplayName, false), Letter: NormalizeText(cl.Letter, false),
		State: protocol.ClientViewState(cl.State), CreatedAt: protocol.NewTime(cl.CreatedAt)}
	if cl.State == protocol.ClientRemoved {
		cv.State = protocol.ClientViewStateRejected // removed 不出现在列表里；兜底映射为不可用
	}
	if cl.LastSeenAt != nil {
		cv.LastSeenAt = protocol.TimePtr(*cl.LastSeenAt)
	}
	if cl.ApprovedAt != nil {
		cv.ApprovedAt = protocol.TimePtr(*cl.ApprovedAt)
	}
	if cl.Kind == protocol.ClientAgent {
		online := cl.State == protocol.ClientApproved && v.c.Presence.Online(cl.ID)
		cv.Online = &online
	}
	held, err := tx.ListItems(store.ItemQuery{HolderClientID: cl.ID})
	if err != nil {
		return cv, err
	}
	for _, it := range held {
		switch EffectiveState(it) {
		case protocol.StateInProgress, protocol.StateWaitingInput, protocol.StateAwaitingReview:
			cv.HeldCount++
		}
	}
	tracked := true
	exec, err := tx.ListItems(store.ItemQuery{ExecutorID: cl.ID, Tracked: &tracked})
	if err != nil {
		return cv, err
	}
	for _, it := range exec {
		switch EffectiveState(it) {
		case protocol.StateInProgress, protocol.StateWaitingInput, protocol.StateAwaitingReview:
			cv.TrackedOpenCount++
		}
	}
	return cv, nil
}

// SourceView 投影来源视图（SPEC §6.4 SourceView、§4.1.9）：routable 表示出现在路由图左栏
// （未配置的飞书和已移除的来源不可路由，§4.1.9、§10）；src_feishu 另带 feishu 子对象，取自不含密钥的 config。
func (v *views) SourceView(_ context.Context, _ store.ReadTx, s *store.Source) (protocol.SourceView, error) {
	sv := protocol.SourceView{ID: s.ID, Type: protocol.SourceViewType(s.Type), DisplayName: NormalizeText(s.DisplayName, false), Letter: NormalizeText(s.Letter, false),
		Status: s.Status, StatusMessage: s.StatusMessage, Config: protocol.Object{},
		Routable: s.Status != protocol.SourceUnconfigured && s.Status != protocol.SourceRemoved}
	if s.ID == protocol.SourceIDFolo {
		sv.Routable = false // src_folo 不进入路由图（AM-041 / I-R-4）
	}
	if s.LastEventAt != nil {
		sv.LastEventAt = protocol.TimePtr(*s.LastEventAt)
	}
	sv.Config = publicConfig(s.Config)
	if s.ID == protocol.SourceIDFeishu || s.Type == protocol.SourceTypeFeishu {
		fv := &protocol.FeishuView{
			AppID: cfgString(s.Config, "app_id"), BotName: cfgString(s.Config, "bot_name"),
			TenantName: cfgString(s.Config, "tenant_name"), OwnerLabel: cfgString(s.Config, "owner_label"),
		}
		fv.SecretSet, _ = s.Config["secret_set"].(bool)
		fv.PairingActive, _ = s.Config["pairing_active"].(bool)
		sv.Feishu = fv
	}
	return sv, nil
}

func publicConfig(config map[string]any) protocol.Object {
	out := protocol.Object{}
	for k, value := range config {
		if !secretKey(k) {
			out[k] = publicConfigValue(value)
		}
	}
	return out
}
func publicConfigValue(value any) any {
	switch v := value.(type) {
	case protocol.Object:
		return publicConfig(v)
	case map[string]any:
		return publicConfig(v)
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = publicConfigValue(child)
		}
		return out
	default:
		return value
	}
}

// secretKey 防御性地过滤看起来像密钥的配置键（§17.4：config 不含密钥）。
func secretKey(k string) bool {
	k = strings.ToLower(k)
	return strings.Contains(k, "secret") || strings.Contains(k, "token") || strings.Contains(k, "password")
}

func cfgString(o protocol.Object, k string) *string {
	if s, ok := o[k].(string); ok && s != "" {
		return &s
	}
	return nil
}

// ServiceView 投影服务状态（SPEC §6.4 ServiceView、§5.4）。有 Store 时服务处于 normal 模式。
func (v *views) ServiceView(_ context.Context, tx store.ReadTx) (protocol.ServiceView, error) {
	acc, err := Accepting(tx)
	if err != nil {
		return protocol.ServiceView{}, err
	}
	return protocol.ServiceView{Accepting: acc, Mode: protocol.ModeNormal, ServerVersion: v.c.Version}, nil
}
