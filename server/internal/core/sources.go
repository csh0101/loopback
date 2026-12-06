package core

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"unicode"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func init() { newSources = func(c *Core) Sources { return &sources{c} } }

// sources 实现 Sources（SPEC §6.5.3、§9.3、§9.6）。它自身不判断配置，只按调用方给出的状态维护来源行，
// 并按 §9.6 产生或解决 SOURCE_AUTH、SOURCE_ERROR 提醒与 blocked 通知意图。
type sources struct{ c *Core }

// 来源相关的文本上限（SPEC §6.5.3 sources.report 的 message ≤200）。
const (
	// MaxStatusMessage 是来源状态消息的长度上限（SPEC §6.5.3）。
	MaxStatusMessage = 200
	// sourcesMaxRef 是 items.push 的去重键长度上限（SPEC §6.5.3）。
	sourcesMaxRef = 128
)

// 内置来源的固定文案（SPEC §4.1.9、§9.2、§9.4）。
const (
	sourcesManualName = ManualChannel
	sourcesManualLet  = "M"
	sourcesFeishuName = "飞书"
	sourcesFeishuLet  = "飞"
	sourcesFoloName   = "Folo"
	sourcesFoloLet    = "F"
)

// 来源提醒的文案（SPEC §9.6）。
const (
	sourcesAuthAlertSuffix = "需要重新授权"
	sourcesErrorSuffix     = "需要处理"
	sourcesAuthCLIMeta     = "命令行来源"
	sourcesAuthConnMeta    = "连接器 · 断开期间的消息会在恢复后补齐"
	sourcesBlockedTitle    = "需要处理"
)

// ---- 参数校验（SPEC §5.10 第 5 级） ----

func sourcesIsBidi(r rune) bool     { return unicode.Is(unicode.Bidi_Control, r) }
func sourcesUnsafeRune(r rune) bool { return unicode.IsControl(r) || sourcesIsBidi(r) }

// 自由文本剔除双向控制符；ref 和 URL 需保留原值，含控制符时直接拒绝。
func sourcesText(s string) string {
	return strings.Map(func(r rune) rune {
		if sourcesIsBidi(r) {
			return -1
		}
		return r
	}, s)
}

// ValidateSourcesPush 校验 items.push 的字段（SPEC §6.5.3、§4.2、§9.3）：ref 1–128 字符，标题非空，
// kind 为 task、self、wait 之一，wait 时 wait_on_label 必填，url 必须是白名单 scheme。
// 不通过返回 BAD_REQUEST 并指明字段。标题、摘要的长度按 §4.2 截断，不在这里拒绝。
func ValidateSourcesPush(in *protocol.ItemsPushParams) error {
	if in == nil {
		return protocol.BadRequest("ref", "缺少参数")
	}
	ref := in.Ref
	if strings.IndexFunc(ref, sourcesUnsafeRune) >= 0 || runeLen(ref) < 1 || runeLen(ref) > sourcesMaxRef || NormalizeText(ref, false) == "" {
		return protocol.BadRequest("ref", "ref 应为 1–128 个字符")
	}
	if NormalizeText(sourcesText(in.Title), true) == "" {
		return protocol.BadRequest("title", "缺少标题")
	}
	switch in.Kind {
	case "", protocol.PushKindTask, protocol.PushKindSelf, protocol.PushKindWait:
	default:
		return protocol.BadRequest("kind", "kind 应为 task、self 或 wait")
	}
	if in.Kind == protocol.PushKindWait && (in.WaitOnLabel == nil || NormalizeText(sourcesText(*in.WaitOnLabel), true) == "") {
		return protocol.BadRequest("wait_on_label", "缺少 wait_on_label")
	}
	if in.URL != nil {
		if err := sourcesCheckURL("url", *in.URL); err != nil {
			return err
		}
	}
	// 标题与摘要的超长是截断（§4.2、§9.5.3），不在这里拒绝。
	return nil
}

// ValidateSourcesReport 校验 sources.report 的字段（SPEC §6.5.3）：status 为 ok、auth_failed、error，
// message 不超过 200 字符。
func ValidateSourcesReport(in *protocol.SourcesReportParams) error {
	if in == nil {
		return protocol.BadRequest("status", "缺少参数")
	}
	switch in.Status {
	case protocol.ReportStatusOK, protocol.ReportStatusAuthFailed, protocol.ReportStatusError:
	default:
		return protocol.BadRequest("status", "status 应为 ok、auth_failed 或 error")
	}
	if in.Message != nil && runeLen(*in.Message) > MaxStatusMessage {
		return protocol.BadRequest("message", "message 最多 200 个字符")
	}
	return nil
}

// ValidateSourcesPause 校验 sources.pause 的字段（SPEC §6.5.4）：source_id 非空，paused 必须给出。
func ValidateSourcesPause(in *protocol.SourcesPauseParams) error {
	if in == nil {
		return protocol.BadRequest("source_id", "缺少参数")
	}
	if in.SourceID == "" {
		return protocol.BadRequest("source_id", "缺少 source_id")
	}
	if in.Paused == nil {
		return protocol.BadRequest("paused", "缺少 paused")
	}
	return nil
}

// ValidateSourcesRemove 校验 sources.remove 的字段（SPEC §6.5.4）：source_id 非空。
func ValidateSourcesRemove(in *protocol.SourceIDParams) error {
	if in == nil || in.SourceID == "" {
		return protocol.BadRequest("source_id", "缺少 source_id")
	}
	return nil
}

// sourcesCheckURL 检查 origin.url 的白名单 scheme（SPEC §4.2 M-28）：https、http、lark、feishu。
func sourcesCheckURL(field, raw string) error {
	if raw == "" {
		return protocol.BadRequest(field, "url 缺少 scheme")
	}
	if strings.IndexFunc(raw, sourcesUnsafeRune) >= 0 {
		return protocol.BadRequest(field, "url 含有控制字符")
	}
	if strings.TrimSpace(raw) != raw {
		return protocol.BadRequest(field, "url 不能有首尾空白")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return protocol.BadRequest(field, "url 不合法")
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "http":
		if u.Host == "" {
			return protocol.BadRequest(field, "url 不合法")
		}
	case "lark", "feishu":
	default:
		return protocol.BadRequest(field, "url 只接受 https、http、lark、feishu")
	}
	return nil
}

func sourcesNonNilString(s *string) *string {
	if s == nil {
		empty := ""
		return &empty
	}
	return s
}

// ---- items.push（SPEC §6.5.3、§9.3） ----

// Push 实现 items.push（SPEC §6.5.3、§9.3、§5.3 T1、T1b、T25）：以 trust=third_party 建事项，按
// (source_id, ref) 去重；暂停期间返回 SOURCE_PAUSED；assign 必须是已批准的智能体。标题、摘要按 §4.2 正规化与截断。
func (s *sources) Push(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ItemsPushParams) (*protocol.ItemsPushResult, error) {
	if p.Role != protocol.RoleSource || p.Client == nil || p.ClientID() == "" {
		return nil, errForbidden()
	}
	if err := ValidateSourcesPush(in); err != nil {
		return nil, err
	}
	src, err := s.cliSource(tx, p)
	if err != nil {
		return nil, err
	}
	switch src.Status {
	case protocol.SourcePaused:
		return nil, protocol.NewError(protocol.CodeSourcePaused, "")
	case protocol.SourceRemoved:
		return nil, errNotFound()
	}
	if ex, err := tx.ItemByRef(src.ID, in.Ref); err == nil {
		return &protocol.ItemsPushResult{ItemID: protocol.FormatItemID(ex.Seq), Deduplicated: true}, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	assignee, err := s.resolveAssignee(tx, in.Assign)
	if err != nil {
		return nil, err
	}
	kind := protocol.Kind(in.Kind)
	now := s.c.Clock.Now()
	label := sourcesText(src.DisplayName)
	if in.ChannelLabel != nil {
		if l := NormalizeText(sourcesText(*in.ChannelLabel), true); l != "" {
			label = l
		}
	}
	origin := protocol.Origin{SourceID: &src.ID, SourceType: protocol.SourceTypeCLI, ChannelLabel: label,
		SenderLabel: sourcesCleanLabel(in.SenderLabel), URL: in.URL, Ref: &protocol.OriginRef{Key: &in.Ref},
		Trust: protocol.TrustThirdParty, ContentTrust: protocol.ContentTrustThirdParty, ReceivedAt: protocol.NewTime(now)}
	item, err := s.c.Transitions.CreateFromSource(ctx, tx, NewSourceItem{Kind: kind, Title: sourcesText(in.Title), Summary: sourcesText(*sourcesNonNilString(in.Summary)),
		Origin: origin, RefKey: in.Ref, AssigneeID: assignee, WaitOnLabel: sourcesCleanLabel(in.WaitOnLabel), Reason: "cli_push", Actor: p.Actor()})
	if err != nil {
		return nil, err
	}
	src.LastEventAt = &now
	if err := tx.UpsertSource(src); err != nil {
		return nil, err
	}
	return &protocol.ItemsPushResult{ItemID: protocol.FormatItemID(item.Seq)}, nil
}

// cliSource 返回命令行来源行；行不存在时按已批准的来源客户端补建（§4.1.9、§9.3）。
func (s *sources) cliSource(tx store.WriteTx, p Principal) (*store.Source, error) {
	cl, err := tx.Client(p.ClientID())
	if errors.Is(err, store.ErrNotFound) {
		return nil, protocol.NewError(protocol.CodeUnauthenticated, "")
	}
	if err != nil {
		return nil, err
	}
	if cl.State != protocol.ClientApproved || cl.Kind != protocol.ClientSource || cl.CredentialGen != p.Client.CredentialGen || cl.TokenHash != p.Client.TokenHash {
		return nil, protocol.NewError(protocol.CodeUnauthenticated, "")
	}
	id := protocol.SourceIDCLIPrefix + cl.ID
	src, err := tx.Source(id)
	if err == nil {
		return src, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	name := sourcesText(cl.DisplayName)
	if name == "" {
		name = sourcesText(cl.Name)
	}
	src = &store.Source{ID: id, Type: protocol.SourceTypeCLI, DisplayName: name, Letter: sourcesText(cl.Letter),
		Status: protocol.SourceOK, StatusSince: s.c.Clock.Now(), Config: protocol.Object{}}
	if err := tx.UpsertSource(src); err != nil {
		return nil, err
	}
	return src, nil
}

// resolveAssignee 把 items.push 的 assign（智能体名字，也接受 client_id）解析成已批准智能体的 client_id（§6.5.3）。
func (s *sources) resolveAssignee(tx store.ReadTx, assign *string) (*string, error) {
	if assign == nil {
		return nil, nil
	}
	key := NormalizeText(*assign, false)
	if key == "" {
		return nil, errNotEligible()
	}
	if cl, err := tx.ClientByName(key); err == nil && sourcesApprovedAgent(cl) {
		return &cl.ID, nil
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if cl, err := tx.Client(key); err == nil && sourcesApprovedAgent(cl) {
		return &cl.ID, nil
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return nil, errNotEligible()
}

func sourcesApprovedAgent(cl *store.Client) bool {
	return cl != nil && cl.Kind == protocol.ClientAgent && cl.State == protocol.ClientApproved
}

// sourcesCleanLabel 正规化来源标签（§4.2 第 2、3 步），空串时为 nil。
func sourcesCleanLabel(v *string) *string {
	if v == nil {
		return nil
	}
	n := NormalizeText(sourcesText(*v), true)
	if n == "" {
		return nil
	}
	return &n
}

// ---- sources.report（SPEC §6.5.3） ----

// Report 实现 sources.report（SPEC §6.5.3、§9.6）：auth_failed 产生 SOURCE_AUTH 提醒，error 产生
// SOURCE_ERROR 提醒，ok 解决提醒。
func (s *sources) Report(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.SourcesReportParams) error {
	if p.Role != protocol.RoleSource || p.Client == nil || p.ClientID() == "" {
		return errForbidden()
	}
	if err := ValidateSourcesReport(in); err != nil {
		return err
	}
	var status protocol.SourceStatus
	switch in.Status {
	case protocol.ReportStatusOK:
		status = protocol.SourceOK
	case protocol.ReportStatusAuthFailed:
		status = protocol.SourceAuthFailed
	case protocol.ReportStatusError:
		status = protocol.SourceError
	}
	msg := ""
	if in.Message != nil {
		msg = *in.Message
	}
	src, err := s.cliSource(tx, p)
	if err != nil {
		return err
	}
	if src.Status == protocol.SourceRemoved {
		return errNotFound()
	}
	if src.Status == protocol.SourcePaused {
		return nil
	}
	return s.applyStatus(ctx, tx, src, status, msg)
}

// ---- sources.pause / sources.remove（SPEC §6.5.4、§9.3） ----

// Pause 实现 sources.pause（SPEC §6.5.4、§9.3）：只用于命令行来源；暂停时状态为 paused，恢复时回到 ok，
// 两种转换都按 §9.6 解决未解决的来源提醒。
func (s *sources) Pause(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.SourcesPauseParams) error {
	if p.Role != protocol.RoleUI {
		return errForbidden()
	}
	if err := ValidateSourcesPause(in); err != nil {
		return err
	}
	src, err := tx.Source(in.SourceID)
	if errors.Is(err, store.ErrNotFound) {
		return errNotFound()
	}
	if err != nil {
		return err
	}
	if err := s.requireCLISource(src); err != nil {
		return err
	}
	if src.Status == protocol.SourceRemoved {
		return errNotFound()
	}
	status := protocol.SourceOK
	if *in.Paused {
		status = protocol.SourcePaused
	}
	return s.applyStatus(ctx, tx, src, status, "")
}

// Remove 实现 sources.remove（SPEC §6.5.4、§9.3、§4.1.9）：移除来源即移除对应的客户端（T23 的事项与客户端
// 记录由 Clients.Remove 完成），删除含它的路由，已有事项保持不变，相关提醒自动解决。
func (s *sources) Remove(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.SourceIDParams) error {
	if p.Role != protocol.RoleUI {
		return errForbidden()
	}
	if err := ValidateSourcesRemove(in); err != nil {
		return err
	}
	src, err := tx.Source(in.SourceID)
	if errors.Is(err, store.ErrNotFound) {
		return errNotFound()
	}
	if err != nil {
		return err
	}
	if err := s.requireCLISource(src); err != nil {
		return err
	}
	clientID, ok := strings.CutPrefix(src.ID, protocol.SourceIDCLIPrefix)
	if !ok || clientID == "" {
		return protocol.BadRequest("source_id", "来源 ID 不合法")
	}
	if cl, err := tx.Client(clientID); err == nil {
		if cl.State == protocol.ClientApproved {
			return s.c.Clients.Remove(ctx, tx, p, clientID)
		}
		if cl.State != protocol.ClientRemoved {
			if err := s.c.Clients.Remove(ctx, tx, p, clientID); err != nil {
				return err
			}
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if err := tx.RemoveRoutesOf(src.ID, ""); err != nil {
		return err
	}
	return s.applyStatus(ctx, tx, src, protocol.SourceRemoved, "")
}

// requireCLISource 要求来源是命令行来源（sources.pause、sources.remove 只用于它，§6.5.4）。
func (s *sources) requireCLISource(src *store.Source) error {
	if src.Type != protocol.SourceTypeCLI {
		return protocol.BadRequest("source_id", "只有命令行来源支持暂停或移除")
	}
	return nil
}

// ---- SetStatus（SPEC §9.6、AM-008 P03-7） ----

// SetStatus 更新来源状态，并按 §9.6 产生或解决 SOURCE_AUTH、SOURCE_ERROR 提醒与 blocked 通知意图。
// 飞书适配器也调用它（§9.4.3）。status_since 只在状态变化时更新。
func (s *sources) SetStatus(ctx context.Context, tx store.WriteTx, sourceID string, status protocol.SourceStatus, message string) error {
	if sourceID == "" {
		return protocol.BadRequest("source_id", "缺少 source_id")
	}
	switch status {
	case protocol.SourceOK, protocol.SourcePaused, protocol.SourceDisconnected, protocol.SourceAuthFailed, protocol.SourceSecretUnavailable, protocol.SourceError, protocol.SourceUnconfigured, protocol.SourceRemoved:
	default:
		return protocol.BadRequest("status", "未知来源状态")
	}
	src, err := tx.Source(sourceID)
	if errors.Is(err, store.ErrNotFound) {
		return errNotFound()
	}
	if err != nil {
		return err
	}
	if src.Status == protocol.SourceRemoved && status != protocol.SourceRemoved {
		return errNotFound()
	}
	return s.applyStatus(ctx, tx, src, status, message)
}

// applyStatus 写入来源状态与状态消息，并同步提醒（T21、T22）。
func (s *sources) applyStatus(ctx context.Context, tx store.WriteTx, src *store.Source, status protocol.SourceStatus, message string) error {
	now := s.c.Clock.Now()
	msg := TruncateRunes(NormalizeText(sourcesText(message), false), MaxStatusMessage)
	changed := src.Status != status
	if src.Status == status && src.StatusMessage == msg {
		return nil
	}
	src.Status, src.StatusMessage = status, msg
	if changed || src.StatusSince.IsZero() {
		src.StatusSince = now
	}
	if err := tx.UpsertSource(src); err != nil {
		return err
	}
	return s.syncAlerts(ctx, tx, src)
}

// syncAlerts 按 §9.6 产生或解决来源提醒，并登记 blocked 通知意图（AM-008 P03-7）。
// 进入 auth_failed 产生 SOURCE_AUTH；进入 error、secret_unavailable 产生 SOURCE_ERROR；
// 回到 ok，或变为 paused、unconfigured、removed 时解决两者（T22）。其余状态不动提醒。
func (s *sources) syncAlerts(ctx context.Context, tx store.WriteTx, src *store.Source) error {
	name := sourcesText(src.DisplayName)
	if name == "" {
		name = src.ID
	}
	switch src.Status {
	case protocol.SourceAuthFailed:
		it, err := s.c.Transitions.RaiseAlert(ctx, tx, AlertSpec{Code: protocol.AlertSourceAuth, SubjectID: src.ID,
			Title: name + sourcesAuthAlertSuffix, Message: s.authAlertMeta(src)})
		if err != nil {
			return err
		}
		return s.blockedIntent(ctx, tx, it, src, name)
	case protocol.SourceError, protocol.SourceSecretUnavailable:
		it, err := s.c.Transitions.RaiseAlert(ctx, tx, AlertSpec{Code: protocol.AlertSourceError, SubjectID: src.ID,
			Title: name + sourcesErrorSuffix, Message: src.StatusMessage})
		if err != nil {
			return err
		}
		return s.blockedIntent(ctx, tx, it, src, name)
	case protocol.SourceOK, protocol.SourcePaused, protocol.SourceUnconfigured, protocol.SourceRemoved:
		for _, code := range []protocol.AlertCode{protocol.AlertSourceAuth, protocol.AlertSourceError} {
			if err := s.c.Transitions.ResolveAlert(ctx, tx, code, src.ID, ""); err != nil {
				return err
			}
		}
		intents, err := tx.ListNotifyIntents(store.NotifyQuery{States: []store.IntentState{store.IntentPending, store.IntentHeldDND, store.IntentHeldDigest}})
		if err != nil {
			return err
		}
		for _, intent := range intents {
			if intent.Category == protocol.NotifyBlocked && strings.HasPrefix(intent.CollapseKey, "source:"+src.ID+":") {
				intent.State = store.IntentDropped
				if err := tx.UpdateNotifyIntent(intent); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// authAlertMeta 返回 SOURCE_AUTH 提醒的正文（§9.6 的 meta 列）。
func (s *sources) authAlertMeta(src *store.Source) string {
	if src.Type == protocol.SourceTypeCLI {
		return sourcesAuthCLIMeta
	}
	return sourcesAuthConnMeta
}

// blockedIntent 登记来源进入异常时的 blocked 通知意图（§12.2、AM-008 P03-7）：
// collapse_key 为 source:<id>:<进入该状态的时间>，同一异常只通知一次。
func (s *sources) blockedIntent(ctx context.Context, tx store.WriteTx, item *store.Item, src *store.Source, name string) error {
	if s.c.Notifier == nil {
		return nil
	}
	var seq *int64
	if item != nil {
		v := item.Seq
		seq = &v
	}
	return s.c.Notifier.Intent(ctx, tx, Intent{Category: protocol.NotifyBlocked, ItemSeq: seq,
		CollapseKey: "source:" + src.ID + ":" + protocol.NewTime(src.StatusSince).String(),
		Title:       name + sourcesBlockedTitle, Body: src.StatusMessage})
}

// ---- EnsureBuiltin（SPEC §4.1.9） ----

// EnsureBuiltin 确保 src_manual、src_feishu 两行存在（启动时调用，SPEC §4.1.9）。已存在的行保持原样；
// src_feishu 在没有凭据时是 unconfigured，由飞书适配器（P16）改成实际状态。
func (s *sources) EnsureBuiltin(ctx context.Context, tx store.WriteTx) error {
	now := s.c.Clock.Now()
	for _, b := range []*store.Source{
		{ID: protocol.SourceIDManual, Type: protocol.SourceTypeManual, DisplayName: sourcesManualName,
			Letter: sourcesManualLet, Status: protocol.SourceOK},
		{ID: protocol.SourceIDFeishu, Type: protocol.SourceTypeFeishu, DisplayName: sourcesFeishuName,
			Letter: sourcesFeishuLet, Status: protocol.SourceUnconfigured},
		{ID: protocol.SourceIDFolo, Type: protocol.SourceTypeFolo, DisplayName: sourcesFoloName,
			Letter: sourcesFoloLet, Status: protocol.SourceUnconfigured},
	} {
		ex, err := tx.Source(b.ID)
		if err == nil && ex != nil {
			continue
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		b.StatusSince = now
		b.Config = protocol.Object{}
		if err := tx.UpsertSource(b); err != nil {
			return err
		}
	}
	return nil
}
