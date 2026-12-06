package notify

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// 常量（SPEC §12.4）。
const (
	AckTimeout       = 60 * time.Second // pushed 之后 60 秒没有 ack，下次 App 连上时重新判断
	IntentRetention  = 7 * 24 * time.Hour
	IntentMaxRecords = 1000
	DigestMaxTitles  = 3
)

// Pusher 把一条通知推给最近建立的 UI 订阅（§6.6 notify 事件只推给最新订阅者）。由 rpc 的订阅（P13）实现。
// 返回 false 表示当前没有 UI 订阅，意图保持 pending。
type Pusher interface {
	PushNotify(n protocol.Notify, seq int64) bool
}

// ResearchPusher 是按研究意图路由的扩展（AM-041）。research=true 时只投给最近声明 research 的 UI 订阅；
// 没有合格目标时返回 false，意图不得被标记为 pushed。
type ResearchPusher interface {
	PushNotifyFor(n protocol.Notify, seq int64, research bool) bool
}

// SummaryTargeter 报告普通通知与研究通知当前是否指向同一个 UI 订阅。
// 用于在生成汇总时就合并两类意图，而不是在投递时再拆成两条（AM-041）。
type SummaryTargeter interface {
	SameTarget() bool
}

// Policy 是通知策略。实现 core.Notifier 与 core.CommitListener。
type Policy struct {
	core *core.Core

	mu     sync.Mutex // 保护 pusher、log
	pusher Pusher
	log    *slog.Logger

	// 推送队列（§18.10 after commit）：OnCommit 只入队，Run 的消费方另起事务标记 pushed。
	qmu   sync.Mutex
	queue []pushBatch
	wake  chan struct{}

	// deliverMu 串行化“读 pending → 推送 → 标记 pushed”与 OnUIConnect 的重判，避免同一意图既单独推送又进汇总。
	// 加锁顺序：deliverMu → 写入通道；写入通道内（Intent、Tick、Ack、OnCommit）不取 deliverMu。
	deliverMu sync.Mutex
}

// New 构造策略（SPEC §12、§18.10）。pusher 可以稍后用 SetPusher 设置（订阅模块在 rpc 里创建）。
// 推送队列的消费方由 Run 运行。
func New(c *core.Core) *Policy { return &Policy{core: c, wake: make(chan struct{}, 1)} }

// SetPusher 设置推送目标（§6.6 notify 只推给最近建立的 UI 订阅）。
func (p *Policy) SetPusher(pu Pusher) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pusher = pu
}

// Intent 实现 core.Notifier（§18.10 前半）：按类别开关与免打扰、摘要决定初始状态，insert or ignore。
func (p *Policy) Intent(ctx context.Context, tx store.WriteTx, in core.Intent) error {
	return p.intent(ctx, tx, in)
}

// OnCommit 实现 core.CommitListener：将待推送工作交给策略队列；消费方另起事务标记 pushed，不能在写入通道回调中再调用 Write（§18.10）。
func (p *Policy) OnCommit(c store.Commit) { p.enqueue(c) }

// Ack 实现 notify.ack：意图状态改为 acked（§12.4）。
func (p *Policy) Ack(ctx context.Context, tx store.WriteTx, ids []string) error {
	return p.ack(ctx, tx, ids, true)
}

// OnUIConnect 在 UI 订阅建立后调用：汇总离开期间的 pending/超时 pushed 意图（§12.4）。
func (p *Policy) OnUIConnect(ctx context.Context) error {
	return p.ActivateUI(ctx, nil)
}

// Tick 由计时器每个周期调用：免打扰结束汇总、合并摘要到点（§12.3、§18.7）。
func (p *Policy) Tick(ctx context.Context, tx store.WriteTx, now time.Time) error {
	return p.tick(ctx, tx, now)
}

// SettingKeyFor 返回类别对应的开关键（§12.2）；approval 与 summary 没有开关，返回空串。
func SettingKeyFor(category protocol.NotifyCategory) string {
	switch category {
	case protocol.NotifyReview:
		return protocol.SettingNotifyReview
	case protocol.NotifyInput:
		return protocol.SettingNotifyInput
	case protocol.NotifyBlocked:
		return protocol.SettingNotifyFail
	case protocol.NotifyWaitReply:
		return protocol.SettingNotifyReply
	case protocol.NotifySnoozeDue:
		return protocol.SettingNotifySnooze
	case protocol.NotifyRemind24:
		return protocol.SettingNotifyRemind24
	default:
		return ""
	}
}

var (
	_ core.Notifier       = (*Policy)(nil)
	_ core.CommitListener = (*Policy)(nil)
)
