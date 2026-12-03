package notify

import (
	"slices"
	"testing"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// N-04 评审补充：系统时间被拨到一周后又改回，摘要按当前时间重新计算下一期，不停摆到墙钟追上。
func TestN04_DigestRepairAfterForwardJump(t *testing.T) {
	e := newP11Env(t, p11Local(0, 10, 30, 0))
	e.pu.setOnline(true)
	e.set(protocol.SettingNotifyDigest, true)
	e.set(protocol.SettingNotifyDigestFreq, DigestHourly)
	e.tick()
	e.at(p11Local(7, 10, 30, 0)) // 错拨到一周后
	e.tick()
	e.at(p11Local(0, 10, 40, 0)) // 改回
	e.tick()
	if got := e.meta(store.MetaNextDigestAt); got != protocol.NewTime(p11Local(0, 11, 0, 0)).String() {
		t.Fatalf("改回后 next_digest_at = %s", got)
	}
	a := e.newItem(protocol.StateAwaitingReview, "合同审阅")
	e.intent(protocol.NotifyReview, a, "review:a", "Alpha 已提交成果，等待你验收")
	e.at(p11Local(0, 11, 0, 0))
	e.tick()
	if got := p11Titles(e.pu.take()); !slices.Equal(got, []string{"1 件成果等待验收"}) {
		t.Fatalf("改回后的摘要 = %v", got)
	}
}

// N-03 评审补充：汇总在推送前进入免打扰，不扣住汇总本身：它代为投递的意图改为 held_dnd，结束时重新汇总。
func TestN03_SummaryHeldAtDNDStart(t *testing.T) {
	e := newP11Env(t, p11Local(0, 21, 50, 0))
	a := e.newItem(protocol.StateAwaitingReview, "合同审阅")
	b := e.newItem(protocol.StateWaitingInput, "接口文档")
	e.intent(protocol.NotifyReview, a, "review:a", "Alpha 已提交成果，等待你验收")
	e.intent(protocol.NotifyInput, b, "input:b", "Alpha 需要你补充信息")
	// 21:59:59 App 连上又立刻断开：离开期间汇总已生成、代为投递 a、b，但没送达（仍为 pending，在推送队列里）。
	e.at(p11Local(0, 21, 59, 59))
	if err := e.pol.OnUIConnect(e.ctx); err != nil {
		t.Fatal(err)
	}
	sums := e.summaries()
	if len(sums) != 1 || sums[0].State != store.IntentPending || e.state("review:a") != store.IntentPushed {
		t.Fatalf("汇总 = %+v", sums)
	}
	// 推送队列在 22:00 才处理到它：已进入免打扰。
	e.at(p11Local(0, 22, 0, 0))
	e.pu.setOnline(true)
	e.flush()
	if len(e.pu.take()) != 0 {
		t.Fatal("免打扰期间推送了汇总")
	}
	if st := e.summaries()[0].State; st != store.IntentDropped {
		t.Fatalf("汇总 = %s, want dropped", st)
	}
	if e.state("review:a") != store.IntentHeldDND || e.state("input:b") != store.IntentHeldDND {
		t.Fatalf("代为投递的意图：%s %s", e.state("review:a"), e.state("input:b"))
	}
	e.at(p11Local(1, 8, 0, 0))
	e.tick()
	got := e.pu.take()
	if len(got) != 1 || got[0].n.Title != "免打扰期间：2 件事项需要你" {
		t.Fatalf("结束汇总 = %+v", got)
	}
	e.ack(got[0].n.ID)
	if e.state("review:a") != store.IntentAcked || e.state("input:b") != store.IntentAcked {
		t.Fatal("确认结束汇总没有确认它覆盖的意图")
	}
}

// N-06 评审补充：汇总创建后过了一会儿才推送；在汇总等待确认（推送不到 60 秒）期间重连，不重判它覆盖的意图。
// 只有 1 条原本就是 pending 的意图时，重连不写库（不空推进 event_cursor）。
func TestN06_LiveSummaryProtectsCovered(t *testing.T) {
	e := newP11Env(t, p11Local(0, 10, 0, 0))
	a := e.newItem(protocol.StateAwaitingReview, "合同审阅")
	b := e.newItem(protocol.StateWaitingInput, "接口文档")
	e.intent(protocol.NotifyReview, a, "review:a", "Alpha 已提交成果，等待你验收")
	e.intent(protocol.NotifyInput, b, "input:b", "Alpha 需要你补充信息")
	if err := e.pol.OnUIConnect(e.ctx); err != nil { // App 不在线：汇总生成但未送达
		t.Fatal(err)
	}
	e.at(p11Local(0, 10, 2, 0))
	e.pu.setOnline(true)
	e.flush() // 2 分钟后才推送出去
	if got := p11Titles(e.pu.take()); !slices.Equal(got, []string{"离开期间：2 件事项需要你"}) {
		t.Fatalf("推送 = %v", got)
	}
	e.at(p11Local(0, 10, 2, 30))
	e.connect()
	if got := e.pu.take(); len(got) != 0 {
		t.Fatalf("汇总等待确认时重判了它覆盖的意图：%v", p11Titles(got))
	}
	e.ack(e.summaries()[0].ID)
	if e.state("review:a") != store.IntentAcked || e.state("input:b") != store.IntentAcked {
		t.Fatal("确认汇总没有确认它覆盖的意图")
	}

	e.pu.setOnline(false)
	c := e.newItem(protocol.StateWaitingInput, "预算表")
	e.intent(protocol.NotifyInput, c, "input:c", "Alpha 需要你补充信息")
	e.flush()
	before := p11Cursor(e)
	e.pu.setOnline(true)
	if err := e.pol.OnUIConnect(e.ctx); err != nil {
		t.Fatal(err)
	}
	got := e.pu.take()
	if len(got) != 1 || got[0].n.ID != e.intents()["input:c"].ID || got[0].seq != before {
		t.Fatalf("单条补推 = %+v（cursor %d）", got, before)
	}
	// 只有标记 pushed 的那一笔写入。
	if after := p11Cursor(e); after != before+1 {
		t.Fatalf("重连写了 %d 笔事务", after-before)
	}
}

func p11Cursor(e *p11Env) int64 {
	var cur int64
	e.read(func(tx store.ReadTx) error { cur = tx.Cursor(); return nil })
	return cur
}

func TestNotifyLateAckAfterSummaryReplacement(t *testing.T) {
	e := newP11Env(t, p11Local(0, 10, 0, 0))
	for _, key := range []string{"review:a", "review:b"} {
		seq := e.newItem(protocol.StateAwaitingReview, key)
		e.intent(protocol.NotifyReview, seq, key, key)
	}
	e.connect()
	first := e.pu.take()[0].n.ID
	e.at(p11Local(0, 10, 1, 0))
	e.connect()
	replacements := e.pu.take()
	if len(replacements) != 1 || replacements[0].n.ID == first {
		t.Fatalf("at ack timeout got %+v", replacements)
	}
	e.ack(first)
	if e.summaries()[0].State != store.IntentDropped || e.state("review:a") != store.IntentPushed {
		t.Fatal("late ack changed superseded summary or its former members")
	}
	e.ack(replacements[0].n.ID)
	if e.state("review:a") != store.IntentAcked || e.state("review:b") != store.IntentAcked {
		t.Fatal("replacement ack did not settle its members")
	}
}

func TestNotifyDigestMissedQuietSlot(t *testing.T) {
	e := newP11Env(t, p11Local(0, 21, 50, 0))
	e.pu.setOnline(true)
	e.set(protocol.SettingNotifyDigestFreq, DigestHourly)
	e.set(protocol.SettingNotifyDigest, true)
	e.tick()
	seq := e.newItem(protocol.StateAwaitingReview, "合同")
	e.intent(protocol.NotifyReview, seq, "review:a", "验收")
	e.at(p11Local(1, 8, 1, 0))
	e.tick()
	if got := p11Titles(e.pu.take()); !slices.Equal(got, []string{"免打扰期间：1 件事项需要你"}) {
		t.Fatalf("after sleeping through DND got %v", got)
	}
}

func TestNotifyDisableDigestWithFrequencyChange(t *testing.T) {
	e := newP11Env(t, p11Local(0, 10, 0, 0))
	e.pu.setOnline(true)
	e.set(protocol.SettingNotifyDigest, true)
	e.tick()
	seq := e.newItem(protocol.StateAwaitingReview, "成果")
	e.intent(protocol.NotifyReview, seq, "review:1", "成果等待验收")
	e.set(protocol.SettingNotifyDigestFreq, DigestHourly)
	e.set(protocol.SettingNotifyDigest, false)
	e.tick()
	if got := p11Titles(e.pu.take()); !slices.Equal(got, []string{"1 件成果等待验收"}) {
		t.Fatalf("first tick after disabling digest got %v", got)
	}
}

func TestNotifyQueueOverflowRetainsNewestBatches(t *testing.T) {
	p := New(nil)
	for cursor := int64(1); cursor <= maxQueuedBatches+1; cursor++ {
		p.OnCommit(store.Commit{Cursor: cursor, Changes: store.ChangeSet{Notifies: []string{"intent"}}})
	}
	if len(p.queue) != maxQueuedBatches {
		t.Fatalf("queue length %d", len(p.queue))
	}
	if p.queue[0].cursor != 2 || p.queue[maxQueuedBatches-1].cursor != maxQueuedBatches+1 {
		t.Fatalf("unexpected retained cursors %d..%d", p.queue[0].cursor, p.queue[maxQueuedBatches-1].cursor)
	}
}
