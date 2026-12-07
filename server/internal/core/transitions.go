package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func init() { newTransitions = func(c *Core) Transitions { return &transitions{c} } }

// transitions 实现 Transitions（SPEC §5.3 T1–T25）。每个方法在调用方的写事务里按 §5 的固定步骤执行：
// 检查（§5.10 第 5、7–14 级）→ 写字段 → 时间线 → version 或 progress_rev → agent_events 与通知意图。
type transitions struct{ c *Core }

// 文本长度上限（SPEC §4.1、§6.5）。
const (
	MaxTitle          = 120
	MaxSummary        = 500
	MaxProgressText   = 200
	MaxStepTitle      = 80
	MaxSteps          = 20
	MaxQuestion       = 1000
	MaxChoices        = 4
	MaxChoice         = 40
	MaxAnswer         = 2000
	MaxFeedback       = 1000
	MaxSubmitSummary  = 2000
	MaxReleaseReason  = 200
	ManualChannel     = "手动记录"
	trackChannelSufix = " 自登记"
)

// ---- 错误构造（SPEC §6.8） ----

func errInvalidState(s protocol.State) *protocol.Error {
	return protocol.NewError(protocol.CodeInvalidState, "").WithDetail(protocol.DetailState, string(s))
}

func errNotFound() *protocol.Error { return protocol.NewError(protocol.CodeNotFound, "") }

func errForbidden() *protocol.Error { return protocol.NewError(protocol.CodeForbidden, "") }

func errNotEligible() *protocol.Error { return protocol.NewError(protocol.CodeNotEligible, "") }

// ---- 参数校验（SPEC §5.10 第 5 级） ----

var sessionIDRe = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// ValidateResume 按 SPEC §8.3 校验 resume：template 为 cindy、claude-code、codex 之一；session_id 匹配
// ^[A-Za-z0-9._:-]{1,128}$；claude-code、codex 的 session_id 还不能以 - 开头（App 把它作为参数传给
// `claude --resume <id>`、`codex resume <id>`，前导短横线会被当成选项；cindy 是会话链接，不受此限），
// cwd 必须是已存在的绝对路径目录且不含控制字符。不通过返回 BAD_REQUEST(field=resume)。nil 合法。
func ValidateResume(r *protocol.Resume) error {
	if r == nil {
		return nil
	}
	bad := protocol.BadRequest("resume", "resume 不合法")
	switch r.Template {
	case protocol.ResumeCindy, protocol.ResumeClaudeCode, protocol.ResumeCodex:
	default:
		return bad
	}
	if !sessionIDRe.MatchString(r.SessionID) {
		return bad
	}
	if r.Template == protocol.ResumeCindy {
		if r.Cwd != nil && hasControl(*r.Cwd) {
			return bad
		}
		return nil
	}
	if r.SessionID[0] == '-' { // 长度已由 sessionIDRe 保证至少为 1
		return bad
	}
	if r.Cwd == nil || *r.Cwd == "" || !filepath.IsAbs(*r.Cwd) || hasControl(*r.Cwd) {
		return bad
	}
	if st, err := os.Stat(*r.Cwd); err != nil || !st.IsDir() {
		return bad
	}
	return nil
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return true
		}
	}
	return false
}

// checkText 规范化（SPEC §4.2）后检查长度 [min, max]，不合法返回 BAD_REQUEST(field)。
func checkText(field, s string, min, max int, firstLine bool) (string, error) {
	n := NormalizeText(s, firstLine)
	if l := runeLen(n); l < min || l > max {
		return "", protocol.BadRequest(field, "长度不合法")
	}
	return n, nil
}

// checkRaw 检查用户原文（回答、打回意见、提交说明）的长度 [min, max]：不改写正文，只要求非空白。
func checkRaw(field, s string, min, max int) error {
	if l := runeLen(s); l < min || l > max || (min > 0 && NormalizeText(s, false) == "") {
		return protocol.BadRequest(field, "长度不合法")
	}
	return nil
}

func needVersion(v *int64) error {
	if v == nil {
		return protocol.BadRequest("expected_version", "缺少 expected_version")
	}
	return nil
}

func validateTaskID(id string) error {
	if _, err := protocol.ParseItemID(id); err != nil {
		return protocol.BadRequest("task_id", "任务编号不合法")
	}
	return nil
}

// ValidateTransitionParams 是 SPEC §5.10 第 5 级的字段校验，供 rpc 的 Validate 复用（在幂等重放之前执行，
// 不进幂等缓存）。Transitions 的方法内部也会再执行一次。未知类型返回 nil。
func ValidateTransitionParams(params any) error {
	switch p := params.(type) {
	case *protocol.ItemsCreateParams:
		if _, err := checkText("title", p.Title, 1, MaxTitle, false); err != nil {
			return err
		}
		switch p.AssignTo.Kind {
		case protocol.AssignToSelf, protocol.AssignToPool:
		case protocol.AssignToAgent:
			if p.AssignTo.ClientID == nil || *p.AssignTo.ClientID == "" {
				return protocol.BadRequest("assign_to.client_id", "缺少 client_id")
			}
		default:
			return protocol.BadRequest("assign_to.kind", "assign_to.kind 不合法")
		}
	case *protocol.ItemsAssignParams:
		if !p.ClientID.Present {
			return protocol.BadRequest("client_id", "缺少 client_id")
		}
		return needVersion(p.ExpectedVersion)
	case *protocol.ItemActionParams:
		return needVersion(p.ExpectedVersion)
	case *protocol.ItemsAnswerParams:
		if err := checkRaw("text", p.Text, 1, MaxAnswer); err != nil {
			return err
		}
		return needVersion(p.ExpectedVersion)
	case *protocol.ItemsRejectParams:
		if err := checkRaw("feedback", p.Feedback, 1, MaxFeedback); err != nil {
			return err
		}
		return needVersion(p.ExpectedVersion)
	case *protocol.ItemsSnoozeParams:
		switch p.Option {
		case protocol.Snooze10m, protocol.Snooze1h, protocol.SnoozeTonight, protocol.SnoozeTomorrow:
		default:
			return protocol.BadRequest("option", "option 不合法")
		}
		return needVersion(p.ExpectedVersion)
	case *protocol.TasksTrackParams:
		if _, err := checkText("title", p.Title, 1, MaxTitle, false); err != nil {
			return err
		}
		if p.Summary != nil {
			if _, err := checkText("summary", *p.Summary, 0, MaxSummary, false); err != nil {
				return err
			}
		}
		return ValidateResume(p.Resume)
	case *protocol.TasksClaimParams:
		next := p.Next != nil && *p.Next
		takeover := p.Takeover != nil && *p.Takeover
		if p.Next != nil && !*p.Next {
			return protocol.BadRequest("next", "next 只能为 true")
		}
		hasID := p.TaskID != nil
		if next == hasID {
			return protocol.BadRequest("task_id", "task_id 与 next 恰好给一个")
		}
		if hasID {
			if err := validateTaskID(*p.TaskID); err != nil {
				return err
			}
		}
		if takeover && !hasID {
			return protocol.BadRequest("takeover", "takeover 需要 task_id")
		}
		if p.WaitS != nil && (*p.WaitS < 0 || *p.WaitS > 300 || !next) {
			return protocol.BadRequest("wait_s", "wait_s 不合法")
		}
		return ValidateResume(p.Resume)
	case *protocol.TasksPlanParams:
		if err := validateTaskID(p.TaskID); err != nil {
			return err
		}
		if p.Lease == "" {
			return protocol.BadRequest("lease", "缺少 lease")
		}
		if len(p.Steps) < 1 || len(p.Steps) > MaxSteps {
			return protocol.BadRequest("steps", "步骤数量不合法")
		}
		for _, s := range p.Steps {
			if _, err := checkText("steps", s, 1, MaxStepTitle, false); err != nil {
				return err
			}
		}
	case *protocol.TasksProgressParams:
		if err := validateTaskID(p.TaskID); err != nil {
			return err
		}
		if p.Lease == "" {
			return protocol.BadRequest("lease", "缺少 lease")
		}
		if p.Text != nil {
			if _, err := checkText("text", *p.Text, 0, MaxProgressText, false); err != nil {
				return err
			}
		}
		if p.Step != nil && (*p.Step < 0 || *p.Step >= MaxSteps) {
			return protocol.BadRequest("step", "step 越界")
		}
	case *protocol.TasksUpdateParams:
		if err := validateTaskID(p.TaskID); err != nil {
			return err
		}
		if p.Lease == "" {
			return protocol.BadRequest("lease", "缺少 lease")
		}
		if p.Title == nil && p.Summary == nil {
			return protocol.BadRequest("title", "title 与 summary 至少给一个")
		}
		if p.Title != nil {
			if _, err := checkText("title", *p.Title, 1, MaxTitle, false); err != nil {
				return err
			}
		}
		if p.Summary != nil {
			if _, err := checkText("summary", *p.Summary, 0, MaxSummary, false); err != nil {
				return err
			}
		}
	case *protocol.TasksAskParams:
		if err := validateTaskID(p.TaskID); err != nil {
			return err
		}
		if p.Lease == "" {
			return protocol.BadRequest("lease", "缺少 lease")
		}
		if err := checkRaw("question", p.Question, 1, MaxQuestion); err != nil {
			return err
		}
		if p.Choices != nil {
			if len(*p.Choices) > MaxChoices {
				return protocol.BadRequest("choices", "选项太多")
			}
			for _, ch := range *p.Choices {
				if _, err := checkText("choices", ch, 1, MaxChoice, false); err != nil {
					return err
				}
			}
		}
	case *protocol.TasksSubmitParams:
		if err := validateTaskID(p.TaskID); err != nil {
			return err
		}
		if p.Lease == "" {
			return protocol.BadRequest("lease", "缺少 lease")
		}
		return checkRaw("summary", p.Summary, 1, MaxSubmitSummary)
	case *protocol.TasksReleaseParams:
		if err := validateTaskID(p.TaskID); err != nil {
			return err
		}
		if p.Lease == "" {
			return protocol.BadRequest("lease", "缺少 lease")
		}
		if p.Reason != nil {
			if _, err := checkText("reason", *p.Reason, 0, MaxReleaseReason, false); err != nil {
				return err
			}
		}
	}
	return nil
}

// ValidateSnooze 是 items.snooze 依赖时钟的第 5 级校验（SPEC §5.5：19:50 及之后请求 tonight 返回
// BAD_REQUEST），供 rpc 的 Validate 在幂等重放之前调用；Snooze 方法内部也会再算一次。
func (c *Core) ValidateSnooze(opt protocol.SnoozeOption) error {
	_, _, err := c.Snooze(c.Clock.Now(), c.Clock.Location(), opt)
	return err
}

// ---- 公共步骤 ----

func (t *transitions) now() time.Time { return t.c.Clock.Now() }

// setState 写入新状态与进入时间（SPEC §4.1.1 state_entered_at、group_entered_at）。
func setState(item *store.Item, s protocol.State, now time.Time) {
	if item.State == s {
		return
	}
	if protocol.GroupOf(item.State) != protocol.GroupOf(s) {
		item.GroupEnteredAt = now
	}
	item.State = s
	item.StateEnteredAt = now
}

// bump 完成 I-5 的 version+1 并保存事项。
func bump(tx store.WriteTx, item *store.Item, now time.Time) error {
	item.Version++
	item.UpdatedAt = now
	return tx.UpdateItem(item)
}

func (t *transitions) tl(ctx context.Context, tx store.WriteTx, item *store.Item, actor string, typ protocol.TimelineType, text string, data protocol.Object) error {
	return t.c.Timeline.Append(ctx, tx, item, actor, typ, text, data)
}

func (t *transitions) agentEvent(tx store.WriteTx, item *store.Item, clientID *string, reason protocol.WaitReason) error {
	if clientID == nil || *clientID == "" {
		return nil
	}
	return tx.AppendAgentEvent(&store.AgentEvent{ItemSeq: item.Seq, ClientID: *clientID, Reason: reason, At: t.now()})
}

func (t *transitions) intent(ctx context.Context, tx store.WriteTx, item *store.Item, cat protocol.NotifyCategory, key, title, body string) error {
	var seq *int64
	if item != nil {
		s := item.Seq
		seq = &s
	}
	return t.c.Notifier.Intent(ctx, tx, Intent{Category: cat, ItemSeq: seq, CollapseKey: key, Title: title, Body: body})
}

// name 返回客户端显示名（时间线与通知文案里的 X）。
func name(tx store.ReadTx, id *string) string {
	if id == nil {
		return ""
	}
	cl, err := tx.Client(*id)
	if err != nil {
		return *id
	}
	return cl.DisplayName
}

// approvedAgent 返回已批准的智能体，否则 nil。
func approvedAgent(tx store.ReadTx, id string) (*store.Client, error) {
	cl, err := tx.Client(id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if cl.Kind != protocol.ClientAgent || cl.State != protocol.ClientApproved {
		return nil, nil
	}
	return cl, nil
}

// uiItem 取 UI 方法的目标事项：身份（I-1 的防线）→ 编号 → NOT_FOUND（§5.10 第 3、5、7 级）。
func uiItem(tx store.ReadTx, p Principal, itemID string) (*store.Item, error) {
	if p.Role != protocol.RoleUI {
		return nil, errForbidden()
	}
	seq, err := protocol.ParseItemID(itemID)
	if err != nil {
		return nil, protocol.BadRequest("item_id", "事项编号不合法")
	}
	item, err := tx.Item(seq)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errNotFound()
	}
	if err != nil {
		return nil, err
	}
	if IsResearchItem(item) && !p.HasFeature(protocol.FeatureResearch) {
		return nil, errNotFound()
	}
	return item, nil
}

func checkVersion(item *store.Item, expected *int64) error {
	if expected == nil {
		return protocol.BadRequest("expected_version", "缺少 expected_version")
	}
	if *expected != item.Version {
		return protocol.NewError(protocol.CodeVersionConflict, "")
	}
	return nil
}

// agentItem 取持有者方法的目标事项：身份 → NOT_FOUND（§5.11）→ TASK_NOT_HELD（§5.9），即第 7、10 级。
func (t *transitions) agentItem(ctx context.Context, tx store.ReadTx, p Principal, taskID, lease string, params any) (*store.Item, error) {
	if p.Role != protocol.RoleAgent || p.Client == nil {
		return nil, errForbidden()
	}
	if err := ValidateTransitionParams(params); err != nil {
		return nil, err
	}
	item, err := t.c.Visibility.GetVisible(ctx, tx, p, taskID, lease)
	if err != nil {
		return nil, err
	}
	if err := t.c.Leases.Check(ctx, tx, item, p, lease, false); err != nil {
		return nil, err
	}
	return item, nil
}

// withdrawOpen 把事项所有轮次里未回答、未撤回的问答标为撤回（T12；T10 提问前也调用，保证同一时刻至多一个
// 未结问题，§4.1.3、迁移 v2 唯一索引）。T13、T14、T23、T24 不撤回：撤销 T14、T24 时事项回到 waiting_input，
// 问题必须仍然开着（§5.7）；遗留的问题由下一次提问或提交撤回。
func withdrawOpen(tx store.WriteTx, item *store.Item) error {
	exs, err := tx.Exchanges(item.Seq, 0)
	if err != nil {
		return err
	}
	for i := range exs {
		if exs[i].Answer == nil && !exs[i].Withdrawn {
			exs[i].Withdrawn = true
			if err := tx.UpdateExchange(&exs[i]); err != nil {
				return err
			}
		}
	}
	return nil
}

// unhold 结束持有（T13、T14、T23 的共同部分）：结束租约、作废本轮未挂接的成果（AM-002 P00-21），
// 清空 holder、assignee、搁置，回到 pending；keepExecutor 为 false 时（T13、T14）同时清空 executor，
// T23 的表格没有要求清空 executor，因此保留。
func (t *transitions) unhold(ctx context.Context, tx store.WriteTx, item *store.Item, reason protocol.LeaseEndReason, now time.Time, keepExecutor bool) error {
	if err := t.c.Leases.End(ctx, tx, item, reason); err != nil {
		return err
	}
	if err := t.c.Artifacts.DropUnattached(ctx, tx, item, item.ClaimGen); err != nil {
		return err
	}
	if !keepExecutor {
		item.ExecutorClientID = nil
	}
	item.HolderClientID, item.AssigneeClientID, item.Snooze = nil, nil, nil
	setState(item, protocol.StatePending, now)
	return nil
}

func newItem(now time.Time, kind protocol.Kind, state protocol.State, title, summary string, origin protocol.Origin) *store.Item {
	return &store.Item{Kind: kind, State: state, Title: title, Summary: summary, Origin: origin, Round: 1,
		CreatedAt: now, UpdatedAt: now, StateEnteredAt: now, GroupEnteredAt: now, Version: 1}
}

func roundData(round int) protocol.Object { return protocol.Object{protocol.TimelineDataRound: round} }

// ---- T2、T3、T3b：快速记录 ----

// CreateManual 实现 items.create（SPEC §5.3 T2、T3、T3b，§9.2）。
func (t *transitions) CreateManual(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemsCreateParams) (*store.Item, error) {
	if p.Role != protocol.RoleUI {
		return nil, errForbidden()
	}
	if err := ValidateTransitionParams(in); err != nil {
		return nil, err
	}
	title, _ := checkText("title", in.Title, 1, MaxTitle, false)
	now := t.now()
	var target *store.Client
	if in.AssignTo.Kind == protocol.AssignToAgent {
		var err error
		if target, err = approvedAgent(tx, *in.AssignTo.ClientID); err != nil {
			return nil, err
		}
		if target == nil {
			return nil, errNotEligible()
		}
	}
	src := protocol.SourceIDManual
	origin := protocol.Origin{SourceID: &src, SourceType: protocol.SourceTypeManual, ChannelLabel: ManualChannel,
		Trust: protocol.TrustOwner, ContentTrust: protocol.ContentTrustOwner, ReceivedAt: protocol.NewTime(now)}
	kind, state := protocol.KindTask, protocol.StatePending
	if in.AssignTo.Kind == protocol.AssignToSelf {
		kind, state = protocol.KindSelf, protocol.StateTodo
	}
	item := newItem(now, kind, state, title, "", origin)
	if target != nil {
		item.AssigneeClientID = &target.ID
	}
	if err := tx.InsertItem(item); err != nil {
		return nil, err
	}
	if err := t.tl(ctx, tx, item, ActorUser, protocol.TLItemCreated, ManualChannel, nil); err != nil {
		return nil, err
	}
	switch in.AssignTo.Kind {
	case protocol.AssignToAgent:
		if err := t.tl(ctx, tx, item, ActorUser, protocol.TLItemAssigned, "交给 "+target.DisplayName,
			protocol.Object{protocol.TimelineDataBy: target.ID}); err != nil {
			return nil, err
		}
	case protocol.AssignToPool:
		if err := t.tl(ctx, tx, item, ActorUser, protocol.TLItemQueued, "进入待领取", nil); err != nil {
			return nil, err
		}
	}
	return item, nil
}

// ---- T1、T1b、T25：来源生成 ----

// CreateFromSource 实现来源生成事项（SPEC §5.3 T1、T1b、T25，§9、§18.8）。(source_id, ref_key) 已存在时
// 原样返回已有事项（§5.6 自然幂等、F12）。privacy.store_summary=false 时摘要为空（§9.5.3）。
// 命令行来源的指派对象必须是已批准的智能体，否则 NOT_ELIGIBLE（§6.5.3）。
func (t *transitions) CreateFromSource(ctx context.Context, tx store.WriteTx, in NewSourceItem) (*store.Item, error) {
	titleLimit, summaryLimit := MaxTitle, MaxSummary
	if in.Origin.SourceType == protocol.SourceTypeFeishu {
		titleLimit, summaryLimit = 60, 280
	}
	title := NormalizeTruncate(in.Title, titleLimit, true)
	if title == "" {
		return nil, protocol.BadRequest("title", "缺少标题")
	}
	var state protocol.State
	switch in.Kind {
	case protocol.KindTask, "":
		in.Kind, state = protocol.KindTask, protocol.StatePending
	case protocol.KindSelf:
		state = protocol.StateTodo
	case protocol.KindWait:
		state = protocol.StateWaitingOn
		if in.WaitOnLabel == nil || NormalizeText(*in.WaitOnLabel, true) == "" {
			return nil, protocol.BadRequest("wait_on_label", "缺少 wait_on_label")
		}
		l := NormalizeTruncate(*in.WaitOnLabel, 40, true)
		in.WaitOnLabel = &l
	default:
		return nil, protocol.BadRequest("kind", "kind 不合法")
	}
	if in.RefKey != "" && in.Origin.SourceID != nil {
		ex, err := tx.ItemByRef(*in.Origin.SourceID, in.RefKey)
		if err == nil {
			return ex, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	if in.AssigneeID != nil {
		a, err := approvedAgent(tx, *in.AssigneeID)
		if err != nil {
			return nil, err
		}
		if a == nil || in.Kind != protocol.KindTask {
			return nil, errNotEligible()
		}
	}
	keep, err := SettingBool(tx, protocol.SettingPrivacyStoreSummary)
	if err != nil {
		return nil, err
	}
	summary := ""
	if keep {
		summary = NormalizeTruncate(in.Summary, summaryLimit, false)
	}
	now := t.now()
	if in.Origin.ReceivedAt.IsZero() {
		in.Origin.ReceivedAt = protocol.NewTime(now)
	}
	item := newItem(now, in.Kind, state, title, summary, in.Origin)
	item.RefKey = in.RefKey
	item.AssigneeClientID = in.AssigneeID
	item.WaitOnLabel = nil
	if in.Kind == protocol.KindWait {
		item.WaitOnLabel = in.WaitOnLabel
	}
	if err := tx.InsertItem(item); err != nil {
		return nil, err
	}
	actor := in.Actor
	if actor == "" {
		actor = ActorSystem
	}
	srcName := t.sourceName(tx, in.Origin)
	var data protocol.Object
	if in.Reason != "" {
		data = protocol.Object{protocol.TimelineDataReason: in.Reason}
	}
	text := in.CreatedTitle
	switch in.Kind {
	case protocol.KindTask:
		if text == "" {
			text = "收到" + srcName + "消息"
		}
		if err := t.tl(ctx, tx, item, actor, protocol.TLItemCreated, text, data); err != nil {
			return nil, err
		}
		if err := t.tl(ctx, tx, item, actor, protocol.TLItemQueued, "进入待领取", nil); err != nil {
			return nil, err
		}
	case protocol.KindSelf:
		if text == "" {
			text = "收到" + srcName + "事项"
		}
		if err := t.tl(ctx, tx, item, actor, protocol.TLItemCreated, text, data); err != nil {
			return nil, err
		}
	case protocol.KindWait:
		if err := t.tl(ctx, tx, item, actor, protocol.TLItemCreated, "等待 "+*item.WaitOnLabel+" 回复", data); err != nil {
			return nil, err
		}
	}
	return item, nil
}

// sourceName 返回时间线文案里的来源名：来源的 display_name，取不到时用 channel_label。
func (t *transitions) sourceName(tx store.ReadTx, o protocol.Origin) string {
	if o.SourceID != nil {
		if s, err := tx.Source(*o.SourceID); err == nil && s.DisplayName != "" {
			return s.DisplayName
		}
	}
	return o.ChannelLabel
}

// ---- T4、T5 ----

// Assign 实现 items.assign（SPEC §5.3 T4）：目标可以是任一已批准的智能体，不受路由限制；null 取消指派。
// 返工中的事项也可改派，打回意见留在事项上随之转交。目标不是已批准的智能体时 NOT_ELIGIBLE。
func (t *transitions) Assign(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemsAssignParams) (*store.Item, error) {
	if p.Role != protocol.RoleUI {
		return nil, errForbidden()
	}
	if err := ValidateTransitionParams(in); err != nil {
		return nil, err
	}
	item, err := uiItem(tx, p, in.ItemID)
	if err != nil {
		return nil, err
	}
	var target *store.Client
	if in.ClientID.Value != nil {
		if target, err = approvedAgent(tx, *in.ClientID.Value); err != nil {
			return nil, err
		}
		if target == nil {
			return nil, errNotEligible()
		}
	}
	if item.State != protocol.StatePending {
		return nil, errInvalidState(item.State)
	}
	if err := checkVersion(item, in.ExpectedVersion); err != nil {
		return nil, err
	}
	now := t.now()
	if target == nil {
		if item.AssigneeClientID == nil {
			return item, nil
		}
		item.AssigneeClientID = nil
		if err := t.tl(ctx, tx, item, ActorUser, protocol.TLItemUnassigned, "取消指派", nil); err != nil {
			return nil, err
		}
	} else {
		if strEq(item.AssigneeClientID, target.ID) {
			return item, nil
		}
		item.AssigneeClientID = &target.ID
		if err := t.tl(ctx, tx, item, ActorUser, protocol.TLItemAssigned, "指派给 "+target.DisplayName,
			protocol.Object{protocol.TimelineDataBy: target.ID}); err != nil {
			return nil, err
		}
	}
	return item, bump(tx, item, now)
}

// TakeOver 实现 items.take_over（SPEC §5.3 T5）：pending → todo，kind 改为 self，清空指派。
func (t *transitions) TakeOver(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemActionParams) (*store.Item, error) {
	item, err := t.uiAction(tx, p, in, protocol.StatePending)
	if err != nil {
		return nil, err
	}
	now := t.now()
	item.Kind, item.AssigneeClientID = protocol.KindSelf, nil
	setState(item, protocol.StateTodo, now)
	if err := t.tl(ctx, tx, item, ActorUser, protocol.TLItemTakenOver, "你决定自己处理", nil); err != nil {
		return nil, err
	}
	return item, bump(tx, item, now)
}

// uiAction 是只带 expected_version 的 UI 动作的公共检查：取事项 → 状态 ∈ states（严格比较 state）→ version。
func (t *transitions) uiAction(tx store.ReadTx, p Principal, in *protocol.ItemActionParams, states ...protocol.State) (*store.Item, error) {
	if p.Role != protocol.RoleUI {
		return nil, errForbidden()
	}
	if err := ValidateTransitionParams(in); err != nil {
		return nil, err
	}
	item, err := uiItem(tx, p, in.ItemID)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(states, item.State) {
		return nil, errInvalidState(item.State)
	}
	return item, checkVersion(item, in.ExpectedVersion)
}

// ---- T6、T6b（由 P07 的 Claims 调用） ----

// ApplyClaim 写入领取（SPEC §5.3 T6、§18.3）：调用方（P07 ClaimOnce）已完成可见性、暂停、资格与 resume 校验。
// pending → in_progress；签发租约（claim_gen+1）；holder、executor 设为 A；写入 resume；进入新一轮时清空计划与进度说明。
// 事项不是 pending 时返回 INVALID_STATE（防御）。返回租约原文。
func (c *Core) ApplyClaim(ctx context.Context, tx store.WriteTx, p Principal, item *store.Item, resume *protocol.Resume) (string, error) {
	if p.Role != protocol.RoleAgent || p.Client == nil {
		return "", errForbidden()
	}
	if item.State != protocol.StatePending || item.Kind != protocol.KindTask {
		return "", errInvalidState(item.State)
	}
	if err := ValidateResume(resume); err != nil {
		return "", err
	}
	newRound, err := isNewRound(tx, item)
	if err != nil {
		return "", err
	}
	now := c.Clock.Now()
	lease, err := c.Leases.Issue(ctx, tx, item, p.ClientID())
	if err != nil {
		return "", err
	}
	id := p.ClientID()
	item.HolderClientID, item.ExecutorClientID, item.Resume = &id, &id, resume
	if newRound && (len(item.Plan) > 0 || item.ProgressText != "") {
		// 进入新一轮清空计划（T6）与上一轮的进度说明；计划变化只递增 progress_rev（I-5）。
		item.Plan, item.ProgressText = nil, ""
		item.ProgressRev++
	}
	setState(item, protocol.StateInProgress, now)
	text := p.Client.DisplayName + " 领取任务"
	if item.Round > 1 {
		text = p.Client.DisplayName + " 领取返工（第 " + strconv.Itoa(item.Round) + " 轮）"
	}
	if err := c.Timeline.Append(ctx, tx, item, p.Actor(), protocol.TLTaskClaimed, text, roundData(item.Round)); err != nil {
		return "", err
	}
	return lease, bump(tx, item, now)
}

// isNewRound 判断本次领取是否进入新一轮：本轮还没有过领取或自登记（时间线里没有 data.round 等于当前轮的
// task.claimed、task.tracked）。同一轮里释放后再领取保留计划（SPEC §5.3 T6）。
func isNewRound(tx store.ReadTx, item *store.Item) (bool, error) {
	evs, err := tx.Timeline(item.Seq)
	if err != nil {
		return false, err
	}
	for _, e := range evs {
		if e.Type != protocol.TLTaskClaimed && e.Type != protocol.TLTaskTracked {
			continue
		}
		if r, ok := dataInt(e.Data[protocol.TimelineDataRound]); ok && r == int64(item.Round) {
			return false, nil
		}
	}
	return true, nil
}

func dataInt(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case float64:
		return int64(n), true
	case int:
		return int64(n), true
	case int64:
		return n, true
	}
	return 0, false
}

// ApplyTakeover 实现新会话接手（SPEC §5.3 T6b、§18.3 takeover 分支、§5.9）：持有者必须是调用方，
// 否则 TASK_NOT_HELD（reason 为调用方最近一个租约的结束原因或 unknown_lease）；有效状态必须是 in_progress
// 或 waiting_input（含相应的 snoozed），否则 INVALID_STATE。旧租约以 taken_over 结束，作废本代未挂接的成果，
// 签发新租约（claim_gen+1），以 taken_over 通知原会话；状态不变。resume 非 nil 时更新。
// 服务暂停不拦截接手（§5.4）。调用方先用 Visibility.GetVisible 取得 item（第 7 级）。
func (c *Core) ApplyTakeover(ctx context.Context, tx store.WriteTx, p Principal, item *store.Item, resume *protocol.Resume) (string, error) {
	if p.Role != protocol.RoleAgent || p.Client == nil {
		return "", errForbidden()
	}
	if err := ValidateResume(resume); err != nil {
		return "", err
	}
	if !strEq(item.HolderClientID, p.ClientID()) {
		return "", c.lastNotHeld(tx, item, p.ClientID())
	}
	switch EffectiveState(item) {
	case protocol.StateInProgress, protocol.StateWaitingInput:
	default:
		return "", errInvalidState(item.State)
	}
	now := c.Clock.Now()
	if err := c.Leases.End(ctx, tx, item, protocol.LeaseTakenOver); err != nil {
		return "", err
	}
	if err := c.Artifacts.DropUnattached(ctx, tx, item, item.ClaimGen); err != nil {
		return "", err
	}
	if err := tx.AppendAgentEvent(&store.AgentEvent{ItemSeq: item.Seq, ClientID: p.ClientID(),
		Reason: protocol.WaitTakenOver, At: now}); err != nil {
		return "", err
	}
	lease, err := c.Leases.Issue(ctx, tx, item, p.ClientID())
	if err != nil {
		return "", err
	}
	if resume != nil {
		item.Resume = resume
	}
	if err := c.Timeline.Append(ctx, tx, item, p.Actor(), protocol.TLTaskTakenOver, p.Client.DisplayName+" 在新会话中接手",
		roundData(item.Round)); err != nil {
		return "", err
	}
	return lease, bump(tx, item, now)
}

// ---- T7–T13：持有者方法 ----

// Track 实现 tasks.track（SPEC §5.3 T7、§8.4）：服务暂停时 SERVICE_PAUSED（第 8 级），
// rules.track_agent_tasks 关闭时 RULE_DISABLED（第 9 级）。新建 in_progress 的自登记任务并签发租约。
func (t *transitions) Track(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.TasksTrackParams) (*store.Item, string, error) {
	if p.Role != protocol.RoleAgent || p.Client == nil {
		return nil, "", errForbidden()
	}
	if err := ValidateTransitionParams(in); err != nil {
		return nil, "", err
	}
	acc, err := Accepting(tx)
	if err != nil {
		return nil, "", err
	}
	if !acc {
		return nil, "", protocol.NewError(protocol.CodeServicePaused, "")
	}
	on, err := SettingBool(tx, protocol.SettingRulesTrackAgentTasks)
	if err != nil {
		return nil, "", err
	}
	if !on {
		return nil, "", protocol.NewError(protocol.CodeRuleDisabled, "")
	}
	now := t.now()
	title, _ := checkText("title", in.Title, 1, MaxTitle, false)
	summary := ""
	if in.Summary != nil {
		summary = NormalizeText(*in.Summary, false)
	}
	a := p.Client
	origin := protocol.Origin{SourceType: protocol.SourceTypeAgent, ChannelLabel: a.DisplayName + trackChannelSufix,
		Trust: protocol.TrustAgent, ContentTrust: protocol.ContentTrustThirdParty, ReceivedAt: protocol.NewTime(now)}
	item := newItem(now, protocol.KindTask, protocol.StateInProgress, title, summary, origin)
	item.Tracked = true
	id := a.ID
	item.HolderClientID, item.ExecutorClientID, item.Resume = &id, &id, in.Resume
	if err := tx.InsertItem(item); err != nil {
		return nil, "", err
	}
	lease, err := t.c.Leases.Issue(ctx, tx, item, a.ID)
	if err != nil {
		return nil, "", err
	}
	if err := tx.UpdateItem(item); err != nil {
		return nil, "", err
	}
	if err := t.tl(ctx, tx, item, p.Actor(), protocol.TLTaskTracked, a.DisplayName+" 登记了一个任务", roundData(1)); err != nil {
		return nil, "", err
	}
	return item, lease, nil
}

// Plan 实现 tasks.plan（SPEC §5.3 T8）：只递增 progress_rev；本轮首次设置计划时记 task.plan_set。
func (t *transitions) Plan(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.TasksPlanParams) (*store.Item, error) {
	item, err := t.agentItem(ctx, tx, p, in.TaskID, in.Lease, in)
	if err != nil {
		return nil, err
	}
	if item.State != protocol.StateInProgress {
		return nil, errInvalidState(item.State)
	}
	first := len(item.Plan) == 0
	plan := make([]protocol.Step, len(in.Steps))
	for i, s := range in.Steps {
		plan[i] = protocol.Step{Index: i, Title: NormalizeText(s, false), Status: protocol.StepTodo}
	}
	item.Plan = plan
	item.ProgressRev++
	if err := tx.UpdateItem(item); err != nil {
		return nil, err
	}
	if first {
		if err := t.tl(ctx, tx, item, p.Actor(), protocol.TLTaskPlanSet,
			p.Client.DisplayName+" 制定了计划（"+strconv.Itoa(len(plan))+" 步）", roundData(item.Round)); err != nil {
			return nil, err
		}
	}
	return item, nil
}

// Progress 实现 tasks.progress（SPEC §5.3 T8、§6.5.1）：step=N 表示下标为 N 的步骤正在进行（下标从 0 开始，
// §4.1.2），比 N 小的都已完成；done=true 表示全部完成；step 越界 BAD_REQUEST(field=step)。
// 写 progress_at，只递增 progress_rev；每个新完成的步骤记一条 task.step_done。
func (t *transitions) Progress(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.TasksProgressParams) (*store.Item, error) {
	item, err := t.agentItem(ctx, tx, p, in.TaskID, in.Lease, in)
	if err != nil {
		return nil, err
	}
	if item.State != protocol.StateInProgress {
		return nil, errInvalidState(item.State)
	}
	done := in.Done != nil && *in.Done
	if in.Step != nil && *in.Step >= len(item.Plan) {
		return nil, protocol.BadRequest("step", "step 越界")
	}
	now := t.now()
	var finished []protocol.Step
	if done || in.Step != nil {
		plan := slices.Clone(item.Plan)
		for i := range plan {
			want := protocol.StepDone
			if !done {
				switch {
				case i == *in.Step:
					want = protocol.StepDoing
				case i > *in.Step:
					want = protocol.StepTodo
				}
			}
			if want == protocol.StepDone && plan[i].Status != protocol.StepDone {
				finished = append(finished, plan[i])
			}
			plan[i].Status = want
		}
		item.Plan = plan
	}
	if in.Text != nil {
		item.ProgressText = NormalizeText(*in.Text, false)
	}
	item.ProgressAt = &now
	item.ProgressRev++
	if err := tx.UpdateItem(item); err != nil {
		return nil, err
	}
	for _, s := range finished {
		if err := t.tl(ctx, tx, item, p.Actor(), protocol.TLTaskStepDone, "完成步骤："+s.Title,
			protocol.Object{"step": s.Index}); err != nil {
			return nil, err
		}
	}
	return item, nil
}

// Update 实现 tasks.update（SPEC §5.3 T9、§5.3 搁置中被操作）：有效状态 in_progress、waiting_input；
// 搁置中保持搁置，只改字段；version+1。内容与当前相同则不写。
func (t *transitions) Update(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.TasksUpdateParams) (*store.Item, error) {
	item, err := t.agentItem(ctx, tx, p, in.TaskID, in.Lease, in)
	if err != nil {
		return nil, err
	}
	switch EffectiveState(item) {
	case protocol.StateInProgress, protocol.StateWaitingInput:
	default:
		return nil, errInvalidState(item.State)
	}
	var titleChanged, summaryChanged bool
	if in.Title != nil {
		if v := NormalizeText(*in.Title, false); v != item.Title {
			item.Title, titleChanged = v, true
		}
	}
	if in.Summary != nil {
		if v := NormalizeText(*in.Summary, false); v != item.Summary {
			item.Summary, summaryChanged = v, true
		}
	}
	if !titleChanged && !summaryChanged {
		return item, nil
	}
	what := "标题"
	switch {
	case titleChanged && summaryChanged:
		what = "标题和摘要"
	case summaryChanged:
		what = "摘要"
	}
	if err := t.tl(ctx, tx, item, p.Actor(), protocol.TLTaskUpdated, p.Client.DisplayName+" 更新了"+what, nil); err != nil {
		return nil, err
	}
	return item, bump(tx, item, t.now())
}

// Ask 实现 tasks.ask（SPEC §5.3 T10）：in_progress → waiting_input，新建 Exchange，登记 input 通知意图。
func (t *transitions) Ask(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.TasksAskParams) (*store.Item, error) {
	item, err := t.agentItem(ctx, tx, p, in.TaskID, in.Lease, in)
	if err != nil {
		return nil, err
	}
	if item.State != protocol.StateInProgress {
		return nil, errInvalidState(item.State)
	}
	if err := withdrawOpen(tx, item); err != nil { // 防御：in_progress 不应有未结问题（迁移 v2 唯一索引）
		return nil, err
	}
	all, err := tx.Exchanges(item.Seq, 0)
	if err != nil {
		return nil, err
	}
	now := t.now()
	var choices []string
	if in.Choices != nil {
		for _, ch := range *in.Choices {
			choices = append(choices, NormalizeText(ch, false))
		}
	}
	ex := &store.Exchange{ItemSeq: item.Seq, Round: item.Round, Seq: len(all) + 1, Question: in.Question,
		Choices: choices, AskedAt: now}
	if err := tx.InsertExchange(ex); err != nil {
		return nil, err
	}
	setState(item, protocol.StateWaitingInput, now)
	who := p.Client.DisplayName
	if err := t.tl(ctx, tx, item, p.Actor(), protocol.TLTaskAsked, who+" 等待你补充："+prefix(in.Question, 30), nil); err != nil {
		return nil, err
	}
	if err := t.intent(ctx, tx, item, protocol.NotifyInput, "input:"+item.ID()+":"+strconv.Itoa(ex.Seq),
		who+" 需要你补充信息", prefix(in.Question, 60)); err != nil {
		return nil, err
	}
	return item, bump(tx, item, now)
}

// Submit 实现 tasks.submit（SPEC §5.3 T12、§18.5、§5.3 搁置中被操作）：有效状态 in_progress、waiting_input；
// 成果经 ArtifactHooks.Attach 校验并挂接（第 13 级）；新建 Submission；撤回未回答的问题；取消搁置；
// 进入 awaiting_review；租约以 submitted 结束；登记 review 通知意图。
func (t *transitions) Submit(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.TasksSubmitParams) (*store.Item, error) {
	item, err := t.agentItem(ctx, tx, p, in.TaskID, in.Lease, in)
	if err != nil {
		return nil, err
	}
	switch EffectiveState(item) {
	case protocol.StateInProgress, protocol.StateWaitingInput:
	default:
		return nil, errInvalidState(item.State)
	}
	brief, hasBrief, err := ResearchBriefOf(item)
	if err != nil {
		return nil, err
	}
	if hasBrief && !researchHasUnverifiedLine(in.Summary) {
		return nil, protocol.BadRequest("summary", "缺少未验证项行").WithDetail(protocol.DetailReason, protocol.ResearchReasonUnverifiedLineMissing)
	}
	var ids []string
	if in.ArtifactIDs != nil {
		seen := make(map[string]bool, len(*in.ArtifactIDs))
		for _, id := range *in.ArtifactIDs {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	var attached []*store.Artifact
	if len(ids) > 0 {
		if attached, err = t.c.Artifacts.Attach(ctx, tx, item, p.ClientID(), ids); err != nil {
			return nil, err
		}
	}
	artIDs := make([]string, 0, len(attached))
	for _, a := range attached {
		artIDs = append(artIDs, a.ID)
	}
	if hasBrief {
		if t.c.ResearchArtifacts == nil {
			return nil, protocol.NewError(protocol.CodeInternal, "研究校验器不可用")
		}
		if err := t.c.ResearchArtifacts.Validate(ctx, tx, ResearchSubmission{ItemID: item.ID(), Round: item.Round, Brief: brief, Artifacts: attached}); err != nil {
			return nil, err
		}
	}
	if len(attached) == 0 && len(ids) > 0 {
		artIDs = ids
	}
	now := t.now()
	if err := tx.InsertSubmission(&store.Submission{ItemSeq: item.Seq, Round: item.Round, Summary: in.Summary,
		ArtifactIDs: artIDs, SubmittedAt: now, SubmittedBy: p.ClientID()}); err != nil {
		return nil, err
	}
	if err := withdrawOpen(tx, item); err != nil {
		return nil, err
	}
	item.Snooze = nil
	setState(item, protocol.StateAwaitingReview, now)
	if err := t.c.Leases.End(ctx, tx, item, protocol.LeaseSubmitted); err != nil {
		return nil, err
	}
	who := p.Client.DisplayName
	if err := t.tl(ctx, tx, item, p.Actor(), protocol.TLTaskSubmitted, who+" 提交成果", roundData(item.Round)); err != nil {
		return nil, err
	}
	if err := t.tl(ctx, tx, item, ActorSystem, protocol.TLItemAwaitingReview, "等待用户验收", nil); err != nil {
		return nil, err
	}
	if err := t.intent(ctx, tx, item, protocol.NotifyReview, "review:"+item.ID()+":"+strconv.Itoa(item.Round),
		who+" 已提交成果，等待你验收", item.Title); err != nil {
		return nil, err
	}
	return item, bump(tx, item, now)
}

// researchHasUnverifiedLine 检查提交说明中是否有独立一行以「未验证项：」开头（AM-041）。
func researchHasUnverifiedLine(summary string) bool {
	for _, line := range strings.Split(summary, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "未验证项：") && strings.TrimSpace(strings.TrimPrefix(trimmed, "未验证项：")) != "" {
			return true
		}
	}
	return false
}

// AgentRelease 实现 tasks.release（SPEC §5.3 T13、§5.3 搁置中被操作）：有效状态 in_progress、waiting_input →
// pending；清空 holder、executor、assignee；租约以 released 结束；作废本轮未挂接的成果；带原因时登记 blocked 意图。
func (t *transitions) AgentRelease(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.TasksReleaseParams) (*store.Item, error) {
	item, err := t.agentItem(ctx, tx, p, in.TaskID, in.Lease, in)
	if err != nil {
		return nil, err
	}
	switch EffectiveState(item) {
	case protocol.StateInProgress, protocol.StateWaitingInput:
	default:
		return nil, errInvalidState(item.State)
	}
	reason := ""
	if in.Reason != nil {
		reason = NormalizeText(*in.Reason, false)
	}
	gen := item.ClaimGen
	now := t.now()
	if err := t.unhold(ctx, tx, item, protocol.LeaseReleased, now, false); err != nil {
		return nil, err
	}
	who := p.Client.DisplayName
	text := who + " 释放任务，回到待领取"
	var data protocol.Object
	if reason != "" {
		text += "：" + reason
		data = protocol.Object{protocol.TimelineDataReason: reason}
	}
	if err := t.tl(ctx, tx, item, p.Actor(), protocol.TLTaskReleasedByAgent, text, data); err != nil {
		return nil, err
	}
	if reason != "" {
		if err := t.intent(ctx, tx, item, protocol.NotifyBlocked, "release:"+item.ID()+":"+strconv.FormatInt(gen, 10),
			who+" 放弃了任务："+prefix(reason, 60), item.Title); err != nil {
			return nil, err
		}
	}
	return item, bump(tx, item, now)
}

// ---- T11、T14–T20、T24：UI 方法 ----

// Answer 实现 items.answer（SPEC §5.3 T11）：waiting_input → in_progress，写入回答，以 answered 通知持有者。
func (t *transitions) Answer(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemsAnswerParams) (*store.Item, error) {
	if p.Role != protocol.RoleUI {
		return nil, errForbidden()
	}
	if err := ValidateTransitionParams(in); err != nil {
		return nil, err
	}
	item, err := uiItem(tx, p, in.ItemID)
	if err != nil {
		return nil, err
	}
	if item.State != protocol.StateWaitingInput {
		return nil, errInvalidState(item.State)
	}
	if err := checkVersion(item, in.ExpectedVersion); err != nil {
		return nil, err
	}
	ex, err := openExchange(tx, item)
	if err != nil {
		return nil, err
	}
	if ex == nil {
		return nil, errInvalidState(item.State)
	}
	now := t.now()
	ans := in.Text
	ex.Answer, ex.AnsweredAt = &ans, &now
	if err := tx.UpdateExchange(ex); err != nil {
		return nil, err
	}
	setState(item, protocol.StateInProgress, now)
	if err := t.tl(ctx, tx, item, ActorUser, protocol.TLTaskAnswered, "你补充了信息", nil); err != nil {
		return nil, err
	}
	if err := t.agentEvent(tx, item, item.HolderClientID, protocol.WaitAnswered); err != nil {
		return nil, err
	}
	return item, bump(tx, item, now)
}

// UserRelease 实现 items.release（SPEC §5.3 T14）：in_progress、waiting_input → pending；同 T13，
// 租约以 user_released 结束，以 user_released 通知原持有者。
func (t *transitions) UserRelease(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemActionParams) (*store.Item, error) {
	item, err := t.uiAction(tx, p, in, protocol.StateInProgress, protocol.StateWaitingInput)
	if err != nil {
		return nil, err
	}
	holder := item.HolderClientID
	who := name(tx, holder)
	now := t.now()
	if err := t.unhold(ctx, tx, item, protocol.LeaseUserReleased, now, false); err != nil {
		return nil, err
	}
	if err := t.tl(ctx, tx, item, ActorUser, protocol.TLTaskReleasedByUser, "你把任务从 "+who+" 收回，回到待领取", nil); err != nil {
		return nil, err
	}
	if err := t.agentEvent(tx, item, holder, protocol.WaitUserReleased); err != nil {
		return nil, err
	}
	return item, bump(tx, item, now)
}

// Accept 实现 items.accept（SPEC §5.3 T15、§18.6、I-1）：awaiting_review、todo → done，close_reason=accepted；
// 清空 holder，保留 executor；以 accepted 通知执行者。只有 ui 身份可以调用。
func (t *transitions) Accept(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemActionParams) (*store.Item, error) {
	item, err := t.uiAction(tx, p, in, protocol.StateAwaitingReview, protocol.StateTodo)
	if err != nil {
		return nil, err
	}
	now := t.now()
	wasReview := item.State == protocol.StateAwaitingReview
	latest, err := tx.Submissions(item.Seq, 1)
	if err != nil {
		return nil, err
	}
	type timelineArtifact struct {
		ID     string `json:"id"`
		SHA256 string `json:"sha256"`
	}
	data := protocol.Object{protocol.TimelineDataArtifacts: []timelineArtifact{}}
	if len(latest) > 0 {
		last := latest[0]
		data[protocol.TimelineDataRound] = last.Round
		artifacts := make([]timelineArtifact, 0, len(last.ArtifactIDs))
		for _, id := range last.ArtifactIDs {
			a, err := tx.Artifact(id)
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			artifacts = append(artifacts, timelineArtifact{ID: a.ID, SHA256: a.SHA256})
		}
		data[protocol.TimelineDataArtifacts] = artifacts
	}
	t.close(item, protocol.CloseAccepted, now)
	if err := t.tl(ctx, tx, item, ActorUser, protocol.TLItemAccepted, "你确认完成，事项已闭环", data); err != nil {
		return nil, err
	}
	if wasReview {
		if err := t.agentEvent(tx, item, item.ExecutorClientID, protocol.WaitAccepted); err != nil {
			return nil, err
		}
	}
	return item, bump(tx, item, now)
}

func (t *transitions) close(item *store.Item, reason protocol.CloseReason, now time.Time) {
	r := reason
	item.CloseReason, item.ClosedAt = &r, &now
	item.HolderClientID, item.Snooze, item.LeaseHash = nil, nil, nil
	setState(item, protocol.StateDone, now)
}

// Reject 实现 items.reject（SPEC §5.3 T16、§18.6）：awaiting_review（task）→ pending；assignee 设为仍是已批准
// 智能体的 executor；清空 holder；round+1；记录打回意见；以 rejected 通知执行者。
func (t *transitions) Reject(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemsRejectParams) (*store.Item, error) {
	if p.Role != protocol.RoleUI {
		return nil, errForbidden()
	}
	if err := ValidateTransitionParams(in); err != nil {
		return nil, err
	}
	item, err := uiItem(tx, p, in.ItemID)
	if err != nil {
		return nil, err
	}
	if item.State != protocol.StateAwaitingReview || item.Kind != protocol.KindTask {
		return nil, errInvalidState(item.State)
	}
	if err := checkVersion(item, in.ExpectedVersion); err != nil {
		return nil, err
	}
	now := t.now()
	item.AssigneeClientID = nil
	if item.ExecutorClientID != nil {
		a, err := approvedAgent(tx, *item.ExecutorClientID)
		if err != nil {
			return nil, err
		}
		if a != nil {
			id := a.ID
			item.AssigneeClientID = &id
		}
	}
	fb := in.Feedback
	item.HolderClientID, item.ReworkFeedback, item.Snooze = nil, &fb, nil
	item.Round++
	setState(item, protocol.StatePending, now)
	if err := t.tl(ctx, tx, item, ActorUser, protocol.TLItemRejected, "你打回修改："+prefix(fb, 30), roundData(item.Round)); err != nil {
		return nil, err
	}
	if err := t.agentEvent(tx, item, item.ExecutorClientID, protocol.WaitRejected); err != nil {
		return nil, err
	}
	return item, bump(tx, item, now)
}

// Snooze 实现 items.snooze（SPEC §5.3 T17、§5.5）：waiting_input、awaiting_review、todo、alert_open → snoozed，
// 记录 resume_state，保留 holder 和租约。到点时间与 label 由注入的 SnoozeFunc 计算（P10）；
// 19:50 之后请求 tonight 等参数错误按第 5 级先返回。
func (t *transitions) Snooze(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemsSnoozeParams) (*store.Item, error) {
	if p.Role != protocol.RoleUI {
		return nil, errForbidden()
	}
	if err := ValidateTransitionParams(in); err != nil {
		return nil, err
	}
	now := t.now()
	until, label, err := t.c.Snooze(now, t.c.Clock.Location(), in.Option)
	if err != nil {
		return nil, err
	}
	item, err := uiItem(tx, p, in.ItemID)
	if err != nil {
		return nil, err
	}
	switch item.State {
	case protocol.StateWaitingInput, protocol.StateAwaitingReview, protocol.StateTodo, protocol.StateAlertOpen:
	default:
		return nil, errInvalidState(item.State)
	}
	if err := checkVersion(item, in.ExpectedVersion); err != nil {
		return nil, err
	}
	opt := in.Option
	item.Snooze = &store.Snooze{Until: until, Option: &opt, Label: label, ResumeState: item.State}
	setState(item, protocol.StateSnoozed, now)
	if err := t.tl(ctx, tx, item, ActorUser, protocol.TLItemSnoozed, "搁置："+label,
		protocol.Object{protocol.TimelineDataOption: string(opt)}); err != nil {
		return nil, err
	}
	return item, bump(tx, item, now)
}

// Wake 实现 items.wake（SPEC §5.3 T18 手动、T19）：snoozed → resume_state；waiting_on → todo（kind 改为 self）。
func (t *transitions) Wake(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemActionParams) (*store.Item, error) {
	item, err := t.uiAction(tx, p, in, protocol.StateSnoozed, protocol.StateWaitingOn)
	if err != nil {
		return nil, err
	}
	return item, t.wake(ctx, tx, item, ActorUser)
}

func (t *transitions) wake(ctx context.Context, tx store.WriteTx, item *store.Item, actor string) error {
	now := t.now()
	if item.State == protocol.StateWaitingOn {
		item.WaitOnLabel = nil
		item.Kind = protocol.KindSelf
		setState(item, protocol.StateTodo, now)
	} else {
		resume := protocol.StateTodo
		if item.Snooze != nil && item.Snooze.ResumeState != "" {
			resume = item.Snooze.ResumeState
		}
		item.Snooze = nil
		setState(item, resume, now)
	}
	if err := t.tl(ctx, tx, item, actor, protocol.TLItemWoken, "移回「需要你」", nil); err != nil {
		return err
	}
	return bump(tx, item, now)
}

// WakeDue 是到点唤醒（SPEC §5.3 T18、§18.7）：由计时器（P10）在事务里调用。事项已不在 snoozed、
// 或还没到点时什么都不做。唤醒后登记 snooze_due 通知意图（collapse_key 为 snooze:<id>:<until>）。
func (t *transitions) WakeDue(ctx context.Context, tx store.WriteTx, item *store.Item) error {
	if item.State != protocol.StateSnoozed || item.Snooze == nil || item.Snooze.Until == nil ||
		item.Snooze.Until.After(t.now()) {
		return nil
	}
	until := protocol.NewTime(*item.Snooze.Until).String()
	label := item.Snooze.Label
	if err := t.wake(ctx, tx, item, ActorSystem); err != nil {
		return err
	}
	return t.intent(ctx, tx, item, protocol.NotifySnoozeDue, "snooze:"+item.ID()+":"+until, "提醒："+item.Title, label)
}

// Reopen 实现 items.reopen（SPEC §5.3 T20）：done → 有成果（至少一条 Submission）时 awaiting_review 且
// holder 恢复为 executor；kind=task 但没有成果时 pending（清空指派与执行者）；其余 todo（kind 改为 self）。
func (t *transitions) Reopen(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemActionParams) (*store.Item, error) {
	item, err := t.uiAction(tx, p, in, protocol.StateDone)
	if err != nil {
		return nil, err
	}
	now := t.now()
	subs, err := tx.Submissions(item.Seq, 1)
	if err != nil {
		return nil, err
	}
	item.ClosedAt, item.CloseReason = nil, nil
	switch {
	case item.Kind == protocol.KindTask && len(subs) > 0 && item.ExecutorClientID != nil:
		h := *item.ExecutorClientID
		item.HolderClientID = &h
		setState(item, protocol.StateAwaitingReview, now)
	case item.Kind == protocol.KindTask:
		// 有成果但执行者已被 T13/T14 清空时，没有可恢复的 holder（I-2），也回到 pending。
		item.AssigneeClientID, item.HolderClientID = nil, nil
		setState(item, protocol.StatePending, now)
	default:
		item.Kind = protocol.KindSelf
		setState(item, protocol.StateTodo, now)
	}
	if err := t.tl(ctx, tx, item, ActorUser, protocol.TLItemReopened, "你重新打开了事项", nil); err != nil {
		return nil, err
	}
	return item, bump(tx, item, now)
}

// Dismiss 实现 items.dismiss（SPEC §5.3 T24、§18.6）：有效状态 pending、in_progress、waiting_input → done，
// close_reason=dismissed；有租约时以 dismissed 结束并通知持有者，作废本轮未挂接的成果；清空 holder 与搁置，保留 executor。
func (t *transitions) Dismiss(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemActionParams) (*store.Item, error) {
	if p.Role != protocol.RoleUI {
		return nil, errForbidden()
	}
	if err := ValidateTransitionParams(in); err != nil {
		return nil, err
	}
	item, err := uiItem(tx, p, in.ItemID)
	if err != nil {
		return nil, err
	}
	switch EffectiveState(item) {
	case protocol.StatePending, protocol.StateInProgress, protocol.StateWaitingInput:
	default:
		return nil, errInvalidState(item.State)
	}
	if item.Kind != protocol.KindTask {
		return nil, errInvalidState(item.State)
	}
	if err := checkVersion(item, in.ExpectedVersion); err != nil {
		return nil, err
	}
	now := t.now()
	holder := item.HolderClientID
	if err := t.c.Artifacts.DropUnattached(ctx, tx, item, item.ClaimGen); err != nil {
		return nil, err
	}
	if item.LeaseHash != nil || holder != nil {
		if err := t.c.Leases.End(ctx, tx, item, protocol.LeaseDismissed); err != nil {
			return nil, err
		}
		if err := t.agentEvent(tx, item, holder, protocol.WaitDismissed); err != nil {
			return nil, err
		}
	}
	t.close(item, protocol.CloseDismissed, now)
	if err := t.tl(ctx, tx, item, ActorUser, protocol.TLItemDismissed, "你标记为不需要处理", nil); err != nil {
		return nil, err
	}
	return item, bump(tx, item, now)
}

// ---- T21–T23：系统提醒与移除 ----

// findAlert 返回 (code, subject) 的未解决提醒（alert_open，或 resume_state=alert_open 的 snoozed），I-10。
func findAlert(tx store.ReadTx, code protocol.AlertCode, subjectID string) (*store.Item, error) {
	items, err := tx.ListItems(store.ItemQuery{Kinds: []protocol.Kind{protocol.KindAlert},
		States: []protocol.State{protocol.StateAlertOpen, protocol.StateSnoozed}})
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		if it.Alert != nil && it.Alert.Code == code && it.Alert.SubjectID == subjectID {
			return it, nil
		}
	}
	return nil, nil
}

// RaiseAlert 产生系统提醒（SPEC §5.3 T21、§9.6、I-10）：同一 (code, subject_id) 已有未解决提醒时只更新内容
// （有变化才追加时间线并 version+1）。CLIENT_APPROVAL 首次产生时登记 approval 通知意图（§12.2）。
func (t *transitions) RaiseAlert(ctx context.Context, tx store.WriteTx, in AlertSpec) (*store.Item, error) {
	title := NormalizeTruncate(in.Title, MaxTitle, true)
	if title == "" || in.Code == "" || in.SubjectID == "" {
		return nil, protocol.BadRequest("alert", "提醒不完整")
	}
	msg := NormalizeTruncate(in.Message, MaxSummary, false)
	affected := slices.Clone(in.Affected)
	now := t.now()
	ex, err := findAlert(tx, in.Code, in.SubjectID)
	if err != nil {
		return nil, err
	}
	if ex != nil {
		if ex.Title == title && ex.Summary == msg && ex.Alert.Message == msg && slices.Equal(ex.Alert.Affected, affected) {
			return ex, nil
		}
		ex.Title, ex.Summary = title, msg
		ex.Alert.Message, ex.Alert.Affected = msg, affected
		if err := t.tl(ctx, tx, ex, ActorSystem, protocol.TLAlertRaised, title, nil); err != nil {
			return nil, err
		}
		return ex, bump(tx, ex, now)
	}
	origin := protocol.Origin{SourceType: protocol.SourceTypeAgent, ChannelLabel: "系统提醒",
		Trust: protocol.TrustOwner, ContentTrust: protocol.ContentTrustThirdParty, ReceivedAt: protocol.NewTime(now)}
	who := in.SubjectID
	switch in.Code {
	case protocol.AlertClientApproval:
		cl, err := tx.Client(in.SubjectID)
		if err != nil {
			return nil, err
		}
		who = cl.DisplayName
		if cl.Kind == protocol.ClientSource {
			origin.SourceType = protocol.SourceTypeCLI
		}
	case protocol.AlertSourceAuth, protocol.AlertSourceError:
		source, err := tx.Source(in.SubjectID)
		if err != nil {
			return nil, err
		}
		origin.SourceID, origin.SourceType = &source.ID, source.Type
	default:
		return nil, protocol.BadRequest("alert", "未知提醒类型")
	}
	item := newItem(now, protocol.KindAlert, protocol.StateAlertOpen, title, msg, origin)
	item.Alert = &store.Alert{Code: in.Code, SubjectID: in.SubjectID, Message: msg, Affected: affected}
	if err := tx.InsertItem(item); err != nil {
		return nil, err
	}
	if err := t.tl(ctx, tx, item, ActorSystem, protocol.TLAlertRaised, title, nil); err != nil {
		return nil, err
	}
	if in.Code == protocol.AlertClientApproval {
		if err := t.intent(ctx, tx, item, protocol.NotifyApproval, "approval:"+in.SubjectID, who+" 请求接入回环", title); err != nil {
			return nil, err
		}
	}
	return item, nil
}

// ResolveAlert 解决系统提醒（SPEC §5.3 T22、§9.6）：未解决的提醒（含搁置中的）进入 resolved；没有时什么都不做。
// text 为空时用「已恢复」。
func (t *transitions) ResolveAlert(ctx context.Context, tx store.WriteTx, code protocol.AlertCode, subjectID, text string) error {
	item, err := findAlert(tx, code, subjectID)
	if err != nil || item == nil {
		return err
	}
	if text == "" {
		text = "已恢复"
	}
	now := t.now()
	item.Snooze = nil
	item.ClosedAt = &now
	setState(item, protocol.StateResolved, now)
	if err := t.tl(ctx, tx, item, ActorSystem, protocol.TLAlertResolved, text, nil); err != nil {
		return err
	}
	return bump(tx, item, now)
}

// RemoveHolder 是移除智能体记录的事项部分（SPEC §5.3 T23）：它持有的 in_progress、waiting_input（含相应的
// snoozed）回到 pending，保留 executor，清空 holder、assignee、搁置，租约以 client_removed 结束，以 client_removed
// 通知它；指派给它的 pending 清空指派；awaiting_review（含相应的 snoozed）保持不变。路由由 Clients.Remove 删除。
func (t *transitions) RemoveHolder(ctx context.Context, tx store.WriteTx, clientID string) error {
	if clientID == "" {
		return nil
	}
	who := name(tx, &clientID)
	held, err := tx.ListItems(store.ItemQuery{HolderClientID: clientID})
	if err != nil {
		return err
	}
	now := t.now()
	actor := ActorUser // T23 由 ui 发起（clients.remove）
	for _, item := range held {
		switch EffectiveState(item) {
		case protocol.StateInProgress, protocol.StateWaitingInput:
		default:
			continue
		}
		if err := t.unhold(ctx, tx, item, protocol.LeaseClientRemoved, now, true); err != nil {
			return err
		}
		if err := t.tl(ctx, tx, item, actor, protocol.TLTaskHolderRemoved, who+" 的记录已移除，任务回到待领取", nil); err != nil {
			return err
		}
		id := clientID
		if err := t.agentEvent(tx, item, &id, protocol.WaitClientRemoved); err != nil {
			return err
		}
		if err := bump(tx, item, now); err != nil {
			return err
		}
	}
	assigned, err := tx.ListItems(store.ItemQuery{AssigneeID: clientID, States: []protocol.State{protocol.StatePending}})
	if err != nil {
		return err
	}
	for _, item := range assigned {
		item.AssigneeClientID = nil
		if err := t.tl(ctx, tx, item, actor, protocol.TLTaskHolderRemoved, who+" 的记录已移除，任务回到待领取", nil); err != nil {
			return err
		}
		if err := bump(tx, item, now); err != nil {
			return err
		}
	}
	return nil
}
