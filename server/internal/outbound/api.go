package outbound

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/sources"
	"github.com/csh0101/loopback/server/internal/store"
)

// KindFeishuReply 是 v1 唯一的 Outbound.kind（§4.1.11）。
const KindFeishuReply = "feishu_reply"

// Service 是回复来源的两阶段发送器。
type Service struct {
	core    *core.Core
	replier sources.Replier
}

// New 构造发送器。replier 为 nil 表示飞书未配置（SOURCE_UNAVAILABLE）。
func New(c *core.Core, replier sources.Replier) *Service { return &Service{core: c, replier: replier} }

// Reply 实现 items.reply_source（§18.11）：短事务写 pending 记录（id=request_id，只存正文哈希）→
// 事务外调用 Replier → 短事务改为 sent/failed/unknown，sent 时追加 item.reply_sent。
// 返回 SEND_FAILED、SEND_OUTCOME_UNKNOWN、SOURCE_UNAVAILABLE；不自动重发。
func (s *Service) Reply(ctx context.Context, p core.Principal, requestID string, in *protocol.ItemsReplySourceParams) (*protocol.ItemsReplySourceResult, error) {
	if p.Role != protocol.RoleUI {
		return nil, protocol.NewError(protocol.CodeForbidden, "仅用户可回复来源")
	}
	if requestID == "" || utf8.RuneCountInString(requestID) > 64 {
		return nil, protocol.BadRequest("request_id", "请求 ID 长度须为 1 至 64 个字符")
	}
	seq, err := protocol.ParseItemID(in.ItemID)
	if err != nil {
		return nil, protocol.BadRequest("item_id", "事项 ID 无效")
	}
	if strings.TrimSpace(in.Text) == "" || utf8.RuneCountInString(in.Text) > 2000 {
		return nil, protocol.BadRequest("text", "回复长度须为 1 至 2000 个字符")
	}
	digest := sha256.Sum256([]byte(in.Text))
	fingerprint := hex.EncodeToString(digest[:])
	var record *store.Outbound
	var ref protocol.OriginRef
	send := false
	commit, err := s.core.Write(ctx, func(tx store.WriteTx) error {
		existing, e := tx.Outbound(requestID)
		if e == nil {
			if existing.ItemSeq != seq || existing.TextSHA256 != fingerprint {
				return protocol.BadRequest("request_id", "请求 ID 已用于其他回复")
			}
			record = existing
			return nil
		}
		if !errors.Is(e, store.ErrNotFound) {
			return e
		}
		item, e := tx.Item(seq)
		if errors.Is(e, store.ErrNotFound) {
			return protocol.NewError(protocol.CodeNotFound, "")
		}
		if e != nil {
			return e
		}
		if item.Origin.SourceType != protocol.SourceTypeFeishu || item.Origin.Ref == nil || item.Origin.Ref.MessageID == nil || *item.Origin.Ref.MessageID == "" {
			return protocol.BadRequest("item_id", "事项没有可回复的飞书消息")
		}
		if s.replier == nil {
			return p16Unavailable()
		}
		if adapter, ok := s.replier.(sources.Adapter); ok && adapter.Status().Status != protocol.SourceOK {
			return p16Unavailable()
		}
		ref = *item.Origin.Ref
		now := s.core.Clock.Now()
		record = &store.Outbound{ID: requestID, ItemSeq: seq, Kind: KindFeishuReply, TextSHA256: fingerprint, State: store.OutboundPending, CreatedAt: now, UpdatedAt: now}
		send = true
		return tx.InsertOutbound(record)
	})
	if err != nil {
		return nil, err
	}
	if send {
		result, replyErr := s.replier.Reply(ctx, ref, in.Text, requestID)
		finalize, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		commit, err = s.core.Write(finalize, func(tx store.WriteTx) error {
			record.UpdatedAt = s.core.Clock.Now()
			switch {
			case replyErr == nil:
				record.State = store.OutboundSent
				record.ProviderMessageID = &result.ProviderMessageID
				item, e := tx.Item(seq)
				if e == nil {
					// A reply can be shorter than the preview limit. Persisting a preview
					// would persist its entire body, in conflict with X-04.
					if e = s.core.Timeline.Append(finalize, tx, item, p.Actor(), protocol.TLItemReplySent, "你回复了来源", nil); e != nil {
						return e
					}
					tx.Changes().MarkItem(seq)
				} else if !errors.Is(e, store.ErrNotFound) {
					return e
				}
			case errors.Is(replyErr, sources.ErrUnavailable):
				record.State = store.OutboundFailed
				reason := string(protocol.CodeSourceUnavailable)
				record.Error = &reason
			case errors.Is(replyErr, sources.ErrDefinite):
				record.State = store.OutboundFailed
				var pe *sources.ReplyError
				if errors.As(replyErr, &pe) {
					code := strconv.Itoa(pe.ProviderCode)
					record.Error = &code
				}
			default:
				record.State = store.OutboundUnknown
			}
			return tx.UpdateOutbound(record)
		})
		if err != nil {
			return nil, protocol.NewError(protocol.CodeSendOutcomeUnknown, "回复结果未知")
		}
	}
	switch record.State {
	case store.OutboundSent:
		return &protocol.ItemsReplySourceResult{State: "sent", OutboundID: requestID, MutationResult: protocol.MutationResult{Cursor: commit.Cursor}}, nil
	case store.OutboundFailed:
		if record.Error != nil && *record.Error == string(protocol.CodeSourceUnavailable) {
			return nil, p16Unavailable()
		}
		e := protocol.NewError(protocol.CodeSendFailed, "飞书拒绝了回复")
		if record.Error != nil {
			if code, err := strconv.Atoi(*record.Error); err == nil {
				e.Details = protocol.Object{protocol.DetailProviderCode: code}
			}
		}
		return nil, e
	default:
		return nil, protocol.NewError(protocol.CodeSendOutcomeUnknown, "回复结果未知，请先到飞书确认")
	}
}

// MarkPendingUnknown 在服务启动时把所有 pending 记录改为 unknown（§9.7 第 4 步、§18.1 reconcile）。
func (s *Service) MarkPendingUnknown(ctx context.Context) error {
	_, err := s.core.Write(ctx, func(tx store.WriteTx) error {
		rows, e := tx.ListOutbound(store.OutboundPending)
		if e != nil {
			return e
		}
		for _, r := range rows {
			r.State = store.OutboundUnknown
			r.UpdatedAt = s.core.Clock.Now()
			if e = tx.UpdateOutbound(r); e != nil {
				return e
			}
		}
		return nil
	})
	return err
}

func p16Unavailable() error {
	return protocol.NewError(protocol.CodeSourceUnavailable, "飞书未连接，暂时无法回复")
}
