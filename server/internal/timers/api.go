package timers

import (
	"context"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
)

// JumpThreshold 是墙钟与单调时钟偏差被视为时间跳变的阈值（SPEC §18.7、§16 F16）。
const JumpThreshold = 60 * time.Second

// Timers 是计时器巡检器。
type Timers struct {
	core *core.Core
}

// New 构造计时器（周期为 config 的 clock.tick_seconds）。
func New(c *core.Core) *Timers { return &Timers{core: c} }

// Run 每个 clock.tick_seconds 调用一次 Tick，直到 ctx 结束（SPEC §18.1 start timers.loop）。
func (t *Timers) Run(ctx context.Context) error { return protocol.ErrNotImplemented("timers.Run") }

// Tick 执行一次 §18.7 的巡检（测试直接调用，配合 core.FakeClock）。
func (t *Timers) Tick(ctx context.Context) error { return protocol.ErrNotImplemented("timers.Tick") }

// SnoozeUntil 按 §5.5 计算到点时间与 label（本地时区，存为 UTC）。19:50 及之后请求 tonight 返回 BAD_REQUEST。
// 签名与 core.SnoozeFunc 一致，由 cmd/loopbackd 注入 core.Deps.Snooze。
func SnoozeUntil(now time.Time, loc *time.Location, opt protocol.SnoozeOption) (*time.Time, string, error) {
	return nil, "", protocol.ErrNotImplemented("timers.SnoozeUntil")
}

// SnoozeOptionsAt 返回 now 时刻菜单里可提供的搁置选项（tonight 仅在 19:50 之前提供，§5.5）。
func SnoozeOptionsAt(now time.Time, loc *time.Location) []protocol.SnoozeOption { return nil }

// Presence 实现 core.Presence：内存中的 last_seen 与挂起的 wait、按清醒时间累计的离线时长（§4.1.8、§18.7）。
type Presence struct{}

// NewPresence 构造在线状态跟踪器。
func NewPresence(clock core.Clock, offlineAfter time.Duration) *Presence { return &Presence{} }

// Touch 实现 core.Presence。
func (p *Presence) Touch(clientID string) {}

// BeginWait 实现 core.Presence。
func (p *Presence) BeginWait(clientID string) (end func()) { return func() {} }

// Online 实现 core.Presence。
func (p *Presence) Online(clientID string) bool { return false }

var _ core.Presence = (*Presence)(nil)
var _ core.SnoozeFunc = SnoozeUntil
