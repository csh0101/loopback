package outbound

import (
	"context"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/sources"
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
	return nil, protocol.ErrNotImplemented("outbound.Reply")
}

// MarkPendingUnknown 在服务启动时把所有 pending 记录改为 unknown（§9.7 第 4 步、§18.1 reconcile）。
func (s *Service) MarkPendingUnknown(ctx context.Context) error {
	return protocol.ErrNotImplemented("outbound.MarkPendingUnknown")
}
