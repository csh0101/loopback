package timers

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// snooze 用 P03 的 T17 搁置一条 todo 事项（到点时间由 SnoozeUntil 计算）。
func (e *env) snooze(seq int64, opt protocol.SnoozeOption) *store.Item {
	e.t.Helper()
	var out *store.Item
	e.write(func(tx store.WriteTx) error {
		it, err := tx.Item(seq)
		if err != nil {
			return err
		}
		out, err = e.c.Transitions.Snooze(e.ctx, tx, core.Principal{Role: protocol.RoleUI},
			&protocol.ItemsSnoozeParams{ItemID: it.ID(), Option: opt, ExpectedVersion: i64(it.Version)})
		return err
	})
	return out
}

// N-01：搁置到点唤醒并产生意图；时间跳变后在补唤醒期限内处理；同一个 collapse_key 不重复。
func TestN01_SnoozeDueWakes(t *testing.T) {
	e := newEnv(t, nil)
	e.startup()
	seq := e.newItem(protocol.KindSelf, protocol.StateTodo, "回复报价", nil)
	sn := e.snooze(seq, protocol.Snooze10m)
	until := *sn.Snooze.Until
	key := "snooze_due|snooze:" + sn.ID() + ":" + protocol.NewTime(until).String()

	e.awake(9*time.Minute+50*time.Second, 5*time.Second)
	if it := e.item(seq); it.State != protocol.StateSnoozed || len(e.notes.keys()) != 0 {
		t.Fatalf("woke early: state=%s intents=%v", it.State, e.notes.keys())
	}
	e.awake(10*time.Second, 5*time.Second)
	if it := e.item(seq); it.State != protocol.StateTodo || it.Snooze != nil {
		t.Fatalf("not woken at until: %+v", it)
	}
	if got := e.notes.keys(); !slices.Equal(got, []string{key}) {
		t.Fatalf("intents = %v, want [%s]", got, key)
	}
	// 再跑若干周期、服务重启后再跑：同一个到点不会再唤醒或登记意图。
	calls := e.notes.calls
	e.awake(time.Minute, 5*time.Second)
	e.restart()
	e.startup()
	e.tick()
	if e.notes.calls != calls {
		t.Fatalf("intent requested again after wake/restart (%d → %d calls)", calls, e.notes.calls)
	}
	if got := e.notes.keys(); len(got) != 1 {
		t.Fatalf("duplicate intents: %v", got)
	}

	// 休眠：墙钟走了 2 小时、单调时钟不动。醒来后的第一个周期（不晚于 wake_catchup_seconds）补唤醒。
	sn = e.snooze(seq, protocol.Snooze1h)
	e.clk.Sleep(2 * time.Hour)
	catchup := time.Duration(e.cfg.ClockWakeCatchupSeconds) * time.Second
	woke := time.Duration(-1)
	for d := time.Duration(0); d <= catchup; d += time.Duration(e.cfg.ClockTickSeconds) * time.Second {
		if d > 0 {
			e.clk.Advance(time.Duration(e.cfg.ClockTickSeconds) * time.Second)
		}
		e.tick()
		if e.item(seq).State == protocol.StateTodo {
			woke = d
			break
		}
	}
	if woke < 0 {
		t.Fatalf("not woken within catch-up after sleep")
	}
	if n := countKeys(e.notes.keys(), "snooze_due|"); n != 2 {
		t.Fatalf("snooze intents = %d, want 2: %v", n, e.notes.keys())
	}

	// 系统时间向前跳变（单调时钟正常）：同样立即补上。
	sn = e.snooze(seq, protocol.SnoozeTomorrow)
	e.clk.SetWall(sn.Snooze.Until.Add(time.Minute))
	e.tick()
	if e.item(seq).State != protocol.StateTodo {
		t.Fatal("not woken after forward wall jump")
	}

	// 系统时间回拨：到点按绝对时间判断，回拨之后不会提前唤醒，也不会重复。
	sn = e.snooze(seq, protocol.Snooze10m)
	e.clk.SetWall(e.clk.Now().Add(-3 * time.Hour))
	e.awake(15*time.Minute, 5*time.Second)
	if e.item(seq).State != protocol.StateSnoozed {
		t.Fatal("woken although wall clock was set back")
	}
	e.clk.SetWall(sn.Snooze.Until.Add(time.Second))
	e.tick()
	e.tick()
	if e.item(seq).State != protocol.StateTodo || countKeys(e.notes.keys(), "snooze_due|") != 4 {
		t.Fatalf("state=%s intents=%v", e.item(seq).State, e.notes.keys())
	}
	// 每个意图的 key 都不同（不同的 until）。
	keys := e.notes.keys()
	sorted := slices.Clone(keys)
	slices.Sort(sorted)
	if len(slices.Compact(sorted)) != len(keys) {
		t.Fatalf("duplicate keys: %v", keys)
	}
}

// N-01 补充：没有任何到点时巡检不提交事务（不推进 event_cursor）；有到点时一次巡检只提交一个事务（§18.7）。
func TestN01_TickCommitsOnlyWhenSomethingChanged(t *testing.T) {
	e := newEnv(t, nil)
	e.startup()
	e.tick()
	cur := e.cursor()
	e.awake(5*time.Minute, 5*time.Second)
	if got := e.cursor(); got != cur {
		t.Fatalf("idle ticks advanced cursor %d → %d", cur, got)
	}
	if e.ticker.count() == 0 || e.expirer.count() == 0 {
		t.Fatalf("notify ticker %d, expirer %d calls", e.ticker.count(), e.expirer.count())
	}
	a := e.newItem(protocol.KindSelf, protocol.StateTodo, "a", nil)
	b := e.newItem(protocol.KindSelf, protocol.StateTodo, "b", nil)
	e.snooze(a, protocol.Snooze10m)
	e.snooze(b, protocol.Snooze10m)
	e.clk.Advance(11 * time.Minute)
	cur = e.cursor()
	e.tick()
	if got := e.cursor(); got != cur+1 {
		t.Fatalf("tick waking two items used %d transactions", got-cur)
	}
	if e.item(a).State != protocol.StateTodo || e.item(b).State != protocol.StateTodo {
		t.Fatal("items not woken")
	}
}

// §18.7：一个步骤失败只回滚这一步（通知策略、成果服务尚未实现时，搁置到点照常处理）。
func TestN01_StepFailureIsolated(t *testing.T) {
	e := newEnv(t, nil)
	e.startup()
	e.ticker.err = protocol.ErrNotImplemented("notify.Tick")
	e.expirer.err = errors.New("boom")
	seq := e.newItem(protocol.KindSelf, protocol.StateTodo, "x", nil)
	e.snooze(seq, protocol.Snooze10m)
	e.clk.Advance(11 * time.Minute)
	e.tm.housekept = false
	err := e.tm.Tick(e.ctx)
	if err == nil || !strings.Contains(err.Error(), "notify") || !strings.Contains(err.Error(), "uploads") {
		t.Fatalf("Tick err = %v", err)
	}
	if e.item(seq).State != protocol.StateTodo {
		t.Fatal("snooze not processed when other steps fail")
	}
}

// N-02：remind24 每轮只发一次，跨 7 天后仍不重复；被搁置时不发。
func TestN02_Remind24(t *testing.T) {
	e := newEnv(t, nil)
	e.startup()
	t0 := e.clk.Now()
	seq := e.newItem(protocol.KindTask, protocol.StateAwaitingReview, "周报", func(it *store.Item) {
		it.HolderClientID, it.ExecutorClientID = sp(agentID), sp(agentID)
	})
	snoozed := e.newItem(protocol.KindTask, protocol.StateAwaitingReview, "搁置的", func(it *store.Item) {
		it.HolderClientID, it.ExecutorClientID = sp(agentID), sp(agentID)
	})
	e.snoozeReview(snoozed)

	e.awake(24*time.Hour-time.Minute, 10*time.Minute)
	if n := countKeys(e.notes.keys(), "remind24|"); n != 0 {
		t.Fatalf("reminded before 24h: %v", e.notes.keys())
	}
	e.clk.SetWall(t0.Add(24 * time.Hour))
	e.tick()
	key := "remind24|remind24:" + protocol.FormatItemID(seq) + ":1"
	if got := e.notes.keys(); countKeys(got, "remind24|") != 1 || !slices.Contains(got, key) {
		t.Fatalf("intents = %v, want %s", got, key)
	}
	if it := e.item(seq); it.RemindedRound != 1 || it.State != protocol.StateAwaitingReview {
		t.Fatalf("reminded_round=%d state=%s", it.RemindedRound, it.State)
	}
	// 8 天里每小时巡检一次（期间保留期清理删掉 7 天前的意图记录），不再重复提醒。
	for i := 0; i < 8*24; i++ {
		e.clk.Advance(time.Hour)
		e.tick()
	}
	var left int
	e.read(func(tx store.ReadTx) error {
		ns, err := tx.ListNotifyIntents(store.NotifyQuery{})
		for _, n := range ns {
			if n.Category == protocol.NotifyRemind24 {
				left++
			}
		}
		return err
	})
	if left != 0 {
		t.Fatalf("intent record not purged after 7 days (%d left)", left)
	}
	if n := countKeys(e.notes.keys(), "remind24|"); n != 1 {
		t.Fatalf("reminded again after 7 days: %v", e.notes.keys())
	}
	// 搁置中的事项从不提醒。
	if it := e.item(snoozed); it.RemindedRound != 0 {
		t.Fatalf("snoozed item reminded: %+v", it)
	}
	// 打回后的下一轮再次提交：新一轮满 24 小时再提醒一次。
	e.write(func(tx store.WriteTx) error {
		it, err := tx.Item(seq)
		if err != nil {
			return err
		}
		it.Round, it.StateEnteredAt = 2, e.clk.Now()
		return tx.UpdateItem(it)
	})
	e.awake(25*time.Hour, time.Hour)
	if got := e.notes.keys(); countKeys(got, "remind24|") != 2 || !slices.Contains(got, "remind24|remind24:"+protocol.FormatItemID(seq)+":2") {
		t.Fatalf("round 2 intents = %v", got)
	}
	// 关闭 notify.remind24：不提醒，也不标记。
	e.setSetting(protocol.SettingNotifyRemind24, false)
	off := e.newItem(protocol.KindTask, protocol.StateAwaitingReview, "关掉了", nil)
	e.awake(25*time.Hour, time.Hour)
	if it := e.item(off); it.RemindedRound != 0 || countKeys(e.notes.keys(), "remind24|") != 2 {
		t.Fatalf("reminded with notify.remind24=false")
	}
}

func (e *env) snoozeReview(seq int64) {
	e.t.Helper()
	e.write(func(tx store.WriteTx) error {
		it, err := tx.Item(seq)
		if err != nil {
			return err
		}
		_, err = e.c.Transitions.Snooze(e.ctx, tx, core.Principal{Role: protocol.RoleUI},
			&protocol.ItemsSnoozeParams{ItemID: it.ID(), Option: protocol.SnoozeTomorrow, ExpectedVersion: i64(it.Version)})
		if err != nil {
			return err
		}
		// 让它一直搁置下去（到点远在测试时间之外）。
		it, err = tx.Item(seq)
		if err != nil {
			return err
		}
		far := e.clk.Now().Add(365 * 24 * time.Hour)
		it.Snooze.Until = &far
		return tx.UpdateItem(it)
	})
}

func sp(s string) *string { return &s }

// N-07：离线通知每段只发一次；休眠 8 小时醒来不产生离线通知（只计清醒时间）。N-08：离线不改变事项状态。
func TestN07_OfflineEpisodes(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.newItem(protocol.KindTask, protocol.StateInProgress, "重构登录", func(it *store.Item) {
		it.HolderClientID, it.ExecutorClientID = sp(agentID), sp(agentID)
	})
	before := e.item(seq)
	e.pres.Touch(agentID)
	e.startup()
	if !e.pres.Online(agentID) {
		t.Fatal("agent offline right after touch")
	}
	// 休眠 8 小时：墙钟走了，清醒时间没走。醒来仍在线，没有离线通知。
	e.clk.Sleep(8 * time.Hour)
	e.tick()
	if !e.pres.Online(agentID) || len(e.notes.keys()) != 0 || e.client(agentID).OfflineSince != nil {
		t.Fatalf("after 8h sleep: online=%v intents=%v", e.pres.Online(agentID), e.notes.keys())
	}
	// 清醒运行 offline_after（600s）后离线；再过 offline_alert_minutes（30 分钟）的清醒时间才通知。
	e.awake(10*time.Minute, 5*time.Second)
	if !e.pres.Online(agentID) {
		t.Fatal("offline before offline_after_seconds")
	}
	e.awake(5*time.Second, 5*time.Second)
	if e.pres.Online(agentID) {
		t.Fatal("still online after offline_after_seconds")
	}
	since := e.client(agentID).OfflineSince
	if since == nil {
		t.Fatal("offline_since not recorded")
	}
	// 离线期间又休眠了 8 小时：不计入离线时长。
	e.awake(20*time.Minute, 5*time.Second)
	e.clk.Sleep(8 * time.Hour)
	e.tick()
	if len(e.notes.keys()) != 0 {
		t.Fatalf("notified after 20 awake minutes + sleep: %v", e.notes.keys())
	}
	e.awake(10*time.Minute, 5*time.Second)
	key := "blocked|offline:" + agentID + ":" + protocol.NewTime(*since).String()
	if got := e.notes.keys(); !slices.Equal(got, []string{key}) {
		t.Fatalf("intents = %v, want [%s]", got, key)
	}
	if !e.client(agentID).OfflineNotified {
		t.Fatal("offline_notified not persisted")
	}
	// 同一段离线：继续运行、服务重启，都不再通知。
	e.awake(2*time.Hour, time.Minute)
	e.restart()
	e.startup()
	e.awake(2*time.Hour, time.Minute)
	if got := e.notes.keys(); len(got) != 1 {
		t.Fatalf("notified twice in one episode: %v", got)
	}
	// 重新上线：这一段结束。
	e.pres.Touch(agentID)
	e.tick()
	if c := e.client(agentID); c.OfflineSince != nil || c.OfflineNotified {
		t.Fatalf("episode not closed: %+v", c)
	}
	// tasks.wait 挂起期间一直在线。
	end := e.pres.BeginWait(agentID)
	e.awake(3*time.Hour, time.Minute)
	if !e.pres.Online(agentID) || len(e.notes.keys()) != 1 {
		t.Fatal("waiting agent treated as offline")
	}
	end()
	end() // 幂等
	// 再次离线是新的一段：再通知一次，key 不同。
	e.awake(41*time.Minute, 5*time.Second)
	got := e.notes.keys()
	if len(got) != 2 || got[1] == got[0] || !strings.HasPrefix(got[1], "blocked|offline:"+agentID+":") {
		t.Fatalf("second episode intents = %v", got)
	}
	// N-08：事项状态、版本、持有者都没变。
	after := e.item(seq)
	if after.State != before.State || after.Version != before.Version || *after.HolderClientID != agentID {
		t.Fatalf("item changed by offline detection: %+v", after)
	}
}

// N-07 补充：不持有 in_progress 事项的智能体离线不通知；服务重启后不会因为停机时长立刻刷出离线通知。
func TestN07_OfflineRestartAndIdleAgent(t *testing.T) {
	e := newEnv(t, nil)
	e.pres.Touch(agentID)
	e.startup()
	e.awake(2*time.Hour, time.Minute)
	if len(e.notes.keys()) != 0 {
		t.Fatalf("idle agent notified: %v", e.notes.keys())
	}
	// 持有事项后离线，服务停机 3 天再启动：离线时长从 0 开始按清醒时间计。
	e.newItem(protocol.KindTask, protocol.StateInProgress, "x", func(it *store.Item) { it.HolderClientID = sp(agentID) })
	e.write(func(tx store.WriteTx) error {
		c, err := tx.Client(agentID)
		if err != nil {
			return err
		}
		c.OfflineSince, c.OfflineNotified = nil, false
		return tx.UpdateClient(c)
	})
	e.clk.Sleep(72 * time.Hour)
	e.restart()
	e.startup()
	if e.pres.Online(agentID) {
		t.Fatal("agent unseen for 3 days is online after restart")
	}
	e.awake(29*time.Minute, time.Minute)
	if len(e.notes.keys()) != 0 {
		t.Fatalf("notified right after restart: %v", e.notes.keys())
	}
	e.awake(2*time.Minute, time.Minute)
	if len(e.notes.keys()) != 1 {
		t.Fatalf("intents = %v", e.notes.keys())
	}
	// 关闭 notify.fail：新的一段离线不通知。
	e.pres.Touch(agentID)
	e.tick()
	e.setSetting(protocol.SettingNotifyFail, false)
	e.awake(2*time.Hour, time.Minute)
	if len(e.notes.keys()) != 1 {
		t.Fatalf("notified with notify.fail=false: %v", e.notes.keys())
	}
}

// AM-006 P01-1：Touch 只更新内存；last_seen_at 每个客户端每 15 秒最多落库一次，且不推进 event_cursor。
func TestN07_LastSeenThrottled(t *testing.T) {
	e := newEnv(t, nil)
	w := &countingWriter{inner: e.st.(store.PresenceWriter)}
	e.pres.SetWriter(w)
	e.pres.Touch(agentID)
	e.startup()
	cur := e.cursor()
	for i := 0; i < 60; i++ {
		e.clk.Advance(time.Second)
		e.pres.Touch(agentID)
		e.tick()
	}
	if n := w.n(agentID); n < 3 || n > 5 {
		t.Fatalf("TouchLastSeen called %d times in 60s", n)
	}
	if got := e.cursor(); got != cur {
		t.Fatalf("heartbeat persistence advanced cursor %d → %d", cur, got)
	}
	ls := e.client(agentID).LastSeenAt
	if ls == nil || e.clk.Now().Sub(*ls) > LastSeenWriteInterval+5*time.Second {
		t.Fatalf("last_seen_at = %v, now %v", ls, e.clk.Now())
	}
	// 没有新的活动就不写。
	n := w.n(agentID)
	e.awake(time.Minute, 5*time.Second)
	if w.n(agentID) != n+1 && w.n(agentID) != n {
		t.Fatalf("writes without activity: %d → %d", n, w.n(agentID))
	}
	n = w.n(agentID)
	e.awake(time.Minute, 5*time.Second)
	if w.n(agentID) != n {
		t.Fatalf("writes without activity: %d → %d", n, w.n(agentID))
	}
	// 未知客户端、空 ID 无害。
	e.pres.Touch("")
	if e.pres.Online("") || e.pres.Online("cli_NOPE") {
		t.Fatal("unknown client online")
	}
	e.pres.Touch("cli_NOPE")
	e.awake(time.Minute, 5*time.Second)
}

// D-03：保留期清理删除到期的 done 及其文件，不删任何未闭环事项（I-9）；forever 不删；时钟回拨不重复执行。
func TestD03_Retention(t *testing.T) {
	sh := mustLoc(t, "Asia/Shanghai")
	e := newEnv(t, sh)
	// 2026-12-01 10:00 UTC = 18:00 北京时间。
	now := e.clk.Now()
	day := 24 * time.Hour
	closed := func(ago time.Duration) func(*store.Item) {
		return func(it *store.Item) {
			at := now.Add(-ago)
			r := protocol.CloseAccepted
			it.ClosedAt, it.CloseReason, it.CreatedAt = &at, &r, at.Add(-time.Hour)
		}
	}
	old := e.newItem(protocol.KindTask, protocol.StateDone, "旧的", closed(31*day))
	recent := e.newItem(protocol.KindSelf, protocol.StateDone, "近的", closed(10*day))
	openOld := e.newItem(protocol.KindTask, protocol.StatePending, "老的未闭环", func(it *store.Item) {
		it.CreatedAt = now.Add(-400 * day)
	})
	todoOld := e.newItem(protocol.KindSelf, protocol.StateTodo, "老的待处理", func(it *store.Item) { it.CreatedAt = now.Add(-400 * day) })
	reviewOld := e.newItem(protocol.KindTask, protocol.StateAwaitingReview, "老的待验收", func(it *store.Item) {
		it.CreatedAt, it.StateEnteredAt, it.RemindedRound = now.Add(-400*day), now.Add(-400*day), 1
	})
	file := e.artifactFile(old, "report.txt")

	e.startup() // 启动时执行一次
	for _, s := range []int64{old} {
		if e.exists(s) {
			t.Fatalf("%d not purged", s)
		}
	}
	for _, s := range []int64{recent, openOld, todoOld, reviewOld} {
		if !e.exists(s) {
			t.Fatalf("%d purged (I-9)", s)
		}
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("artifact file not deleted: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(file)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty artifact dir left behind: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "artifacts")); err != nil {
		t.Fatalf("artifacts root removed: %v", err)
	}
	var pending []string
	e.read(func(tx store.ReadTx) error { var err error; pending, err = tx.PendingFileDeletions(); return err })
	if len(pending) != 0 {
		t.Fatalf("file deletions left: %v", pending)
	}
	next := e.nextRetention()
	if want := time.Date(2026, 12, 2, 3, 30, 0, 0, sh); !next.Equal(want) {
		t.Fatalf("next_retention_at = %v, want %v", next.In(sh), want)
	}

	// 现在再出现一条刚到期的 done：只有到下一个 03:30 才删除。
	due := e.newItem(protocol.KindSelf, protocol.StateDone, "刚到期", closed(30*day-time.Hour))
	e.awake(2*time.Hour, 10*time.Minute) // 12-01 20:00 北京时间，仍未到 03:30
	if !e.exists(due) {
		t.Fatal("purged before 03:30")
	}
	e.clk.SetWall(next)
	e.tick()
	if e.exists(due) {
		t.Fatal("not purged at 03:30")
	}
	ran := e.nextRetention()

	// 时钟回拨到当天 03:00：不会再执行一次。
	again := e.newItem(protocol.KindSelf, protocol.StateDone, "回拨后", closed(40*day))
	e.clk.SetWall(next.Add(-30 * time.Minute))
	e.awake(2*time.Hour, 5*time.Minute)
	if !e.exists(again) || !e.nextRetention().Equal(ran) {
		t.Fatalf("retention repeated after clock set back (exists=%v next=%v)", e.exists(again), e.nextRetention())
	}
	// 服务重启也不改变持久化的下次执行时间……（启动时按规定执行一次）
	e.restart()
	e.tick()
	if !e.exists(again) {
		t.Fatal("plain tick after restart ran retention early")
	}

	// forever：不删任何已闭环事项。
	e.setSetting(protocol.SettingPrivacyRetention, "forever")
	ancient := e.newItem(protocol.KindSelf, protocol.StateDone, "很久以前", closed(3000*day))
	e.clk.SetWall(ran)
	e.tick()
	e.startup()
	if !e.exists(ancient) || !e.exists(again) {
		t.Fatal("forever retention deleted done items")
	}
	// 时钟被大幅回拨（超过两天）：不执行，只把下次时间重算到新的“明天 03:30”，避免长期停摆。
	e.clk.SetWall(ran.Add(-30 * day))
	e.tick()
	if got := e.nextRetention(); !got.Equal(NextRetentionAt(e.clk.Now(), sh)) {
		t.Fatalf("next after big rollback = %v", got.In(sh))
	}
}

// §13.3、AM-006 P01-3：作废成果在 OrphanedAt + undo.window_ms + 60 秒之后由成果服务（替身）删除，文件随后被删掉。
func TestD03_OrphanedArtifactsCleanup(t *testing.T) {
	e := newEnv(t, nil)
	e.startup()
	seq := e.newItem(protocol.KindTask, protocol.StatePending, "x", nil)
	file := e.artifactFile(seq, "draft.md")
	e.write(func(tx store.WriteTx) error {
		a, err := tx.Artifact(filepath.Base(file))
		if err != nil {
			return err
		}
		at := e.clk.Now()
		a.State, a.OrphanedAt = store.ArtifactOrphaned, &at
		return tx.UpdateArtifact(a)
	})
	e.awake(60*time.Second, 5*time.Second)
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("deleted inside undo window: %v", err)
	}
	e.awake(2*time.Minute, 5*time.Second)
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphaned artifact file not deleted: %v", err)
	}
	if !e.exists(seq) {
		t.Fatal("item deleted")
	}
	// 数据目录之外的登记不碰文件。
	outside := filepath.Join(t.TempDir(), "keep.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.write(func(tx store.WriteTx) error { return tx.QueueFileDeletion(outside) })
	e.tm.housekept = false
	e.tick()
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("file outside data_dir deleted: %v", err)
	}
}

func (e *env) exists(seq int64) bool {
	e.t.Helper()
	found := true
	e.read(func(tx store.ReadTx) error {
		_, err := tx.Item(seq)
		if errors.Is(err, store.ErrNotFound) {
			found = false
			return nil
		}
		return err
	})
	return found
}

func (e *env) nextRetention() time.Time {
	e.t.Helper()
	var next time.Time
	e.read(func(tx store.ReadTx) error {
		var ok bool
		var err error
		next, ok, err = RetentionSchedule(nil).NextAt(tx)
		if err == nil && !ok {
			err = errors.New("next_retention_at not set")
		}
		return err
	})
	return next
}

// artifactFile 在数据目录里创建一个成果文件并插入记录（P09 的存储布局，§13.3）。
func (e *env) artifactFile(seq int64, name string) string {
	e.t.Helper()
	dir := filepath.Join(e.dir, "artifacts", protocol.FormatItemID(seq), "r1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		e.t.Fatal(err)
	}
	id := "art_" + protocol.FormatItemID(seq) + "-" + name
	path := filepath.Join(dir, id)
	if err := os.WriteFile(path, []byte("hello"), 0o400); err != nil {
		e.t.Fatal(err)
	}
	e.write(func(tx store.WriteTx) error {
		return tx.InsertArtifact(&store.Artifact{ID: id, ItemSeq: seq, Round: 1, ClaimGen: 1, UploaderClientID: agentID, Name: name,
			Size: 5, SHA256: strings.Repeat("0", 64), UTI: "public.plain-text", OpenPolicy: protocol.OpenPreview,
			StoredPath: path, State: store.ArtifactAttached, CreatedAt: e.clk.Now()})
	})
	return path
}

// §18.1：Run 启动时先执行一次（含保留期清理），每个周期巡检，ctx 结束后立即返回。
func TestRunLoopStopsOnCancel(t *testing.T) {
	e := newEnv(t, nil)
	ch := make(chan time.Time)
	e.tm.newTicker = func(d time.Duration) (<-chan time.Time, func()) {
		if d != 5*time.Second {
			t.Errorf("tick interval = %v", d)
		}
		return ch, func() {}
	}
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan error, 1)
	go func() { done <- e.tm.Run(ctx) }()
	ch <- time.Now()
	ch <- time.Now() // 第二次送达说明第一次周期已处理完
	if e.ticker.count() < 2 {
		t.Fatalf("notify ticker calls = %d", e.ticker.count())
	}
	e.read(func(tx store.ReadTx) error {
		if _, ok, err := tx.Meta(store.MetaNextRetentionAt); err != nil || !ok {
			t.Errorf("startup retention did not run: %v", err)
		}
		return nil
	})
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
	// 没有存储时立即报错，不阻塞。
	if err := New(nil, Deps{}).Run(context.Background()); err == nil {
		t.Fatal("Run without core succeeded")
	}
	if err := New(nil, Deps{}).Tick(context.Background()); err == nil {
		t.Fatal("Tick without core succeeded")
	}
}
