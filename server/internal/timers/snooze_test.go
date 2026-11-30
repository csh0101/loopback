package timers

import (
	"errors"
	"slices"
	"testing"
	"time"
	_ "time/tzdata" // 测试不依赖系统时区数据库

	"github.com/csh0101/loopback/server/internal/protocol"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("LoadLocation(%s): %v", name, err)
	}
	return loc
}

// S-36：19:50 之后请求 tonight 得到 BAD_REQUEST；四个 snooze 选项在 DST 切换日计算正确（§5.5）。
func TestS36_SnoozeTonightCutoff(t *testing.T) {
	sh := mustLoc(t, "Asia/Shanghai")
	day := func(h, m, s int) time.Time { return time.Date(2026, 12, 1, h, m, s, 0, sh) }

	until, label, err := SnoozeUntil(day(19, 49, 59), sh, protocol.SnoozeTonight)
	if err != nil || !until.Equal(day(20, 0, 0)) || label != "今晚 20:00 提醒" || until.Location() != time.UTC {
		t.Fatalf("19:49:59 tonight = %v %q %v", until, label, err)
	}
	for _, now := range []time.Time{day(19, 50, 0), day(19, 59, 0), day(20, 30, 0), day(23, 59, 59)} {
		_, _, err := SnoozeUntil(now, sh, protocol.SnoozeTonight)
		var pe *protocol.Error
		if !errors.As(err, &pe) || pe.Code != protocol.CodeBadRequest {
			t.Fatalf("%v tonight: err = %v, want BAD_REQUEST", now, err)
		}
		if got := SnoozeOptionsAt(now, sh); slices.Contains(got, protocol.SnoozeTonight) || len(got) != 3 {
			t.Fatalf("%v options = %v", now, got)
		}
		// 其他三个选项照常可用。
		for _, o := range []protocol.SnoozeOption{protocol.Snooze10m, protocol.Snooze1h, protocol.SnoozeTomorrow} {
			if _, _, err := SnoozeUntil(now, sh, o); err != nil {
				t.Fatalf("%v %s: %v", now, o, err)
			}
		}
	}
	want := []protocol.SnoozeOption{protocol.Snooze10m, protocol.Snooze1h, protocol.SnoozeTonight, protocol.SnoozeTomorrow}
	if got := SnoozeOptionsAt(day(8, 0, 0), sh); !slices.Equal(got, want) {
		t.Fatalf("08:00 options = %v", got)
	}
	// 凌晨（新的一天）tonight 又可用，到点是当天 20:00。
	if u, _, err := SnoozeUntil(day(0, 10, 0), sh, protocol.SnoozeTonight); err != nil || !u.Equal(day(20, 0, 0)) {
		t.Fatalf("00:10 tonight = %v %v", u, err)
	}
	// 跨年：12 月 31 日的 tomorrow 是次年 1 月 1 日 09:00。
	nye := time.Date(2026, 12, 31, 21, 0, 0, 0, sh)
	if u, l, err := SnoozeUntil(nye, sh, protocol.SnoozeTomorrow); err != nil || !u.Equal(time.Date(2027, 1, 1, 9, 0, 0, 0, sh)) || l != "明天 09:00 提醒" {
		t.Fatalf("new year tomorrow = %v %q %v", u, l, err)
	}
	if _, _, err := SnoozeUntil(day(8, 0, 0), sh, protocol.SnoozeOption("2h")); err == nil {
		t.Fatal("unknown option accepted")
	}
	// loc 为 nil 时用 time.Local，不 panic。
	if _, _, err := SnoozeUntil(day(8, 0, 0), nil, protocol.Snooze10m); err != nil {
		t.Fatal(err)
	}
}

// S-36：DST 切换日（America/New_York 2026-03-08 夏令时开始、2026-11-01 结束）四个选项。
func TestS36_SnoozeDST(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	utc := func(mo time.Month, d, h, m int) time.Time { return time.Date(2026, mo, d, h, m, 0, 0, time.UTC) }
	cases := []struct {
		name      string
		now       time.Time
		opt       protocol.SnoozeOption
		wantUntil time.Time
		wantLabel string
	}{
		// 夏令时开始：02:00 EST 直接跳到 03:00 EDT。
		{"spring 10m", utc(3, 8, 6, 55), protocol.Snooze10m, utc(3, 8, 7, 5), "10 分钟后提醒 · 03:05"},
		{"spring 1h", utc(3, 8, 6, 30), protocol.Snooze1h, utc(3, 8, 7, 30), "1 小时后提醒 · 03:30"},
		{"spring tonight", utc(3, 8, 6, 30), protocol.SnoozeTonight, utc(3, 9, 0, 0), "今晚 20:00 提醒"},
		{"spring tomorrow", utc(3, 8, 3, 0) /* 3 月 7 日 22:00 EST */, protocol.SnoozeTomorrow, utc(3, 8, 13, 0), "明天 09:00 提醒"},
		// 夏令时结束：02:00 EDT 回到 01:00 EST，01:xx 出现两次。
		{"fall 10m", utc(11, 1, 5, 55), protocol.Snooze10m, utc(11, 1, 6, 5), "10 分钟后提醒 · 01:05"},
		{"fall 1h", utc(11, 1, 5, 30), protocol.Snooze1h, utc(11, 1, 6, 30), "1 小时后提醒 · 01:30"},
		{"fall tonight", utc(11, 1, 5, 30), protocol.SnoozeTonight, utc(11, 2, 1, 0), "今晚 20:00 提醒"},
		{"fall tomorrow", utc(11, 1, 3, 0) /* 10 月 31 日 23:00 EDT */, protocol.SnoozeTomorrow, utc(11, 1, 14, 0), "明天 09:00 提醒"},
	}
	for _, c := range cases {
		u, l, err := SnoozeUntil(c.now, ny, c.opt)
		if err != nil || !u.Equal(c.wantUntil) || l != c.wantLabel {
			t.Errorf("%s: got %v %q %v, want %v %q", c.name, u, l, err, c.wantUntil, c.wantLabel)
		}
		if u != nil && u.Location() != time.UTC {
			t.Errorf("%s: until not UTC", c.name)
		}
	}
}

// §13.4、§12.3：下一个 03:30 / 整点 / 18:00，含 DST 切换日。
func TestS36_NextSlotsDST(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	utc := func(mo time.Month, d, h, m int) time.Time { return time.Date(2026, mo, d, h, m, 0, 0, time.UTC) }
	// 3 月 8 日 00:00 EST → 当天 03:30 EDT（07:30 UTC）。
	if got := NextRetentionAt(utc(3, 8, 5, 0), ny); !got.Equal(utc(3, 8, 7, 30)) {
		t.Fatalf("retention spring = %v", got)
	}
	// 正好 03:30 时，下一次是次日 03:30。
	if got := NextRetentionAt(utc(3, 8, 7, 30), ny); !got.Equal(utc(3, 9, 7, 30)) {
		t.Fatalf("retention at slot = %v", got)
	}
	// 11 月 1 日 00:30 EDT → 当天 03:30 EST（08:30 UTC）。
	if got := NextRetentionAt(utc(11, 1, 4, 30), ny); !got.Equal(utc(11, 1, 8, 30)) {
		t.Fatalf("retention fall = %v", got)
	}
	if got := NextDigestAt(utc(11, 1, 5, 30), ny, "hourly"); !got.Equal(utc(11, 1, 6, 0)) {
		t.Fatalf("hourly fall = %v", got)
	}
	if got := NextDigestAt(utc(3, 8, 6, 30), ny, "hourly"); !got.Equal(utc(3, 8, 7, 0)) {
		t.Fatalf("hourly spring = %v", got)
	}
	if got := NextDigestAt(utc(3, 8, 6, 30), ny, "daily_18"); !got.Equal(utc(3, 8, 22, 0)) {
		t.Fatalf("daily_18 = %v", got)
	}
	// 半小时时区的整点按本地时间取。
	kol := mustLoc(t, "Asia/Kolkata")
	if got := NextDigestAt(utc(12, 1, 10, 0) /* 15:30 IST */, kol, "hourly"); !got.Equal(utc(12, 1, 10, 30)) {
		t.Fatalf("hourly kolkata = %v", got)
	}
}

// Lord Howe changes its offset by half an hour; 02:30 is not a digest slot.
func TestHourlyDigestHalfHourDST(t *testing.T) {
	loc := mustLoc(t, "Australia/Lord_Howe")
	for _, input := range []time.Time{
		time.Date(2026, 10, 4, 1, 45, 0, 0, loc),
		time.Date(2026, 4, 5, 1, 45, 0, 0, time.UTC).Add(-11 * time.Hour),
	} {
		next := NextDigestAt(input, loc, "hourly").In(loc)
		want := input.In(loc).Hour() + 1
		if input.Month() == 10 {
			want = 3
		}
		if next.Minute() != 0 || next.Hour() != want {
			t.Errorf("%v: got %v", input.In(loc), next)
		}
	}
}

func TestRetentionCatchesUpAtEndOfDSTGap(t *testing.T) {
	loc := mustLoc(t, "Europe/Helsinki")
	now := time.Date(2026, 3, 29, 2, 59, 0, 0, loc)
	want := time.Date(2026, 3, 29, 4, 0, 0, 0, loc)
	if got := NextRetentionAt(now, loc); !got.Equal(want) {
		t.Fatalf("got %v want %v", got, want)
	}
}
