package timers

import (
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
)

// tonightCutoff 是 tonight 选项的截止时刻：19:50（本地时间）及之后不再提供（SPEC §5.5）。
const tonightCutoffMinutes = 19*60 + 50

// tonightAvailable 报告本地时刻 l 是否早于 19:50（SPEC §5.5）。
func tonightAvailable(l time.Time) bool { return l.Hour()*60+l.Minute() < tonightCutoffMinutes }

// snoozeUntil 实现 SnoozeUntil（SPEC §5.5）：10m、1h 按绝对时长；tonight 为当天 20:00、tomorrow 为次日 09:00，
// 都按 loc 的本地日历计算（夏令时切换日也落在本地的 20:00、09:00），结果存为 UTC。
func snoozeUntil(now time.Time, loc *time.Location, opt protocol.SnoozeOption) (*time.Time, string, error) {
	if loc == nil {
		loc = time.Local
	}
	l := now.In(loc)
	var u time.Time
	var label string
	switch opt {
	case protocol.Snooze10m:
		u = now.Add(10 * time.Minute)
		label = "10 分钟后提醒 · " + u.In(loc).Format("15:04")
	case protocol.Snooze1h:
		u = now.Add(time.Hour)
		label = "1 小时后提醒 · " + u.In(loc).Format("15:04")
	case protocol.SnoozeTonight:
		if !tonightAvailable(l) {
			return nil, "", protocol.BadRequest("option", "19:50 之后不能选择「今晚」")
		}
		u = time.Date(l.Year(), l.Month(), l.Day(), 20, 0, 0, 0, loc)
		label = "今晚 20:00 提醒"
	case protocol.SnoozeTomorrow:
		u = time.Date(l.Year(), l.Month(), l.Day()+1, 9, 0, 0, 0, loc)
		label = "明天 09:00 提醒"
	default:
		return nil, "", protocol.BadRequest("option", "不支持的搁置选项")
	}
	u = u.UTC()
	return &u, label, nil
}

// snoozeOptionsAt 实现 SnoozeOptionsAt（SPEC §5.5）：菜单顺序 10m、1h、tonight（仅 19:50 之前）、tomorrow。
func snoozeOptionsAt(now time.Time, loc *time.Location) []protocol.SnoozeOption {
	if loc == nil {
		loc = time.Local
	}
	opts := []protocol.SnoozeOption{protocol.Snooze10m, protocol.Snooze1h}
	if tonightAvailable(now.In(loc)) {
		opts = append(opts, protocol.SnoozeTonight)
	}
	return append(opts, protocol.SnoozeTomorrow)
}
