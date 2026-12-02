package feishu

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/sources"
	"github.com/csh0101/loopback/server/internal/store"
)

type feishuRecoveryChat struct {
	*store.FeishuChat
	gap     time.Time
	threads []string
}

func (a *Adapter) feishuBackfill(ctx context.Context, s *feishuSession, upper time.Time, bot string) (int, bool, error) {
	limit, hours := a.opts.Core.Config.FeishuBackfillMaxPerChat, a.opts.Core.Config.FeishuBackfillMaxHours
	if limit <= 0 || hours <= 0 {
		return 0, false, nil
	}
	var chats []feishuRecoveryChat
	var includeReplies bool
	err := a.opts.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		settings, err := tx.Settings()
		if err != nil {
			return err
		}
		// 与 feishuRules 同一口径：未写入数据库的键取默认值，否则补齐与实时的可见性规则会分叉。
		defaults := config.DefaultSettings()
		for key, value := range settings {
			defaults[key] = value
		}
		includeReplies, _ = defaults[protocol.SettingFeishuListenThread].(bool)
		rows, err := tx.ListFeishuChats()
		if err != nil {
			return err
		}
		for _, row := range rows {
			gap, err := feishuReadGap(tx, row.ChatID)
			if err != nil {
				return err
			}
			chat := feishuRecoveryChat{FeishuChat: row, gap: gap}
			if includeReplies {
				chat.threads, err = feishuReadThreads(tx, row.ChatID)
				if err != nil {
					return err
				}
			}
			chats = append(chats, chat)
		}
		return nil
	})
	if err != nil {
		return 0, false, err
	}
	count, truncated := 0, false
	cutoff := upper.Add(-time.Duration(hours) * time.Hour)
	for _, chat := range chats {
		if chat.WatermarkTime == nil || chat.WatermarkTime.After(upper) {
			continue
		}
		lower := *chat.WatermarkTime
		if !chat.gap.IsZero() && !chat.gap.After(lower) {
			lower = chat.gap
			chat.WatermarkTime = nil
		}
		if lower.Before(cutoff) {
			lower = cutoff
			truncated = true
		}
		events, clipped, err := s.feishuRecoverChat(ctx, chat, lower, upper, limit, includeReplies)
		missing := err != nil
		if missing {
			if !feishuChatDenied(err) {
				return count, truncated, err
			}
			// Keep the recovery floor separate from live progress. In particular,
			// a later live event must not erase this unavailable range.
			_, err = a.opts.Core.Write(ctx, func(tx store.WriteTx) error {
				if err := feishuSaveGap(tx, chat.ChatID, lower); err != nil {
					return err
				}
				return tx.AppendEventLog(upper, "飞书有群聊历史暂时无法读取")
			})
			if err != nil {
				return count, truncated, err
			}
		}
		truncated = truncated || clipped
		for _, event := range events {
			if err = a.feishuInbound(ctx, s, event, bot); err != nil {
				return count, truncated, err
			}
			count++
		}
		if !chat.gap.IsZero() && !missing {
			if _, err = a.opts.Core.Write(ctx, func(tx store.WriteTx) error { return tx.SetMeta(feishuGapKey(chat.ChatID), "") }); err != nil {
				return count, truncated, err
			}
		}
	}
	return count, truncated, nil
}

// feishuChatDenied 判断历史接口（GET /im/v1/messages）是否因机器人对该群没有权限而被拒：230002（机器人不在群内）、
// 230073（话题对操作者不可见）、231203（群类型不支持，如保密模式），以及 230027（官方描述 Lack of necessary
// permissions「无权进行本次操作」，HTTP 400；AM-038 真机实测是应用没有「获取群组中所有消息」权限）。这类失败只记 gap
// 与活动记录，不断开长连接。鉴权类错误（feishuTokenDenied：token 类错误码与 HTTP 401）、限流（99991400 / HTTP 429）、
// 参数错误（230001）、未启用机器人（230006）、网络与无效响应都不算，仍按补齐失败处理。
func feishuChatDenied(err error) bool {
	var denied *feishuAPIError
	if !errors.As(err, &denied) || feishuTokenDenied(denied) {
		return false
	}
	switch denied.code {
	case 230002, 230073, 231203, 230027:
		return true
	default:
		return false
	}
}

func (s *feishuSession) feishuRecoverChat(ctx context.Context, chat feishuRecoveryChat, lower, upper time.Time, limit int, includeReplies bool) ([]feishuEvent, bool, error) {
	threads := map[string]bool{}
	var discover func(string)
	if includeReplies {
		for _, id := range chat.threads {
			threads[id] = true
		}
		discover = func(id string) {
			if id != "" {
				threads[id] = true
			}
		}
	}
	events, clipped, err := s.feishuHistory(ctx, chat.FeishuChat, "chat", chat.ChatID, lower, upper, limit, discover)
	if err != nil || !includeReplies {
		return events, clipped, err
	}
	ids := make([]string, 0, len(threads))
	for id := range threads {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var unavailable error
	for _, id := range ids {
		replies, limited, err := s.feishuHistory(ctx, chat.FeishuChat, "thread", id, lower, upper, limit, nil)
		if err != nil {
			if !feishuChatDenied(err) {
				return nil, false, err
			}
			unavailable = err
			continue
		}
		byID := make(map[string]feishuEvent, len(events)+len(replies))
		for _, event := range events {
			byID[event.RefKey] = event
		}
		for _, event := range replies {
			byID[event.RefKey] = event
		}
		events = events[:0]
		for _, event := range byID {
			events = append(events, event)
		}
		var trimmed bool
		events, trimmed = feishuSortAndLimit(events, limit)
		clipped = clipped || limited || trimmed
	}
	return events, clipped, unavailable
}

// Fetch newest first so the limit retains the newest messages, then apply
// in ascending (create_time, message_id) order. Thread containers accept
// no time parameters, so filter their descending stream locally.
func (s *feishuSession) feishuHistory(ctx context.Context, chat *store.FeishuChat, kind, id string, lower, upper time.Time, limit int, discover func(string)) ([]feishuEvent, bool, error) {
	query := url.Values{"container_id_type": {kind}, "container_id": {id}, "sort_type": {"ByCreateTimeDesc"}, "page_size": {"50"}}
	if kind == "chat" {
		query.Set("start_time", strconv.FormatInt(lower.Unix(), 10))
		query.Set("end_time", strconv.FormatInt(upper.Unix()+1, 10))
	}
	seenIDs := make(map[string]bool)
	seenPages := make(map[string]bool)
	var events []feishuEvent
	clipped, finished := false, false
	for {
		var page feishuMessagePage
		if err := s.feishuDo(ctx, http.MethodGet, "/open-apis/im/v1/messages?"+query.Encode(), nil, &page); err != nil {
			return nil, false, err
		}
		for _, m := range page.Data.Items {
			if m == nil {
				continue
			}
			event := feishuHistoryMessage(m, sources.ChatGroup)
			if event.RefKey == "" || event.At.IsZero() {
				continue
			}
			if event.At.Before(lower) {
				finished = true
				break
			}
			if discover != nil && event.At.Before(upper) {
				discover(event.threadID)
			}
			if !event.At.Before(upper) || !feishuAfter(event.At, event.RefKey, chat.WatermarkTime, chat.WatermarkMessageID) || seenIDs[event.RefKey] {
				continue
			}
			if len(events) >= limit && event.At.Before(events[limit-1].At) {
				clipped = true
				if discover != nil {
					continue
				}
				finished = true
				break
			}
			seenIDs[event.RefKey] = true
			event.ChatID = chat.ChatID
			if kind == "thread" {
				event.threadID = id
			}
			if chat.LabelRefreshedAt != nil && upper.Sub(*chat.LabelRefreshedAt) < ChatLabelRefresh {
				event.ChatLabel = chat.Label
			}
			events = append(events, event)
		}
		if finished || !page.Data.More {
			break
		}
		token := page.Data.PageToken
		if token == "" || seenPages[token] {
			return nil, false, feishuInvalidResponse
		}
		seenPages[token] = true
		query.Set("page_token", token)
	}
	events, trimmed := feishuSortAndLimit(events, limit)
	return events, clipped || trimmed, nil
}

func feishuSortAndLimit(events []feishuEvent, limit int) ([]feishuEvent, bool) {
	slices.SortFunc(events, func(a, b feishuEvent) int {
		if n := a.At.Compare(b.At); n != 0 {
			return n
		}
		return cmp.Compare(a.RefKey, b.RefKey)
	})
	if len(events) > limit {
		return events[len(events)-limit:], true
	}
	return events, false
}
