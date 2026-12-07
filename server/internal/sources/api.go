package sources

import (
	"context"
	"errors"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
)

// Trigger 是消息触发方式（SPEC §9.1）。
type Trigger string

// Trigger 取值（SPEC §9.1）。
const (
	TriggerMessage  Trigger = "message"
	TriggerReaction Trigger = "reaction"
)

// ChatType 是会话类型（SPEC §9.1）。
type ChatType string

// ChatType 取值（SPEC §9.1）。
const (
	ChatGroup ChatType = "group"
	ChatP2P   ChatType = "p2p"
)

// SenderType 是原消息作者类型（SPEC §9.1）。
type SenderType string

// SenderType 取值（SPEC §9.1）。
const (
	SenderUser SenderType = "user"
	SenderBot  SenderType = "bot"
)

// InboundMessage 是规范化后的来源事件（SPEC §9.1 表格）。Text 只在内存里使用，MUST NOT 落盘或进日志（I-7）。
type InboundMessage struct {
	SourceID           string
	RefKey             string // 去重键，例如飞书 message_id（表情事件用原消息的 message_id）
	ChatID             string
	ChatLabel          string
	ChatType           ChatType
	MessageSenderID    string
	MessageSenderLabel string
	SenderType         SenderType
	EventActorID       string // 表情事件里是加表情的人；普通消息里等于作者
	MentionsOwner      bool
	IsThreadReply      bool
	RootID             string
	TextFirstLine      string
	Text               string
	URL                string
	At                 time.Time // 原消息 create_time
	Trigger            Trigger
	EmojiType          string // Trigger=reaction 时
}

// Status 是适配器健康状态（SPEC §9.1 Status()、§4.1.9）。
type Status = protocol.CandidateStatus

// RawFavorite 是 CandidateSource 返回的未规范化收藏字段（AM-041）。
// 类型合同放在 protocol 以保持 core 与来源适配器的分层；这里保留原名称。
type RawFavorite = protocol.RawFavorite

// FetchResult 是一页原始收藏。
type FetchResult = protocol.FetchResult

// CandidateSource 是按游标拉取收藏的新接缝（AM-041）。
type CandidateSource = protocol.CandidateSource

// Adapter 是来源适配器契约（SPEC §9.1）。
type Adapter interface {
	Start(ctx context.Context) error
	Stop() error
	Status() Status
}

// ReplyResult 是回复结果（SPEC §9.1 Reply、§9.7）。
type ReplyResult struct {
	ProviderMessageID string
}

// 回复错误（SPEC §9.7、§18.11）：ErrDefinite 表示对方明确拒绝（→ failed / SEND_FAILED），
// 其余错误（超时、断线）按结果未知处理（→ unknown / SEND_OUTCOME_UNKNOWN）。
var (
	ErrDefinite                   = errors.New("sources: definite send failure")
	ErrUnavailable                = errors.New("sources: adapter not connected")
	ErrCandidateAuthFailed        = protocol.ErrCandidateAuthFailed
	ErrCandidateSecretUnavailable = protocol.ErrCandidateSecretUnavailable
	ErrCandidateInvalidResponse   = protocol.ErrCandidateInvalidResponse
)

// ReplyError 携带对方的错误码（SEND_FAILED 的 details.provider_code）。Unwrap 为 ErrDefinite。
type ReplyError struct {
	ProviderCode int
	Message      string
}

// Error 实现 error。
func (e *ReplyError) Error() string { return e.Message }

// Unwrap 使 errors.Is(err, ErrDefinite) 成立。
func (e *ReplyError) Unwrap() error { return ErrDefinite }

// Replier 是可选的回复能力（SPEC §9.1）：v1 只有飞书实现。idempotencyKey 等于 Outbound.id（request_id）。
type Replier interface {
	Reply(ctx context.Context, ref protocol.OriginRef, text, idempotencyKey string) (ReplyResult, error)
}
