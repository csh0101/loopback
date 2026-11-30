package timers

import (
	"fmt"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// Schedule 是按 Meta 键持久化的“下次执行时间”（SPEC §13.4 保留期、§12.3 摘要、§16 F16）。
//
//   - 键不存在：首次运行保留期清理；摘要初始化到本地的执行时刻。
//   - now ≥ 下次时间：到期；执行后由调用方 Advance，把下次时间设为 Next(now)。
//   - 下次时间比 now 晚出 MaxAhead 以上：说明系统时间被大幅回拨（或先被错拨到未来又改回），
//     这时不执行，只把下次时间重算为 Next(now)，避免长期停摆；小幅回拨时保持原值，同一期不会重复执行。
//
// 时间以协议格式（RFC 3339 UTC 毫秒）存入 Meta，服务重启后接着用，所以不丢、不重复。
type Schedule struct {
	Key string
	// Next 返回严格晚于 now 的下一个执行时刻（UTC）。
	Next func(now time.Time) time.Time
	// MaxAhead 是下次时间允许超前 now 的上限；0 表示不检查。
	MaxAhead time.Duration
}

// Due 报告 now 时是否到期（SPEC §13.4、§12.3）。回拨过大时 repair 为 true，调用方应 Advance 但不执行。
func (s Schedule) Due(tx store.ReadTx, now time.Time) (due, repair bool, err error) {
	v, ok, err := tx.Meta(s.Key)
	if err != nil {
		return false, false, err
	}
	next, parseErr := time.Parse(protocol.TimeLayout, v)
	if !ok || parseErr != nil {
		// 初始化摘要时只有当前正好是本地执行时刻才投递。
		if s.Key == store.MetaNextDigestAt && !s.Next(now.Add(-time.Nanosecond)).Equal(now) {
			return false, true, nil
		}
		return true, false, nil
	}
	if !now.Before(next) {
		return true, false, nil
	}
	if s.MaxAhead > 0 && next.Sub(now) > s.MaxAhead {
		return false, true, nil
	}
	return false, false, nil
}

// Advance 把下次执行时间设为 Next(now)，与本期的执行写在同一个事务里（SPEC §13.4「下次执行时间持久化保存」）。
func (s Schedule) Advance(tx store.WriteTx, now time.Time) error {
	next := s.Next(now)
	return tx.SetMeta(s.Key, protocol.NewTime(next).String())
}

// NextAt 读取持久化的下次执行时间；未设置时 ok=false。
func (s Schedule) NextAt(tx store.ReadTx) (next time.Time, ok bool, err error) {
	v, ok, err := tx.Meta(s.Key)
	if err != nil || !ok {
		return time.Time{}, false, err
	}
	next, err = time.Parse(protocol.TimeLayout, v)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("timers: meta %s: %w", s.Key, err)
	}
	return next, true, nil
}

// nextDaily 返回 loc 本地时间里严格晚于 now 的下一个 hh:mm（夏令时切换日按 time.Date 的规范化处理）。
func nextDaily(now time.Time, loc *time.Location, hh, mm int) time.Time {
	if loc == nil {
		loc = time.Local
	}
	l := now.In(loc)
	for day := 0; ; day++ {
		// Use a UTC calendar to retain the intended local date even if a day is skipped.
		civil := time.Date(l.Year(), l.Month(), l.Day()+day, hh, mm, 0, 0, time.UTC)
		candidate := time.Date(civil.Year(), civil.Month(), civil.Day(), hh, mm, 0, 0, loc)
		actual := time.Date(candidate.Year(), candidate.Month(), candidate.Day(), candidate.Hour(), candidate.Minute(), candidate.Second(), 0, time.UTC)
		if !actual.Equal(civil) {
			// This slot fell in a forward clock change. Catch up as the gap ends.
			start, end := candidate.ZoneBounds()
			if actual.Before(civil) {
				candidate = end
			} else {
				candidate = start
			}
		}
		if candidate.After(now) {
			return candidate.UTC()
		}
	}
}

// RetentionHour、RetentionMinute 是保留期清理的本地时刻 03:30（SPEC §13.4）。
const (
	RetentionHour   = 3
	RetentionMinute = 30
)

// NextRetentionAt 返回严格晚于 now 的下一个本地 03:30（SPEC §13.4）。
func NextRetentionAt(now time.Time, loc *time.Location) time.Time {
	return nextDaily(now, loc, RetentionHour, RetentionMinute)
}

// NextDigestAt 返回严格晚于 now 的下一期合并摘要时刻（SPEC §12.3）：hourly 为本地的下一个整点，
// daily_18 为本地的下一个 18:00。其他取值按 daily_18 处理。
func NextDigestAt(now time.Time, loc *time.Location, freq string) time.Time {
	if loc == nil {
		loc = time.Local
	}
	if freq == "hourly" {
		l := now.In(loc)
		for {
			elapsed := time.Duration(l.Minute())*time.Minute + time.Duration(l.Second())*time.Second + time.Duration(l.Nanosecond())
			candidate := l.Add(time.Hour - elapsed)
			_, transition := l.ZoneBounds()
			if !transition.After(l) || candidate.Before(transition) {
				return candidate.UTC()
			}
			l = transition.In(loc)
			if l.Minute() == 0 && l.Second() == 0 {
				return l.UTC()
			}
		}
	}
	return nextDaily(now, loc, 18, 0)
}

// RetentionSchedule 返回保留期清理的持久化调度（SPEC §13.4，Meta 键 next_retention_at）。
// 回拨后保留持久化的下次时间，避免同一期重复执行。
func RetentionSchedule(loc *time.Location) Schedule {
	return Schedule{Key: store.MetaNextRetentionAt,
		Next: func(now time.Time) time.Time { return NextRetentionAt(now, loc) }}
}

// DigestSchedule 返回合并摘要的持久化调度（SPEC §12.3，Meta 键 next_digest_at），供通知策略（P11）在
// NotifyTicker.Tick 里使用：Due 到期时发摘要并 Advance。回拨后保留持久化的下次时间。
func DigestSchedule(loc *time.Location, freq string) Schedule {
	return Schedule{Key: store.MetaNextDigestAt,
		Next: func(now time.Time) time.Time { return NextDigestAt(now, loc, freq) }}
}
