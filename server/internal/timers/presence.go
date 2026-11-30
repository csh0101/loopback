package timers

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/store"
)

// LastSeenWriteInterval 是心跳落库的节流间隔：每个客户端每 15 秒最多写一次 last_seen_at（SPEC §6.3、AM-006 P01-1）。
const LastSeenWriteInterval = 15 * time.Second

// awakeClock 累计“清醒时间”并检测时间跳变（SPEC §18.7、§16 F16）。不加锁，由持有者负责同步。
//
// 每次观测比较墙钟与单调时钟各自前进了多少：两者之差超过 JumpThreshold 视为跳变（休眠或系统时间被改），
// 这一段不计入清醒时间；否则把单调时钟的增量计入清醒时间。
type awakeClock struct {
	inited   bool
	lastWall time.Time
	lastMono time.Duration
	total    time.Duration // 累计清醒时间
}

// delta 计算从上次观测到 (wall, mono) 的清醒时间增量与是否跳变，不修改状态。
func (a *awakeClock) delta(wall time.Time, mono time.Duration) (awake time.Duration, jumped bool) {
	if !a.inited {
		return 0, false
	}
	dw := wall.Sub(a.lastWall)
	dm := mono - a.lastMono
	diff := dw - dm
	if diff < 0 {
		diff = -diff
	}
	if diff > JumpThreshold {
		return 0, true
	}
	if dm < 0 {
		return 0, false
	}
	return dm, false
}

// observe 推进到 (wall, mono)，返回本段是否跳变（§18.7 jumped 与 awake_delta）。
func (a *awakeClock) observe(wall time.Time, mono time.Duration) (jumped bool) {
	awake, jumped := a.delta(wall, mono)
	a.total += awake
	a.inited = true
	a.lastWall, a.lastMono = wall, mono
	return jumped
}

// now 返回到 (wall, mono) 为止的累计清醒时间（含尚未观测的一段，跳变的那段不计）。
func (a *awakeClock) now(wall time.Time, mono time.Duration) time.Duration {
	awake, _ := a.delta(wall, mono)
	return a.total + awake
}

// presenceEntry 是一个客户端的在线状态。
type presenceEntry struct {
	seenAwake time.Duration // 最近一次活动时的累计清醒时间
	seenWall  time.Time     // 最近一次活动的墙钟（last_seen_at）
	waits     int           // 挂起中的 tasks.wait 数量

	persisted   time.Time     // 数据库里已有的 last_seen_at
	wroteMono   time.Duration // 上次尝试落库时的单调时钟读数
	everWritten bool
}

func newPresence(clock core.Clock, offlineAfter time.Duration) *Presence {
	if clock == nil {
		clock = core.NewSystemClock(nil)
	}
	p := &Presence{clock: clock, offlineAfter: offlineAfter, clients: map[string]*presenceEntry{}}
	p.ac.observe(clock.Now(), clock.Mono())
	return p
}

// SetWriter 设置心跳落库的写入口（AM-006 P01-1：store.PresenceWriter.TouchLastSeen，走单写通道、不推进 cursor）。
// timers.New 会在 Store 实现该接口时自动设置；nil 表示不落库。
func (p *Presence) SetWriter(w store.PresenceWriter) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.writer = w
}

// awakeNowLocked 返回当前累计清醒时间。调用方持有 p.mu。
func (p *Presence) awakeNowLocked() time.Duration { return p.ac.now(p.clock.Now(), p.clock.Mono()) }

func (p *Presence) entryLocked(id string) *presenceEntry {
	e := p.clients[id]
	if e == nil {
		e = &presenceEntry{}
		p.clients[id] = e
	}
	return e
}

func (p *Presence) touch(id string) {
	if id == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.touchLocked(id)
}

func (p *Presence) touchLocked(id string) {
	e := p.entryLocked(id)
	e.seenAwake = p.awakeNowLocked()
	e.seenWall = p.clock.Now()
}

func (p *Presence) beginWait(id string) func() {
	if id == "" {
		return func() {}
	}
	p.mu.Lock()
	p.touchLocked(id)
	p.entryLocked(id).waits++
	p.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			e := p.entryLocked(id)
			if e.waits > 0 {
				e.waits--
			}
			// wait 结束的那一刻仍算一次活动（§4.1.8）。
			p.touchLocked(id)
		})
	}
}

func (p *Presence) online(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.onlineLocked(id)
}

// onlineLocked 按 §4.1.8 判断：有挂着的 wait，或者最近一次活动距今的清醒时间不超过 offline_after。
// 本进程从没见过、也没有从数据库补种过的客户端视为离线。
func (p *Presence) onlineLocked(id string) bool {
	e := p.clients[id]
	if e == nil {
		return false
	}
	if e.waits > 0 {
		return true
	}
	return p.awakeNowLocked()-e.seenAwake <= p.offlineAfter
}

// offlineForLocked 返回已经离线的清醒时长（在线时为 0），即 §18.7 的 offline_awake_seconds。
func (p *Presence) offlineForLocked(id string) time.Duration {
	e := p.clients[id]
	if e == nil || e.waits > 0 {
		return 0
	}
	d := p.awakeNowLocked() - e.seenAwake - p.offlineAfter
	if d < 0 {
		return 0
	}
	return d
}

// seedLocked 用数据库里的 last_seen_at 初始化本进程没见过的客户端（服务重启后接上在线状态，§16 F5）。
// 停机期间不知道电脑是否清醒，保守处理：距今的墙钟时长最多按“刚好离线”计，所以重启或开机后
// 离线时长从 0 开始累计清醒时间，不会立刻刷出离线通知（§16 F16、N-07）。
func (p *Presence) seedLocked(id string, lastSeen *time.Time, now time.Time, offline bool) {
	if _, ok := p.clients[id]; ok {
		return
	}
	limit := p.offlineAfter + time.Nanosecond
	elapsed := limit
	e := &presenceEntry{}
	if lastSeen != nil {
		elapsed = now.Sub(*lastSeen)
		if elapsed < 0 {
			elapsed = 0
		}
		if elapsed > limit {
			elapsed = limit
		}
		e.seenWall = *lastSeen
		e.persisted = *lastSeen
	}
	if offline {
		elapsed = limit
	}
	e.seenAwake = p.awakeNowLocked() - elapsed
	p.clients[id] = e
}

// observe 推进清醒时间（Timers.Tick 每个周期调用一次）。
func (p *Presence) observe(wall time.Time, mono time.Duration) (jumped bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ac.observe(wall, mono)
}

// flush 把内存里更新过的 last_seen_at 落库，每个客户端每 LastSeenWriteInterval 最多一次（AM-006 P01-1）。
// 由计时器在巡检事务之外调用；TouchLastSeen 自己走单写通道。
func (p *Presence) flush(ctx context.Context) error {
	type job struct {
		id string
		at time.Time
	}
	p.mu.Lock()
	w := p.writer
	if w == nil {
		p.mu.Unlock()
		return nil
	}
	mono := p.clock.Mono()
	var jobs []job
	for id, e := range p.clients {
		if e.seenWall.IsZero() || e.seenWall.Equal(e.persisted) {
			continue
		}
		if e.everWritten && mono-e.wroteMono < LastSeenWriteInterval && mono >= e.wroteMono {
			continue
		}
		e.everWritten, e.wroteMono = true, mono
		jobs = append(jobs, job{id, e.seenWall})
	}
	p.mu.Unlock()
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].id < jobs[j].id })
	var errs []error
	for _, j := range jobs {
		err := w.TouchLastSeen(ctx, j.id, j.at)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			errs = append(errs, err)
			continue
		}
		p.mu.Lock()
		if e := p.clients[j.id]; e != nil {
			e.persisted = j.at
		}
		p.mu.Unlock()
	}
	return errors.Join(errs...)
}

// forget 丢弃不再是已批准智能体的客户端（移除、拒绝后），避免内存无限增长。
func (p *Presence) forgetExcept(keep map[string]bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, e := range p.clients {
		if !keep[id] && e.waits == 0 && e.seenWall.Equal(e.persisted) {
			delete(p.clients, id)
		}
	}
}
