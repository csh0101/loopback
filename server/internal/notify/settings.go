package notify

import (
	"strconv"
	"strings"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// 摘要频率取值（SPEC §14.2 notify.digest_freq）。
const (
	DigestHourly  = "hourly"
	DigestDaily18 = "daily_18"
)

// settings 是用户设置的只读视图，缺失或类型不对的键取 §14.2 默认值。
type settings protocol.Settings

func loadSettings(tx store.ReadTx) (settings, error) {
	s, err := tx.Settings()
	if err != nil {
		return nil, err
	}
	return mergeSettings(s), nil
}

func mergeSettings(s protocol.Settings) settings {
	out := settings(config.DefaultSettings())
	for k, v := range s {
		out[k] = v
	}
	return out
}

func (s settings) boolean(key string) bool {
	if b, ok := s[key].(bool); ok {
		return b
	}
	b, _ := config.DefaultSettings()[key].(bool)
	return b
}

func (s settings) str(key string) string {
	if v, ok := s[key].(string); ok {
		return v
	}
	v, _ := config.DefaultSettings()[key].(string)
	return v
}

// digestFreq 返回合并摘要频率（§14.2）；不认识的取值按 daily_18（与 timers.NextDigestAt 一致）。
func (s settings) digestFreq() string {
	if s.str(protocol.SettingNotifyDigestFreq) == DigestHourly {
		return DigestHourly
	}
	return DigestDaily18
}

// dndWindow 是免打扰时段（§12.3）：本地时间 [from, to)，可以跨午夜；单位为当天的分钟数。
type dndWindow struct {
	on       bool
	from, to int
}

func (s settings) dnd() dndWindow {
	w := dndWindow{on: s.boolean(protocol.SettingNotifyDND)}
	def := config.DefaultSettings()
	var ok bool
	if w.from, ok = parseHHMM(s.str(protocol.SettingNotifyDNDFrom)); !ok {
		w.from, _ = parseHHMM(def[protocol.SettingNotifyDNDFrom].(string))
	}
	if w.to, ok = parseHHMM(s.str(protocol.SettingNotifyDNDTo)); !ok {
		w.to, _ = parseHHMM(def[protocol.SettingNotifyDNDTo].(string))
	}
	return w
}

// contains 报告 t 是否落在免打扰时段内（本地时间，左闭右开，§12.3）。起止相同视为没有时段（§14.2 不允许相同）。
func (w dndWindow) contains(t time.Time, loc *time.Location) bool {
	if !w.on || w.from == w.to {
		return false
	}
	if loc == nil {
		loc = time.Local
	}
	l := t.In(loc)
	sec := l.Hour()*3600 + l.Minute()*60 + l.Second()
	from, to := w.from*60, w.to*60
	if from < to {
		return sec >= from && sec < to
	}
	return sec >= from || sec < to
}

// parseHHMM 解析 HH:MM（00:00–23:59），返回当天的分钟数。
func parseHHMM(v string) (int, bool) {
	h, m, ok := strings.Cut(v, ":")
	if !ok || len(h) != 2 || len(m) != 2 {
		return 0, false
	}
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, false
	}
	return hh*60 + mm, true
}

// InDoNotDisturb 报告按用户设置 s，t 是否处于免打扰时段（SPEC §12.3：notify.dnd 开启，本地时间
// [dnd_from, dnd_to)，可以跨午夜）。s 中缺失的键取 §14.2 默认值。
func InDoNotDisturb(s protocol.Settings, t time.Time, loc *time.Location) bool {
	return mergeSettings(s).dnd().contains(t, loc)
}
