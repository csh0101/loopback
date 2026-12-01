package feishu

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/sources"
	"github.com/csh0101/loopback/server/internal/store"
)

func feishuRules(tx store.ReadTx, src *store.Source) (RuleSettings, error) {
	settings, err := tx.Settings()
	if err != nil {
		return RuleSettings{}, err
	}
	defaults := config.DefaultSettings()
	for key, value := range settings {
		defaults[key] = value
	}
	flag := func(key string) bool { v, _ := defaults[key].(bool); return v }
	str := func(key string) string { v, _ := defaults[key].(string); return v }
	owner, _ := src.Config["owner_open_id"].(string)
	paused, _ := src.Config["paused"].(bool)
	configured, _ := src.Config["secret_set"].(bool)
	return RuleSettings{
		Paused: paused, Unconfigured: !configured, OwnerOpenID: owner,
		// §9.5.2 的配对分支以「存在有效配对码」为条件；内存里的码由 feishuTryPairing 处理，
		// 这里用持久化的 pairing_active 让事务内重判与 §9.5.2 一致。
		PairingActive: src.Config["pairing_active"] == true,
		RulesMention:  flag(protocol.SettingRulesMention), RulesFavorite: flag(protocol.SettingRulesFavorite), RulesQuietGroup: flag(protocol.SettingRulesQuietGroup),
		ListenGroup: flag(protocol.SettingFeishuListenGroup), ListenDM: flag(protocol.SettingFeishuListenDM), ListenAt: flag(protocol.SettingFeishuListenAt),
		ListenThread: flag(protocol.SettingFeishuListenThread), KeywordsEnabled: flag(protocol.SettingFeishuListenKeywordsOn),
		Keywords: config.SplitKeywords(str(protocol.SettingFeishuKeywords)), FavoriteEmoji: str(protocol.SettingFeishuFavoriteEmoji),
		DMFromOthers: flag(protocol.SettingFeishuDMFromOthers), IncludeBotMessages: flag(protocol.SettingFeishuIncludeBotMsgs),
	}, nil
}

func (s *feishuSession) feishuOwnMessage(m sources.InboundMessage) bool {
	if m.SenderType != sources.SenderBot || m.MessageSenderID == "" {
		return false
	}
	return m.MessageSenderID == s.botOpenID || m.MessageSenderID == s.appID
}

func (a *Adapter) feishuInbound(ctx context.Context, session *feishuSession, event feishuEvent, bot string) error {
	if event.RefKey == "" {
		return nil
	}
	if event.Trigger == "" {
		event.Trigger = sources.TriggerMessage
	}
	if event.At.IsZero() {
		if event.Trigger == sources.TriggerMessage && event.ChatType == sources.ChatGroup {
			return nil
		}
		event.At = a.opts.Core.Clock.Now()
	}
	var src *store.Source
	var rules RuleSettings
	var duplicate bool
	err := a.opts.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		var err error
		src, err = tx.Source(protocol.SourceIDFeishu)
		if err != nil {
			return err
		}
		rules, err = feishuRules(tx, src)
		if err != nil {
			return err
		}
		_, err = tx.ItemByRef(src.ID, event.RefKey)
		duplicate = err == nil
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	})
	if err != nil || rules.Paused || rules.Unconfigured || (duplicate && event.Trigger == sources.TriggerReaction) {
		return err
	}
	// Pairing is deliberately handled before performing network work. Only a
	// six-digit DM while an attempt is active can update this in-memory state.
	mentionedBySource := event.MentionsOwner
	event.MentionsOwner = mentionedBySource || slices.Contains(event.mentions, rules.OwnerOpenID)
	clearText := func(text string) string {
		text = feishuPlaceholders.ReplaceAllString(text, "")
		if bot != "" {
			text = strings.ReplaceAll(text, "@"+bot, "")
		}
		return text
	}
	event.Text = clearText(event.Text)
	event.TextFirstLine = clearText(event.TextFirstLine)
	pairingCandidate := event.ChatType == sources.ChatP2P && feishuPairingDigits.MatchString(strings.TrimSpace(event.Text))
	if pairingCandidate {
		consumed, err := a.feishuTryPairing(ctx, session, event.InboundMessage)
		if err != nil || consumed {
			return err
		}
	}
	trigger := event
	decision := Decide(trigger.InboundMessage, rules)
	ownMessage := session.feishuOwnMessage(event.InboundMessage)
	if ownMessage {
		decision = Decision{Action: ActionDrop}
	}
	fetchFailed := false
	if trigger.Trigger == sources.TriggerReaction {
		if decision.Action != ActionFetchFav || slices.Contains(feishuPairingRefs(src), trigger.RefKey) {
			return nil
		}
		original, err := session.feishuOriginal(ctx, trigger.RefKey)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			fetchFailed = true
			event.Text, event.TextFirstLine = "", FavoriteFetchFailure
		} else {
			chatType := trigger.ChatType
			if chatType == "" {
				if feishuValue(original.MessagePosition) != "" || feishuValue(original.RootId) != "" || feishuValue(original.ThreadId) != "" {
					chatType = sources.ChatGroup
				}
				if chatType == "" {
					if label := session.feishuChatName(ctx, feishuValue(original.ChatId)); label != "" {
						chatType = sources.ChatGroup
						trigger.ChatLabel = label
					}
				}
			}
			event = feishuHistoryMessage(original, chatType)
			if session.feishuOwnMessage(event.InboundMessage) {
				return nil
			}
			event.Text = clearText(event.Text)
			if chatType != sources.ChatGroup && feishuPairingDigits.MatchString(strings.TrimSpace(event.Text)) && feishuPairingWindow(src, event.At) {
				return nil
			}
			if chatType == "" {
				event.ChatID = ""
			}
			event.ChatLabel = trigger.ChatLabel
			if ref := feishuValue(original.MessageAppLink); strings.HasPrefix(ref, "https://applink.feishu.cn/") {
				event.URL = ref
			}
		}
	}
	var labelRefreshed *time.Time
	if event.ChatType == sources.ChatGroup && event.ChatID != "" {
		event.ChatLabel, labelRefreshed, err = a.feishuGroupLabel(ctx, session, event.ChatID, event.ChatLabel)
		if err != nil {
			return err
		}
	}
	if !duplicate && !fetchFailed && (decision.Action == ActionCreate || decision.Action == ActionFetchFav) && event.MessageSenderLabel == "" {
		if event.MessageSenderID == rules.OwnerOpenID {
			event.MessageSenderLabel, _ = src.Config["owner_label"].(string)
		}
		if event.MessageSenderLabel == "" {
			event.MessageSenderLabel = session.feishuSenderName(ctx, event.MessageSenderID, event.SenderType)
		}
	}
	now := a.opts.Core.Clock.Now()
	_, err = a.opts.Core.Write(ctx, func(tx store.WriteTx) error {
		src, err := tx.Source(protocol.SourceIDFeishu)
		if err != nil {
			return err
		}
		rules, err := feishuRules(tx, src)
		if err != nil {
			return err
		}
		if rules.Paused || rules.Unconfigured {
			return nil
		}
		_, err = tx.ItemByRef(src.ID, event.RefKey)
		exists := err == nil
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		// Recheck the settings and owner after any OpenAPI request.
		if trigger.mentions != nil {
			trigger.MentionsOwner = mentionedBySource || slices.Contains(trigger.mentions, rules.OwnerOpenID)
		}
		decision := Decide(trigger.InboundMessage, rules)
		if ownMessage {
			decision = Decision{Action: ActionDrop}
		}
		if !exists && (decision.Action == ActionCreate || decision.Action == ActionFetchFav) {
			if err = a.feishuCreateItem(ctx, tx, event.InboundMessage, decision, now); err != nil {
				return err
			}
			if fetchFailed {
				if err = tx.AppendEventLog(now, "未能读取收藏的飞书原消息"); err != nil {
					return err
				}
			}
		}
		if trigger.Trigger != sources.TriggerReaction && event.ChatType == sources.ChatGroup && event.ChatID != "" {
			if err = feishuAdvance(tx, event.InboundMessage, labelRefreshed, !exists && decision.Action == ActionIndexOnly); err != nil {
				return err
			}
			if event.threadID != "" {
				if err = feishuRememberThread(tx, event.ChatID, event.threadID); err != nil {
					return err
				}
			}
		} else if trigger.Trigger == sources.TriggerReaction && decision.Action == ActionFetchFav && event.ChatType == sources.ChatGroup && event.ChatID != "" {
			// A reaction can point far ahead of an interrupted history scan. Cache
			// its group label without using the original message as a history cursor.
			if err = feishuSaveGroupLabel(tx, event.InboundMessage, labelRefreshed); err != nil {
				return err
			}
		}
		if src.LastEventAt == nil || now.After(*src.LastEventAt) {
			src.LastEventAt = &now
			return tx.UpsertSource(src)
		}
		return nil
	})
	if err == nil {
		a.feishuSetLastEvent(now)
	}
	return err
}

func (a *Adapter) feishuSetLastEvent(at time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.status.LastEventAt == nil || at.After(*a.status.LastEventAt) {
		a.status.LastEventAt = &at
	}
}

func (a *Adapter) feishuCreateItem(ctx context.Context, tx store.WriteTx, m sources.InboundMessage, d Decision, now time.Time) error {
	first := m.TextFirstLine
	if first == "" {
		first = m.Text
	}
	title := core.NormalizeTruncate(first, 60, true)
	if title == "" {
		title = "飞书消息"
	}
	summary := core.NormalizeTruncate(m.Text, 280, false)
	ref := &protocol.OriginRef{MessageID: &m.RefKey}
	if m.ChatID != "" {
		ref.ChatID = &m.ChatID
	}
	if m.RootID != "" {
		ref.RootID = &m.RootID
	}
	label := m.MessageSenderLabel
	if m.ChatType == sources.ChatGroup {
		label = m.ChatLabel
	}
	if label == "" {
		label = "飞书消息"
	}
	var link *string
	if m.URL != "" && strings.HasPrefix(m.URL, "https://applink.feishu.cn/") {
		link = &m.URL
	} else if m.ChatID != "" {
		u := "https://applink.feishu.cn/client/chat/open?openChatId=" + url.QueryEscape(m.ChatID)
		link = &u
	}
	source := protocol.SourceIDFeishu
	var sender *string
	if name := core.NormalizeTruncate(m.MessageSenderLabel, 60, false); name != "" {
		sender = &name
	}
	_, err := a.opts.Core.Transitions.CreateFromSource(ctx, tx, core.NewSourceItem{
		Kind: protocol.KindTask, Title: title, Summary: summary, RefKey: m.RefKey, Reason: d.Reason, Actor: "source:" + source, CreatedTitle: "收到飞书消息",
		Origin: protocol.Origin{
			SourceID: &source, SourceType: protocol.SourceTypeFeishu, ChannelLabel: "飞书 · " + core.NormalizeTruncate(label, 60, false), SenderLabel: sender,
			URL: link, Ref: ref, Trust: d.Trust, ContentTrust: protocol.ContentTrustThirdParty, ReceivedAt: protocol.NewTime(now),
		},
	})
	return err
}

func (a *Adapter) feishuGroupLabel(ctx context.Context, s *feishuSession, id, label string) (string, *time.Time, error) {
	var chat *store.FeishuChat
	err := a.opts.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		var err error
		chat, err = tx.FeishuChat(id)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	})
	if err != nil {
		return "", nil, err
	}
	now := a.opts.Core.Clock.Now()
	if chat != nil && chat.LabelRefreshedAt != nil && now.Sub(*chat.LabelRefreshedAt) < ChatLabelRefresh {
		return chat.Label, nil, nil
	}
	if label == "" {
		label = s.feishuChatName(ctx, id)
	}
	if label == "" {
		label = DefaultChatLabel
	}
	return core.NormalizeTruncate(label, 60, false), &now, nil
}

func feishuAfter(at time.Time, id string, watermark *time.Time, watermarkID string) bool {
	return watermark == nil || at.After(*watermark) || (at.Equal(*watermark) && id > watermarkID)
}

func feishuLoadGroup(tx store.WriteTx, id string) (*store.FeishuChat, error) {
	chat, err := tx.FeishuChat(id)
	if errors.Is(err, store.ErrNotFound) {
		// A cleared group begins a fresh index. Old recovery metadata cannot
		// backfill content that the user has removed with data.clear.
		for _, key := range []string{feishuGapKey(id), feishuThreadKey(id)} {
			if value, _, e := tx.Meta(key); e != nil {
				return nil, e
			} else if value != "" {
				if e = tx.SetMeta(key, ""); e != nil {
					return nil, e
				}
			}
		}
		return &store.FeishuChat{ChatID: id, Label: DefaultChatLabel}, nil
	}
	return chat, err
}

func feishuUpdateLabel(chat *store.FeishuChat, label string, at *time.Time) bool {
	if at == nil || (chat.LabelRefreshedAt != nil && !at.After(*chat.LabelRefreshedAt)) {
		return false
	}
	chat.Label, chat.LabelRefreshedAt = label, at
	return true
}

func feishuSaveGroupLabel(tx store.WriteTx, m sources.InboundMessage, refreshed *time.Time) error {
	chat, err := feishuLoadGroup(tx, m.ChatID)
	if err != nil {
		return err
	}
	if !feishuUpdateLabel(chat, m.ChatLabel, refreshed) {
		return nil
	}
	return tx.UpsertFeishuChat(chat)
}

func feishuAdvance(tx store.WriteTx, m sources.InboundMessage, refreshed *time.Time, count bool) error {
	chat, err := feishuLoadGroup(tx, m.ChatID)
	if err != nil {
		return err
	}
	labelChanged := feishuUpdateLabel(chat, m.ChatLabel, refreshed)
	if !feishuAfter(m.At, m.RefKey, chat.WatermarkTime, chat.WatermarkMessageID) {
		if labelChanged {
			return tx.UpsertFeishuChat(chat)
		}
		return nil
	}
	chat.WatermarkTime, chat.WatermarkMessageID = &m.At, m.RefKey
	if count {
		chat.MsgCount++
	}
	return tx.UpsertFeishuChat(chat)
}
