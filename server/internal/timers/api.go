package timers

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// JumpThreshold 是墙钟与单调时钟偏差被视为时间跳变的阈值（SPEC §18.7、§16 F16）。
const JumpThreshold = 60 * time.Second

// NotifyTicker 是通知策略的周期入口（由 notify.Policy 实现）：免打扰结束汇总、合并摘要（§12.3）。
type NotifyTicker interface {
	Tick(ctx context.Context, tx store.WriteTx, now time.Time) error
}

// UploadExpirer 删除超时未 commit 的上传（由 artifacts.Service 实现，§13.3）。
type UploadExpirer interface {
	ExpireUploads(ctx context.Context, tx store.WriteTx, now time.Time) error
}

// Deps 是计时器需要的其他服务；nil 字段跳过对应步骤。
type Deps struct {
	Notify    NotifyTicker
	Artifacts UploadExpirer
	Presence  *Presence
}

// Timers 是计时器巡检器。
type Timers struct {
	core *core.Core
	deps Deps

	// mu 串行化 Tick（Run 与测试直接调用不会交错）。
	mu sync.Mutex
	// jump 是没有 Presence 时自用的时间跳变检测器（有 Presence 时用它的，保证两者对“清醒时间”的判断一致）。
	jump awakeClock
	// lastHousekeep 是上次做清理类工作（过期上传、作废成果、pending 客户端、撤销与幂等记录）的单调时钟读数。
	lastHousekeep time.Duration
	housekept     bool
	// startupRetention 表示启动时的那一次保留期清理还没完成（§13.4）。
	startupRetention bool
	// presenceSeeded 表示本进程已经完成过一次在线状态巡检（首次巡检时广播全部智能体的在线状态）。
	presenceSeeded bool

	log      *slog.Logger
	stepErrs map[string]string // 每个步骤最近一次记过日志的错误，避免每个周期重复刷日志
	rejected map[string]bool   // 已记过日志的、不允许删除的待删除路径
	// newTicker 供测试替换周期来源；nil 时用 time.NewTicker。
	newTicker func(d time.Duration) (c <-chan time.Time, stop func())
}

// New 构造计时器（周期为 config 的 clock.tick_seconds）。巡检在一个事务里通过 core.Write 提交（§18.7）。
// d.Presence 非 nil 且 c.Store 实现 store.PresenceWriter 时，顺带把它设为心跳落库的写入口（AM-006 P01-1）。
func New(c *core.Core, d Deps) *Timers { return newTimers(c, d) }

// Run 每个 clock.tick_seconds 调用一次 Tick，直到 ctx 结束（SPEC §18.1 start timers.loop）。
// 启动时先执行一次保留期清理（§13.4「服务启动时也执行一次」），再立即巡检一次。ctx 结束时返回 ctx.Err()。
func (t *Timers) Run(ctx context.Context) error { return t.run(ctx) }

// Tick 执行一次 §18.7 的巡检（测试直接调用，配合 core.FakeClock）。
func (t *Timers) Tick(ctx context.Context) error { return t.tick(ctx, false) }

// SnoozeUntil 按 §5.5 计算到点时间与 label（本地时区，存为 UTC）。19:50 及之后请求 tonight 返回 BAD_REQUEST。
// 签名与 core.SnoozeFunc 一致，由 cmd/loopbackd 注入 core.Deps.Snooze。
func SnoozeUntil(now time.Time, loc *time.Location, opt protocol.SnoozeOption) (*time.Time, string, error) {
	return snoozeUntil(now, loc, opt)
}

// SnoozeOptionsAt 返回 now 时刻菜单里可提供的搁置选项（tonight 仅在 19:50 之前提供，§5.5）。
func SnoozeOptionsAt(now time.Time, loc *time.Location) []protocol.SnoozeOption {
	return snoozeOptionsAt(now, loc)
}

// Presence 实现 core.Presence：内存中的 last_seen 与挂起的 wait、按清醒时间累计的离线时长（§4.1.8、§18.7）。
type Presence struct {
	clock        core.Clock
	offlineAfter time.Duration

	mu      sync.Mutex
	ac      awakeClock
	clients map[string]*presenceEntry
	writer  store.PresenceWriter
}

// NewPresence 构造在线状态跟踪器。
func NewPresence(clock core.Clock, offlineAfter time.Duration) *Presence {
	return newPresence(clock, offlineAfter)
}

// Touch 实现 core.Presence。
func (p *Presence) Touch(clientID string) { p.touch(clientID) }

// BeginWait 实现 core.Presence。
func (p *Presence) BeginWait(clientID string) (end func()) { return p.beginWait(clientID) }

// Online 实现 core.Presence。
func (p *Presence) Online(clientID string) bool { return p.online(clientID) }

var _ core.Presence = (*Presence)(nil)
var _ core.SnoozeFunc = SnoozeUntil
