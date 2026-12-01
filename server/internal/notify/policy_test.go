package notify

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
	"github.com/csh0101/loopback/server/internal/timers"
)

// N-09：每个类别的开关键与 §12.2 的映射一致；开关键都有 §14.2 的布尔默认值。
func TestN09_SettingKeyMapping(t *testing.T) {
	want := map[protocol.NotifyCategory]string{
		protocol.NotifyReview:    "notify.review",
		protocol.NotifyInput:     "notify.input",
		protocol.NotifyBlocked:   "notify.fail",
		protocol.NotifyWaitReply: "notify.reply",
		protocol.NotifySnoozeDue: "notify.snooze",
		protocol.NotifyRemind24:  "notify.remind24",
		protocol.NotifyApproval:  "",
		protocol.NotifySummary:   "",
	}
	defaults := config.DefaultSettings()
	for cat, key := range want {
		if got := SettingKeyFor(cat); got != key {
			t.Errorf("SettingKeyFor(%q) = %q, want %q", cat, got, key)
		}
		if key == "" {
			continue
		}
		v, ok := defaults[key].(bool)
		if !ok {
			t.Errorf("%s 没有布尔默认值", key)
		}
		if wantDefault := key != "notify.reply"; v != wantDefault {
			t.Errorf("%s 默认 %v, want %v", key, v, wantDefault)
		}
	}
	if got := SettingKeyFor("nonsense"); got != "" {
		t.Errorf("unknown category key = %q", got)
	}
}

// N-05：每个类别的开关；approval 不受开关影响，但受免打扰约束；同一个 collapse_key 只登记一次。
func TestN05_CategorySwitches(t *testing.T) {
	e := newP11Env(t, p11Local(0, 10, 0, 0))
	seq := e.newItem(protocol.StateAwaitingReview, "整理周报")
	switchable := []protocol.NotifyCategory{protocol.NotifyReview, protocol.NotifyInput, protocol.NotifyBlocked,
		protocol.NotifySnoozeDue, protocol.NotifyRemind24}
	// 全部关闭：可开关的类别都不登记；approval、summary 照常登记。
	for _, c := range switchable {
		e.set(SettingKeyFor(c), false)
	}
	for _, c := range append(switchable, protocol.NotifyApproval, protocol.NotifySummary, protocol.NotifyWaitReply) {
		e.intent(c, seq, "off:"+c, c)
	}
	got := e.intents()
	for _, c := range switchable {
		if _, ok := got["off:"+c]; ok {
			t.Errorf("%s 关闭时仍登记了意图", c)
		}
	}
	if _, ok := got["off:"+protocol.NotifyWaitReply]; ok {
		t.Error("wait_reply 在 v1 默认关闭，仍登记了意图")
	}
	for _, c := range []protocol.NotifyCategory{protocol.NotifyApproval, protocol.NotifySummary} {
		if n, ok := got["off:"+c]; !ok || n.State != store.IntentPending {
			t.Errorf("%s 不受开关影响，应为 pending：%+v", c, n)
		}
	}
	// 逐个打开：只有对应类别登记。
	for _, c := range switchable {
		e.set(SettingKeyFor(c), true)
		for _, other := range switchable {
			e.intent(other, seq, "on:"+c+":"+other, other)
		}
		got := e.intents()
		for _, other := range switchable {
			_, ok := got["on:"+c+":"+other]
			if ok != (other == c) {
				t.Errorf("只打开 %s 时，%s 登记=%v", c, other, ok)
			}
		}
		e.set(SettingKeyFor(c), false)
	}
	// collapse_key 去重：重复登记被忽略，原记录不变。
	e.set(protocol.SettingNotifyReview, true)
	e.intent(protocol.NotifyReview, seq, "review:dup", "第一次")
	e.intent(protocol.NotifyReview, seq, "review:dup", "第二次")
	if n := e.intents()["review:dup"]; n == nil || n.Title != "第一次" {
		t.Fatalf("collapse_key 去重失败：%+v", n)
	}
	// 未知类别与缺少 collapse_key 是调用方的错误，整笔业务事务回滚。
	for _, in := range []core.Intent{{Category: "nonsense", CollapseKey: "x"}, {Category: protocol.NotifyApproval}} {
		_, err := e.st.Write(e.ctx, func(tx store.WriteTx) error { return e.pol.Intent(e.ctx, tx, in) })
		if err == nil {
			t.Errorf("Intent(%+v) 没有报错", in)
		}
	}
	// approval 受免打扰约束（默认 22:00–08:00）。
	e.at(p11Local(0, 23, 0, 0))
	e.intent(protocol.NotifyApproval, seq, "approval:cli_X", "X 请求接入回环")
	if st := e.state("approval:cli_X"); st != store.IntentHeldDND {
		t.Fatalf("免打扰期间 approval 状态 = %s, want held_dnd", st)
	}
	// 关闭免打扰后，approval 立即为 pending。
	e.set(protocol.SettingNotifyDND, false)
	e.intent(protocol.NotifyApproval, seq, "approval:cli_Y", "Y 请求接入回环")
	if st := e.state("approval:cli_Y"); st != store.IntentPending {
		t.Fatalf("关闭免打扰后 approval 状态 = %s", st)
	}
}

// N-03：免打扰跨午夜的边界（21:59、22:00、07:59、08:00，左闭右开）。
func TestN03_DNDBoundaries(t *testing.T) {
	cases := []struct {
		at   time.Time
		want bool
	}{
		{p11Local(0, 21, 59, 0), false},
		{p11Local(0, 21, 59, 59), false},
		{p11Local(0, 22, 0, 0), true},
		{p11Local(1, 0, 0, 0), true},
		{p11Local(1, 7, 59, 0), true},
		{p11Local(1, 7, 59, 59), true},
		{p11Local(1, 8, 0, 0), false},
		{p11Local(1, 12, 0, 0), false},
	}
	def := protocol.Settings{}
	for _, c := range cases {
		if got := InDoNotDisturb(def, c.at, p11Loc); got != c.want {
			t.Errorf("默认时段 %s: inDND=%v, want %v", c.at.Format("15:04:05"), got, c.want)
		}
	}
	// 关闭、相同起止、不跨午夜的时段。
	if InDoNotDisturb(protocol.Settings{protocol.SettingNotifyDND: false}, p11Local(0, 23, 0, 0), p11Loc) {
		t.Error("notify.dnd=false 仍判为免打扰")
	}
	if InDoNotDisturb(protocol.Settings{protocol.SettingNotifyDNDFrom: "09:00", protocol.SettingNotifyDNDTo: "09:00"},
		p11Local(0, 9, 0, 0), p11Loc) {
		t.Error("起止相同仍判为免打扰")
	}
	day := protocol.Settings{protocol.SettingNotifyDNDFrom: "13:00", protocol.SettingNotifyDNDTo: "14:00"}
	for _, c := range []struct {
		at   time.Time
		want bool
	}{{p11Local(0, 12, 59, 59), false}, {p11Local(0, 13, 0, 0), true}, {p11Local(0, 13, 59, 59), true}, {p11Local(0, 14, 0, 0), false}} {
		if got := InDoNotDisturb(day, c.at, p11Loc); got != c.want {
			t.Errorf("13:00–14:00 %s: inDND=%v, want %v", c.at.Format("15:04:05"), got, c.want)
		}
	}
	// 意图在边界上的初始状态一致。
	e := newP11Env(t, p11Local(0, 21, 59, 0))
	seq := e.newItem(protocol.StateWaitingInput, "补充接口文档")
	for i, c := range []struct {
		at   time.Time
		want store.IntentState
	}{
		{p11Local(0, 21, 59, 0), store.IntentPending},
		{p11Local(0, 22, 0, 0), store.IntentHeldDND},
		{p11Local(1, 7, 59, 0), store.IntentHeldDND},
		{p11Local(1, 8, 0, 0), store.IntentPending},
	} {
		e.at(c.at)
		key := "input:" + string(rune('a'+i))
		e.intent(protocol.NotifyInput, seq, key, "Alpha 需要你补充信息")
		if st := e.state(key); st != c.want {
			t.Errorf("%s 登记的意图状态 = %s, want %s", c.at.Format("15:04"), st, c.want)
		}
	}
}

// N-03：免打扰结束时汇总，只统计仍需处理的事项；推送一条，ack 汇总即确认它覆盖的意图。
func TestN03_DNDEndSummary(t *testing.T) {
	e := newP11Env(t, p11Local(0, 23, 0, 0))
	e.pu.setOnline(true)
	a := e.newItem(protocol.StateAwaitingReview, "合同审阅")
	b := e.newItem(protocol.StateWaitingInput, "接口文档")
	c := e.newItem(protocol.StateAlertOpen, "Beta 请求接入")
	d := e.newItem(protocol.StateAwaitingReview, "旧版发布说明")
	e.intent(protocol.NotifyReview, a, "review:a", "Alpha 已提交成果，等待你验收")
	e.intent(protocol.NotifyInput, b, "input:b", "Alpha 需要你补充信息")
	e.intent(protocol.NotifyApproval, c, "approval:c", "Beta 请求接入回环")
	e.intent(protocol.NotifyReview, d, "review:d", "Alpha 已提交成果，等待你验收")
	e.intent(protocol.NotifyReview, a, "review:a2", "Alpha 又提交了成果") // 同一事项两条意图只算一件
	e.flush()
	if got := e.pu.take(); len(got) != 0 {
		t.Fatalf("免打扰期间推送了 %v", p11Titles(got))
	}
	// 免打扰期间，d 已被验收：不再需要你。
	e.setState(d, protocol.StateDone)
	for _, at := range []time.Time{p11Local(1, 0, 0, 0), p11Local(1, 7, 59, 0), p11Local(1, 7, 59, 59)} {
		e.at(at)
		e.tick()
		if len(e.summaries()) != 0 || len(e.pu.take()) != 0 {
			t.Fatalf("%s 免打扰还没结束就汇总了", at.Format("15:04:05"))
		}
	}
	e.at(p11Local(1, 8, 0, 0))
	e.tick()
	got := e.pu.take()
	if len(got) != 1 || got[0].n.Title != "免打扰期间：3 件事项需要你" || got[0].n.Category != protocol.NotifySummary {
		t.Fatalf("汇总 = %+v", got)
	}
	if got[0].n.Body != "合同审阅、接口文档、Beta 请求接入" || got[0].n.ItemID != nil {
		t.Fatalf("汇总正文/事项 = %q %v", got[0].n.Body, got[0].n.ItemID)
	}
	if !strings.HasPrefix(e.summaries()[0].CollapseKey, "summary:dnd:") {
		t.Fatalf("collapse_key = %s", e.summaries()[0].CollapseKey)
	}
	if st := e.state("review:d"); st != store.IntentDropped {
		t.Fatalf("已验收事项的意图 = %s, want dropped", st)
	}
	for _, k := range []string{"review:a", "review:a2", "input:b", "approval:c"} {
		if st := e.state(k); st != store.IntentPushed {
			t.Fatalf("%s = %s, want pushed（由汇总代为投递）", k, st)
		}
	}
	if e.meta(store.MetaDNDLastEndedAt) == "" {
		t.Fatal("没有记录免打扰结束时间")
	}
	// 再巡检不重复。
	e.at(p11Local(1, 8, 1, 0))
	e.tick()
	if len(e.summaries()) != 1 || len(e.pu.take()) != 0 {
		t.Fatal("免打扰汇总重复")
	}
	// ack 汇总：覆盖的意图一并确认；App 之后重连不再重投。
	e.ack(got[0].n.ID)
	for _, k := range []string{"review:a", "review:a2", "input:b", "approval:c"} {
		if st := e.state(k); st != store.IntentAcked {
			t.Fatalf("%s = %s, want acked", k, st)
		}
	}
	e.at(p11Local(1, 9, 0, 0))
	e.connect()
	if got := e.pu.take(); len(got) != 0 {
		t.Fatalf("已确认后重连又推送 %v", p11Titles(got))
	}

	// 期间扣住的事项都已处理：不发汇总，全部 dropped。
	e.at(p11Local(1, 23, 0, 0))
	f := e.newItem(protocol.StateWaitingInput, "预算表")
	e.intent(protocol.NotifyInput, f, "input:f", "Alpha 需要你补充信息")
	e.setState(f, protocol.StateInProgress)
	e.at(p11Local(2, 8, 0, 0))
	e.tick()
	if len(e.summaries()) != 1 || len(e.pu.take()) != 0 || e.state("input:f") != store.IntentDropped {
		t.Fatalf("无需处理时仍汇总：%s", e.state("input:f"))
	}

	// 免打扰中途被关闭：下一次巡检即汇总；只有 1 件事项时，汇总指向该事项。
	e.at(p11Local(2, 23, 0, 0))
	g := e.newItem(protocol.StateWaitingInput, "上线清单")
	e.intent(protocol.NotifyInput, g, "input:g", "Alpha 需要你补充信息")
	e.set(protocol.SettingNotifyDND, false)
	e.tick()
	got = e.pu.take()
	if len(got) != 1 || got[0].n.Title != "免打扰期间：1 件事项需要你" || got[0].n.ItemID == nil ||
		*got[0].n.ItemID != protocol.FormatItemID(g) {
		t.Fatalf("关闭免打扰后的汇总 = %+v", got)
	}
}

// N-04：合并摘要——整点；最多 3 个标题；服务重启和时钟回拨后不重复。
func TestN04_DigestHourly(t *testing.T) {
	e := newP11Env(t, p11Local(0, 10, 20, 0))
	e.pu.setOnline(true)
	e.set(protocol.SettingNotifyDigest, true)
	e.set(protocol.SettingNotifyDigestFreq, DigestHourly)
	e.tick() // 首次：初始化下一期，不投递
	if got := e.meta(store.MetaNextDigestAt); got != protocol.NewTime(p11Local(0, 11, 0, 0)).String() {
		t.Fatalf("next_digest_at = %s", got)
	}
	titles := []string{"合同审阅", "接口文档", "发布说明", "预算表"}
	var seqs []int64
	for _, title := range titles {
		s := e.newItem(protocol.StateAwaitingReview, title)
		seqs = append(seqs, s)
		e.intent(protocol.NotifyReview, s, "review:"+title, "Alpha 已提交成果，等待你验收")
		if st := e.state("review:" + title); st != store.IntentHeldDigest {
			t.Fatalf("摘要开启时 review 意图 = %s", st)
		}
	}
	// 非 review 类照常逐条投递。
	in := e.newItem(protocol.StateWaitingInput, "补充信息")
	e.intent(protocol.NotifyInput, in, "input:x", "Alpha 需要你补充信息")
	e.flush()
	if got := p11Titles(e.pu.take()); !slices.Equal(got, []string{"Alpha 需要你补充信息"}) {
		t.Fatalf("逐条推送 = %v", got)
	}
	e.at(p11Local(0, 10, 59, 59))
	e.tick()
	if len(e.pu.take()) != 0 {
		t.Fatal("没到整点就发了摘要")
	}
	e.at(p11Local(0, 11, 0, 0))
	e.tick()
	got := e.pu.take()
	if len(got) != 1 || got[0].n.Title != "4 件成果等待验收" || got[0].n.Body != "合同审阅、接口文档、发布说明等" {
		t.Fatalf("摘要 = %+v", got)
	}
	if k := e.summaries()[0].CollapseKey; k != "summary:digest:"+protocol.NewTime(p11Local(0, 11, 0, 0)).String() {
		t.Fatalf("摘要 collapse_key = %s", k)
	}
	// 同一期：再巡检、时钟回拨后再到点、服务重启，都不重复。
	e.at(p11Local(0, 11, 0, 30))
	e.tick()
	e.at(p11Local(0, 10, 59, 30)) // 小幅回拨
	e.tick()
	e.at(p11Local(0, 11, 0, 10))
	e.tick()
	e.restart()
	e.tick()
	if n := len(e.summaries()); n != 1 || len(e.pu.take()) != 0 {
		t.Fatalf("同一期摘要发了 %d 次", n)
	}
	// 下一期只含新的、且仍在等待验收的；回拨到上一期之前不会提前发。
	e.setState(seqs[0], protocol.StateDone)
	s5 := e.newItem(protocol.StateAwaitingReview, "测试报告")
	e.intent(protocol.NotifyReview, s5, "review:测试报告", "Alpha 已提交成果，等待你验收")
	s6 := e.newItem(protocol.StateAwaitingReview, "已撤回的成果")
	e.intent(protocol.NotifyReview, s6, "review:撤回", "Alpha 已提交成果，等待你验收")
	e.setState(s6, protocol.StateInProgress)
	e.at(p11Local(0, 10, 30, 0)) // 大幅回拨
	e.tick()
	if len(e.pu.take()) != 0 {
		t.Fatal("回拨后提前发了摘要")
	}
	e.at(p11Local(0, 12, 0, 0))
	e.tick()
	got = e.pu.take()
	if len(got) != 1 || got[0].n.Title != "1 件成果等待验收" || got[0].n.Body != "测试报告" ||
		got[0].n.ItemID == nil || *got[0].n.ItemID != protocol.FormatItemID(s5) {
		t.Fatalf("第二期摘要 = %+v", got)
	}
	if st := e.state("review:撤回"); st != store.IntentDropped {
		t.Fatalf("不再等待验收的意图 = %s", st)
	}
	// 一期里没有仍在等待验收的事项：不发。
	s7 := e.newItem(protocol.StateAwaitingReview, "草稿")
	e.intent(protocol.NotifyReview, s7, "review:草稿", "Alpha 已提交成果，等待你验收")
	e.setState(s7, protocol.StateDone)
	e.at(p11Local(0, 13, 0, 0))
	e.tick()
	if len(e.pu.take()) != 0 || e.state("review:草稿") != store.IntentDropped {
		t.Fatal("没有等待验收的事项仍发了摘要")
	}
}

// N-04：每天 18:00；频率变更时重新计算下一期；摘要时刻落在免打扰期间时并入免打扰汇总；关闭摘要时立即投递。
func TestN04_DigestDailyAndDND(t *testing.T) {
	e := newP11Env(t, p11Local(0, 9, 0, 0))
	e.pu.setOnline(true)
	e.set(protocol.SettingNotifyDigest, true)
	e.tick()
	if got := e.meta(store.MetaNextDigestAt); got != protocol.NewTime(p11Local(0, 18, 0, 0)).String() {
		t.Fatalf("daily_18 next_digest_at = %s", got)
	}
	a := e.newItem(protocol.StateAwaitingReview, "合同审阅")
	e.intent(protocol.NotifyReview, a, "review:a", "Alpha 已提交成果，等待你验收")
	e.at(p11Local(0, 17, 59, 59))
	e.tick()
	if len(e.pu.take()) != 0 {
		t.Fatal("18:00 之前发了摘要")
	}
	e.at(p11Local(0, 18, 0, 0))
	e.tick()
	if got := p11Titles(e.pu.take()); !slices.Equal(got, []string{"1 件成果等待验收"}) {
		t.Fatalf("18:00 摘要 = %v", got)
	}
	// 频率改为 hourly：按新频率重新计算下一期，本周期不投递。
	e.at(p11Local(0, 18, 10, 0))
	e.set(protocol.SettingNotifyDigestFreq, DigestHourly)
	b := e.newItem(protocol.StateAwaitingReview, "接口文档")
	e.intent(protocol.NotifyReview, b, "review:b", "Alpha 已提交成果，等待你验收")
	e.tick()
	if got := e.meta(store.MetaNextDigestAt); got != protocol.NewTime(p11Local(0, 19, 0, 0)).String() {
		t.Fatalf("改频率后 next_digest_at = %s", got)
	}
	if len(e.pu.take()) != 0 {
		t.Fatal("改频率时投递了摘要")
	}
	e.at(p11Local(0, 19, 0, 0))
	e.tick()
	if got := p11Titles(e.pu.take()); !slices.Equal(got, []string{"1 件成果等待验收"}) {
		t.Fatalf("19:00 摘要 = %v", got)
	}
	// 摘要时刻落在免打扰期间（23:00）：推迟到 08:00，与免打扰汇总合并成一条。
	e.at(p11Local(0, 21, 30, 0))
	c := e.newItem(protocol.StateAwaitingReview, "发布说明")
	e.intent(protocol.NotifyReview, c, "review:c", "Alpha 已提交成果，等待你验收")
	e.at(p11Local(0, 22, 30, 0))
	d := e.newItem(protocol.StateWaitingInput, "预算表")
	e.intent(protocol.NotifyInput, d, "input:d", "Alpha 需要你补充信息")
	for h := 23; h <= 31; h++ {
		e.at(p11Local(0, h, 0, 0))
		e.tick()
		if len(e.pu.take()) != 0 {
			t.Fatalf("%d:00 免打扰期间投递了通知", h%24)
		}
	}
	if st := e.state("review:c"); st != store.IntentHeldDND {
		t.Fatalf("免打扰期间到点的摘要意图 = %s, want held_dnd", st)
	}
	e.at(p11Local(1, 8, 0, 0))
	e.tick()
	if got := p11Titles(e.pu.take()); !slices.Equal(got, []string{"免打扰期间：2 件事项需要你"}) {
		t.Fatalf("合并后的通知 = %v", got)
	}
	// 关闭摘要：仍被合并的验收意图立即作为一条摘要投递。
	e.at(p11Local(1, 8, 20, 0))
	f := e.newItem(protocol.StateAwaitingReview, "测试报告")
	e.intent(protocol.NotifyReview, f, "review:f", "Alpha 已提交成果，等待你验收")
	e.set(protocol.SettingNotifyDigest, false)
	e.tick()
	if got := p11Titles(e.pu.take()); !slices.Equal(got, []string{"1 件成果等待验收"}) {
		t.Fatalf("关闭摘要后 = %v", got)
	}
	g := e.newItem(protocol.StateAwaitingReview, "复盘")
	e.intent(protocol.NotifyReview, g, "review:g", "Alpha 已提交成果，等待你验收")
	e.flush()
	if got := p11Titles(e.pu.take()); !slices.Equal(got, []string{"Alpha 已提交成果，等待你验收"}) {
		t.Fatalf("摘要关闭后 review 应逐条推送：%v", got)
	}
}

// N-04：重启后不重复，即使停机跨过了下一期（补发一次，不补多期）。
func TestN04_DigestRestartCatchUp(t *testing.T) {
	e := newP11Env(t, p11Local(0, 10, 30, 0))
	e.pu.setOnline(true)
	e.set(protocol.SettingNotifyDigest, true)
	e.set(protocol.SettingNotifyDigestFreq, DigestHourly)
	e.tick()
	a := e.newItem(protocol.StateAwaitingReview, "合同审阅")
	e.intent(protocol.NotifyReview, a, "review:a", "Alpha 已提交成果，等待你验收")
	e.restart()
	e.at(p11Local(0, 14, 5, 0)) // 停机期间错过了 11:00–14:00 四期
	e.tick()
	e.tick()
	if got := p11Titles(e.pu.take()); !slices.Equal(got, []string{"1 件成果等待验收"}) {
		t.Fatalf("重启后的摘要 = %v", got)
	}
	if got := e.meta(store.MetaNextDigestAt); got != protocol.NewTime(p11Local(0, 15, 0, 0)).String() {
		t.Fatalf("next_digest_at = %s", got)
	}
}

// N-06：App 不在线时意图累积，重连后汇总；只有 1 条时原样投递；不相关的标为 dropped。
func TestN06_OfflineAccumulateThenSummarize(t *testing.T) {
	e := newP11Env(t, p11Local(0, 10, 0, 0))
	a := e.newItem(protocol.StateAwaitingReview, "合同审阅")
	b := e.newItem(protocol.StateWaitingInput, "接口文档")
	c := e.newItem(protocol.StateAwaitingReview, "发布说明")
	e.intent(protocol.NotifyReview, a, "review:a", "Alpha 已提交成果，等待你验收")
	e.intent(protocol.NotifyInput, b, "input:b", "Alpha 需要你补充信息")
	e.intent(protocol.NotifyReview, c, "review:c", "Alpha 已提交成果，等待你验收")
	e.flush()
	for _, k := range []string{"review:a", "input:b", "review:c"} {
		if st := e.state(k); st != store.IntentPending {
			t.Fatalf("App 不在线时 %s = %s, want pending", k, st)
		}
	}
	e.setState(c, protocol.StateDone) // 离开期间已在别处处理
	e.at(p11Local(0, 11, 0, 0))
	e.connect()
	got := e.pu.take()
	if len(got) != 1 || got[0].n.Title != "离开期间：2 件事项需要你" || got[0].n.Body != "合同审阅、接口文档" {
		t.Fatalf("重连后的推送 = %+v", got)
	}
	if !strings.HasPrefix(e.summaries()[0].CollapseKey, "summary:away:") {
		t.Fatalf("collapse_key = %s", e.summaries()[0].CollapseKey)
	}
	if e.state("review:c") != store.IntentDropped || e.state("review:a") != store.IntentPushed {
		t.Fatalf("状态：c=%s a=%s", e.state("review:c"), e.state("review:a"))
	}
	// 再次重连（汇总已推送不到 60 秒）：不重复。
	e.at(p11Local(0, 11, 0, 30))
	e.connect()
	if got := e.pu.take(); len(got) != 0 {
		t.Fatalf("重复推送 %v", p11Titles(got))
	}
	e.ack(e.summaries()[0].ID)
	for _, k := range []string{"review:a", "input:b"} {
		if st := e.state(k); st != store.IntentAcked {
			t.Fatalf("%s = %s, want acked", k, st)
		}
	}

	// 只有 1 条仍然相关：原样投递（同一个编号、标题、事项）。
	e.pu.setOnline(false)
	d := e.newItem(protocol.StateWaitingInput, "预算表")
	e.intent(protocol.NotifyInput, d, "input:d", "Alpha 需要你补充信息")
	cur := e.intent(protocol.NotifyInput, b, "input:b2", "Alpha 又需要你补充信息")
	e.setState(b, protocol.StateInProgress)
	e.flush()
	e.at(p11Local(0, 12, 0, 0))
	e.connect()
	got = e.pu.take()
	want := e.intents()["input:d"]
	if len(got) != 1 || got[0].n.ID != want.ID || got[0].n.Title != "Alpha 需要你补充信息" ||
		got[0].n.ItemID == nil || *got[0].n.ItemID != protocol.FormatItemID(d) {
		t.Fatalf("单条原样投递 = %+v", got)
	}
	if got[0].seq <= cur {
		t.Fatalf("补推的 seq = %d，应晚于登记时的 cursor %d", got[0].seq, cur)
	}
	if e.state("input:b2") != store.IntentDropped || e.state("input:d") != store.IntentPushed {
		t.Fatalf("状态：b2=%s d=%s", e.state("input:b2"), e.state("input:d"))
	}
}

// N-06：已推送但没有 ack 的意图，60 秒后在 App 下次连上时按规则重新判断；汇总没被确认时，它覆盖的意图重新判断。
func TestN06_PushedWithoutAck(t *testing.T) {
	e := newP11Env(t, p11Local(0, 10, 0, 0))
	e.pu.setOnline(true)
	a := e.newItem(protocol.StateAwaitingReview, "合同审阅")
	cur := e.intent(protocol.NotifyReview, a, "review:a", "Alpha 已提交成果，等待你验收")
	e.flush()
	got := e.pu.take()
	if len(got) != 1 || got[0].seq != cur || e.state("review:a") != store.IntentPushed {
		t.Fatalf("提交后推送 = %+v（cursor %d），状态 %s", got, cur, e.state("review:a"))
	}
	// App 显示后崩溃，没有 ack。60 秒内重连：不重投。
	e.at(p11Local(0, 10, 0, 59))
	e.connect()
	if len(e.pu.take()) != 0 {
		t.Fatal("60 秒内重投")
	}
	e.at(p11Local(0, 10, 1, 0))
	e.connect()
	got = e.pu.take()
	if len(got) != 1 || got[0].n.ID != e.intents()["review:a"].ID {
		t.Fatalf("超过 60 秒未 ack 的单条意图应原样重投：%+v", got)
	}
	e.ack(got[0].n.ID)
	if e.state("review:a") != store.IntentAcked {
		t.Fatal("ack 后状态不是 acked")
	}
	e.ack(got[0].n.ID, "ntf_unknown") // 重复与未知编号忽略
	e.at(p11Local(0, 10, 5, 0))
	e.connect()
	if len(e.pu.take()) != 0 {
		t.Fatal("已 ack 的意图被重投")
	}
	// 两条未确认 → 离开期间汇总；汇总也没被确认 → 下次连上时丢弃旧汇总，重新判断它覆盖的意图。
	b := e.newItem(protocol.StateWaitingInput, "接口文档")
	c := e.newItem(protocol.StateAlertOpen, "Beta 请求接入")
	e.intent(protocol.NotifyInput, b, "input:b", "Alpha 需要你补充信息")
	e.intent(protocol.NotifyApproval, c, "approval:c", "Beta 请求接入回环")
	e.flush()
	if n := len(e.pu.take()); n != 2 {
		t.Fatalf("逐条推送 %d 条", n)
	}
	e.at(p11Local(0, 10, 7, 0))
	e.connect()
	got = e.pu.take()
	if len(got) != 1 || got[0].n.Title != "离开期间：2 件事项需要你" {
		t.Fatalf("第一次汇总 = %+v", got)
	}
	first := got[0].n.ID
	e.setState(c, protocol.StateResolved) // 期间接入请求已处理
	e.at(p11Local(0, 10, 9, 0))
	e.connect()
	got = e.pu.take()
	if len(got) != 1 || got[0].n.ID != e.intents()["input:b"].ID {
		t.Fatalf("旧汇总未确认，重判后应只原样投递 input:b：%+v", got)
	}
	if st := e.intents(); st["approval:c"].State != store.IntentDropped {
		t.Fatalf("approval:c = %s", st["approval:c"].State)
	}
	for _, s := range e.summaries() {
		if s.ID == first && s.State != store.IntentDropped {
			t.Fatalf("旧汇总 = %s, want dropped", s.State)
		}
	}
	// 迟到的旧汇总 ack 不影响已重新投递的意图。
	e.ack(first)
	if st := e.state("input:b"); st != store.IntentPushed {
		t.Fatalf("迟到的 ack 改了 input:b：%s", st)
	}
}

// N-06：免打扰期间连上，不投递，改为 held_dnd，结束时汇总；推送队列在免打扰期间同样扣住。
func TestN06_ConnectDuringDND(t *testing.T) {
	e := newP11Env(t, p11Local(0, 21, 50, 0))
	a := e.newItem(protocol.StateAwaitingReview, "合同审阅")
	b := e.newItem(protocol.StateWaitingInput, "接口文档")
	e.intent(protocol.NotifyReview, a, "review:a", "Alpha 已提交成果，等待你验收")
	e.intent(protocol.NotifyInput, b, "input:b", "Alpha 需要你补充信息")
	e.at(p11Local(0, 22, 0, 0)) // 推送之前进入免打扰
	e.pu.setOnline(true)
	e.flush()
	e.connect()
	if got := e.pu.take(); len(got) != 0 {
		t.Fatalf("免打扰期间推送了 %v", p11Titles(got))
	}
	if e.state("review:a") != store.IntentHeldDND || e.state("input:b") != store.IntentHeldDND {
		t.Fatalf("状态：%s %s", e.state("review:a"), e.state("input:b"))
	}
	e.at(p11Local(1, 8, 0, 0))
	e.tick()
	if got := p11Titles(e.pu.take()); !slices.Equal(got, []string{"免打扰期间：2 件事项需要你"}) {
		t.Fatalf("结束汇总 = %v", got)
	}
}

// 推送队列：Run 随 ctx 干净退出；提交后自动推送，seq 为登记事务的 cursor；没有 Pusher 时保持 pending。
func TestN06_RunQueue(t *testing.T) {
	e := newP11Env(t, p11Local(0, 10, 0, 0))
	e.pol.SetPusher(nil)
	a := e.newItem(protocol.StateWaitingInput, "接口文档")
	e.intent(protocol.NotifyInput, a, "input:a", "Alpha 需要你补充信息")
	e.flush()
	if e.state("input:a") != store.IntentPending {
		t.Fatal("没有 Pusher 时意图应保持 pending")
	}
	e.pol.SetPusher(e.pu)
	e.pu.setOnline(true)
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan error, 1)
	go func() { done <- e.pol.Run(ctx) }()
	b := e.newItem(protocol.StateAwaitingReview, "合同审阅")
	cur := e.intent(protocol.NotifyReview, b, "review:b", "Alpha 已提交成果，等待你验收")
	deadline := time.Now().Add(5 * time.Second)
	for e.state("review:b") != store.IntentPushed {
		if time.Now().After(deadline) {
			t.Fatal("Run 没有推送")
		}
		time.Sleep(5 * time.Millisecond)
	}
	got := e.pu.take()
	if len(got) != 1 || got[0].seq != cur || got[0].n.ItemID == nil || *got[0].n.ItemID != protocol.FormatItemID(b) {
		t.Fatalf("推送 = %+v（cursor %d）", got, cur)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run 返回 %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run 没有随 ctx 退出")
	}
	// 旧意图没在批次里：连上时汇总补推（只有 1 条，原样投递）。
	e.connect()
	if got := e.pu.take(); len(got) != 1 || got[0].n.ID != e.intents()["input:a"].ID {
		t.Fatalf("重连补推 = %+v", got)
	}
}

// N-08：离线不改变事项状态（I-4）：离线 blocked 意图由计时器登记，通知策略的登记、巡检、重连汇总与 ack 都不改事项。
func TestN08_OfflineKeepsItemState(t *testing.T) {
	e := newP11Env(t, p11Local(0, 10, 0, 0))
	const agent = "cli_ALPHA"
	e.write(func(tx store.WriteTx) error {
		now := e.clk.Now()
		return tx.InsertClient(&store.Client{ID: agent, Kind: protocol.ClientAgent, Name: "alpha", DisplayName: "Alpha",
			Letter: "A", State: protocol.ClientApproved, TokenHash: "h-alpha", CredentialGen: 1, CreatedAt: now, ApprovedAt: &now})
	})
	seq := e.newItem(protocol.StateInProgress, "重构登录")
	e.write(func(tx store.WriteTx) error {
		it, err := tx.Item(seq)
		if err != nil {
			return err
		}
		id := agent
		it.HolderClientID, it.ExecutorClientID = &id, &id
		return tx.UpdateItem(it)
	})
	before := e.item(seq)
	pres := timers.NewPresence(e.clk, time.Duration(e.cfg.AgentOfflineAfterSeconds)*time.Second)
	e.c = core.New(core.Deps{Store: e.st, Config: e.cfg, Clock: e.clk, Version: "test", Presence: pres})
	e.pol = New(e.c)
	e.c.Notifier = e.pol
	e.c.AddCommitListener(e.pol)
	e.pol.SetPusher(e.pu)
	e.c.Clients = p11Clients{e.c.Clients} // P12 同波：替身
	tm := timers.New(e.c, timers.Deps{Notify: e.pol, Presence: pres})
	tm.SetLogger(nil)
	pres.Touch(agent)
	for i := 0; i < 60; i++ { // 清醒运行 60 分钟：10 分钟后离线，再 30 分钟后通知
		e.clk.Advance(time.Minute)
		if err := tm.Tick(e.ctx); err != nil {
			t.Fatalf("Tick: %v", err)
		}
	}
	var off *store.NotifyIntent
	for k, n := range e.intents() {
		if strings.HasPrefix(k, "offline:"+agent+":") {
			off = n
		}
	}
	if off == nil || off.Category != protocol.NotifyBlocked || off.State != store.IntentPending || off.ItemSeq == nil || *off.ItemSeq != seq {
		t.Fatalf("离线意图 = %+v", off)
	}
	e.pu.setOnline(true)
	e.connect()
	got := e.pu.take()
	if len(got) != 1 || got[0].n.ID != off.ID {
		t.Fatalf("重连投递 = %+v", got)
	}
	e.ack(off.ID)
	after := e.item(seq)
	if after.State != before.State || after.Version != before.Version || after.HolderClientID == nil ||
		*after.HolderClientID != agent || after.ClaimGen != before.ClaimGen {
		t.Fatalf("离线改变了事项：before=%+v after=%+v", before, after)
	}
	if e.state(off.CollapseKey) != store.IntentAcked {
		t.Fatal("离线意图没有被确认")
	}
}

// p11Clients 是 core.Clients（P12，同波未合并）的替身：只覆盖计时器调用的 ExpirePending。
type p11Clients struct{ core.Clients }

func (p11Clients) ExpirePending(context.Context, store.WriteTx, time.Time) error { return nil }
