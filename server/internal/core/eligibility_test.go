package core

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// ---- P07 测试辅助（复用 P03 的 p3Env：真实 store + 可注入时钟） ----

func (e *p3Env) cliSource() string { return protocol.SourceIDCLIPrefix + e.ids["src"] }

func (e *p3Env) route(sourceID, who string, add bool) {
	e.t.Helper()
	e.write(func(tx store.WriteTx) error {
		r := protocol.Route{SourceID: sourceID, ClientID: e.ids[who]}
		if add {
			return tx.AddRoute(r)
		}
		return tx.RemoveRoute(r)
	})
}

func (e *p3Env) eligible(seq int64, who string) bool {
	e.t.Helper()
	var ok bool
	e.read(func(tx store.ReadTx) error {
		it, err := tx.Item(seq)
		if err != nil {
			return err
		}
		ok, err = e.c.Eligibility.Eligible(e.ctx, tx, it, e.agent(who).Client)
		return err
	})
	return ok
}

func (e *p3Env) order(who string) []int64 {
	e.t.Helper()
	var out []int64
	e.read(func(tx store.ReadTx) error {
		items, err := e.c.Eligibility.Order(e.ctx, tx, e.agent(who).Client, 0)
		for _, it := range items {
			out = append(out, it.Seq)
		}
		return err
	})
	return out
}

func (e *p3Env) label(seq int64) string {
	e.t.Helper()
	var s *string
	e.read(func(tx store.ReadTx) error {
		it, err := tx.Item(seq)
		if err != nil {
			return err
		}
		s, err = e.c.Eligibility.Label(e.ctx, tx, it)
		return err
	})
	if s == nil {
		return "<nil>"
	}
	return *s
}

// claimOnce 通过 P07 的 Claims.ClaimOnce 领取（在独立写事务里）。
func (e *p3Env) claimOnce(who string, in *protocol.TasksClaimParams) (*store.Item, string, error) {
	var item *store.Item
	var lease string
	err := e.try(func(tx store.WriteTx) error {
		var err error
		item, lease, err = e.c.Claims.ClaimOnce(e.ctx, tx, e.agent(who), in)
		return err
	})
	return item, lease, err
}

func claimID(seq int64) *protocol.TasksClaimParams {
	s := id(seq)
	return &protocol.TasksClaimParams{TaskID: &s}
}

func claimNext() *protocol.TasksClaimParams { t := true; return &protocol.TasksClaimParams{Next: &t} }

func (e *p3Env) pushOwner(t testing.TB) int64 {
	t.Helper()
	// 快速记录 · 待领取：owner 来源（src_manual）。
	return e.create(protocol.AssignToPool, "")
}

// E-01：有指派时，只有被指派者能领（I-3）。
func TestE01_AssigneeOnly(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToAgent, "beta")
	if e.eligible(seq, "alpha") || !e.eligible(seq, "beta") || e.eligible(seq, "gamma") {
		t.Fatal("assignee rule")
	}
	// 指派优先于路由：来源路由到 alpha，指派给 beta 时仍只有 beta 能领。
	e.route(protocol.SourceIDManual, "alpha", true)
	if e.eligible(seq, "alpha") || !e.eligible(seq, "beta") {
		t.Fatal("assignment must beat routes")
	}
	if _, _, err := e.claimOnce("alpha", claimID(seq)); codeOf(err) != protocol.CodeNotFound {
		// 别人指派的事项对 alpha 不可见（§5.11），claim 也一样返回 NOT_FOUND。
		t.Fatalf("alpha claim: %v", err)
	}
	if _, _, err := e.claimOnce("alpha", claimNext()); codeOf(err) != protocol.CodeNoTaskAvailable {
		t.Fatalf("alpha next: %v", err)
	}
	it, lease, err := e.claimOnce("beta", claimID(seq))
	if err != nil || lease == "" || it.State != protocol.StateInProgress || !strEq(it.HolderClientID, e.ids["beta"]) {
		t.Fatalf("beta claim: %v %+v", err, it)
	}
}

// E-02：有路由时，只有路由里的智能体能领。
func TestE02_RoutesRestrict(t *testing.T) {
	e := newP3(t)
	e.route(protocol.SourceIDManual, "alpha", true)
	e.route(protocol.SourceIDManual, "gamma", true)
	seq := e.pushOwner(t)
	if !e.eligible(seq, "alpha") || e.eligible(seq, "beta") || !e.eligible(seq, "gamma") {
		t.Fatal("route rule")
	}
	if _, _, err := e.claimOnce("beta", claimID(seq)); codeOf(err) != protocol.CodeNotFound {
		t.Fatalf("beta: %v", err)
	}
	src := e.cliSource()
	e.route(src, "beta", true)
	third, err := e.push(protocol.KindTask, "r1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if e.eligible(third, "alpha") || !e.eligible(third, "beta") {
		t.Fatal("third-party with route")
	}
	if _, _, err := e.claimOnce("beta", claimID(third)); err != nil {
		t.Fatalf("beta claim routed: %v", err)
	}
}

// E-03：没有路由时，owner 事项谁都能领，third_party 事项谁都不能自动领（I-11、D-38）。
func TestE03_ThirdPartyNeedsRoute(t *testing.T) {
	e := newP3(t)
	own := e.pushOwner(t)
	third, err := e.push(protocol.KindTask, "r1", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{"alpha", "beta", "gamma"} {
		if !e.eligible(own, who) {
			t.Fatalf("owner item not eligible for %s", who)
		}
		if e.eligible(third, who) {
			t.Fatalf("third-party item eligible for %s", who)
		}
	}
	if got := e.order("alpha"); !slices.Equal(got, []int64{own}) {
		t.Fatalf("order = %v", got)
	}
	if _, _, err := e.claimOnce("alpha", claimID(third)); codeOf(err) != protocol.CodeNotFound {
		t.Fatalf("third-party claim: %v", err)
	}
	// 手动指派后才可领（D-38）。
	if err := e.assign(third, "alpha"); err != nil {
		t.Fatal(err)
	}
	if !e.eligible(third, "alpha") || e.eligible(third, "beta") {
		t.Fatal("third-party after assign")
	}
	// 非智能体、未批准的智能体永远没有资格。
	e.read(func(tx store.ReadTx) error {
		it, _ := tx.Item(own)
		src, _ := tx.Client(e.ids["src"])
		pend := *e.agent("gamma").Client
		pend.State = protocol.ClientPending
		for _, cl := range []*store.Client{src, &pend, nil} {
			if ok, err := e.c.Eligibility.Eligible(e.ctx, tx, it, cl); ok || err != nil {
				t.Errorf("eligible for %+v: %v %v", cl, ok, err)
			}
		}
		return nil
	})
}

// E-04：领取顺序为返工 > 指派 > 先来先领 > seq（§5.8）。
func TestE04_ClaimOrder(t *testing.T) {
	e := newP3(t)
	// 先来的公共事项（created_at 最早）。
	pool1 := e.pushOwner(t)
	e.clk.Advance(time.Minute)
	pool2 := e.pushOwner(t)
	e.clk.Advance(time.Minute)
	assigned := e.create(protocol.AssignToAgent, "alpha")
	e.clk.Advance(time.Minute)
	// 返工：alpha 领取、提交，被打回 → round=2、指派给 alpha。
	rework := e.create(protocol.AssignToAgent, "alpha")
	l := e.claim(rework, "alpha")
	if err := e.submit(rework, "alpha", l); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(time.Minute)
	if err := e.reject(rework, "再改改"); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(time.Minute)
	assigned2 := e.create(protocol.AssignToAgent, "alpha")
	// 同一 created_at 的两件公共事项按 seq。
	pool3 := e.pushOwner(t)
	pool4 := e.pushOwner(t)
	want := []int64{rework, assigned, assigned2, pool1, pool2, pool3, pool4}
	if got := e.order("alpha"); !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	// 指派档按 state_entered_at 升序：把 assigned 改派给 beta 再改回，它就排到 assigned2 之后。
	e.clk.Advance(time.Minute)
	if err := e.assign(assigned, "beta"); err != nil {
		t.Fatal(err)
	}
	if err := e.assign(assigned, "alpha"); err != nil {
		t.Fatal(err)
	}
	// 改派不改变 state（pending → pending），state_entered_at 不变：顺序保持。
	if got := e.order("alpha"); !slices.Equal(got, want) {
		t.Fatalf("order after reassign = %v, want %v", got, want)
	}
	// beta 看不到指派给 alpha 的。
	if got := e.order("beta"); !slices.Equal(got, []int64{pool1, pool2, pool3, pool4}) {
		t.Fatalf("beta order = %v", got)
	}
	// next 按顺序逐件领取。
	for _, w := range want {
		it, _, err := e.claimOnce("alpha", claimNext())
		if err != nil || it.Seq != w {
			t.Fatalf("next = %v %v, want %d", it, err, w)
		}
	}
	if _, _, err := e.claimOnce("alpha", claimNext()); codeOf(err) != protocol.CodeNoTaskAvailable {
		t.Fatalf("empty next: %v", err)
	}
}

// E-06：改动路由立即影响现有事项的资格（资格在领取时实时计算，§10）。
func TestE06_RouteChangeImmediate(t *testing.T) {
	e := newP3(t)
	seq := e.pushOwner(t)
	if !e.eligible(seq, "beta") || e.label(seq) != LabelOpen {
		t.Fatal("initial")
	}
	e.route(protocol.SourceIDManual, "alpha", true)
	if e.eligible(seq, "beta") || !e.eligible(seq, "alpha") || e.label(seq) != "等待 Alpha 领取" {
		t.Fatalf("after add: label %q", e.label(seq))
	}
	if _, _, err := e.claimOnce("beta", claimNext()); codeOf(err) != protocol.CodeNoTaskAvailable {
		t.Fatalf("beta next: %v", err)
	}
	e.route(protocol.SourceIDManual, "alpha", false)
	if !e.eligible(seq, "beta") {
		t.Fatal("after remove")
	}
	third, _ := e.push(protocol.KindTask, "r1", nil)
	if e.eligible(third, "beta") {
		t.Fatal("third-party")
	}
	e.route(e.cliSource(), "beta", true)
	if !e.eligible(third, "beta") {
		t.Fatal("third-party after route")
	}
	if _, _, err := e.claimOnce("beta", claimID(third)); err != nil {
		t.Fatal(err)
	}
}

// E-07：eligibility_label 的七种文案（§5.8 表格，按顺序取第一个成立的）。
func TestE07_EligibilityLabels(t *testing.T) {
	e := newP3(t)
	pool := e.pushOwner(t)
	third, _ := e.push(protocol.KindTask, "r1", nil)
	assigned := e.create(protocol.AssignToAgent, "beta")
	rework := e.create(protocol.AssignToAgent, "alpha")
	l := e.claim(rework, "alpha")
	_ = e.submit(rework, "alpha", l)
	_ = e.reject(rework, "重做")
	routed, _ := e.push(protocol.KindTask, "r2", nil)

	if got := e.label(pool); got != "等待领取" {
		t.Errorf("open: %q", got)
	}
	if got := e.label(third); got != "等待你指派" {
		t.Errorf("need assign: %q", got)
	}
	if got := e.label(assigned); got != "等待 Beta 领取" {
		t.Errorf("assigned: %q", got)
	}
	if got := e.label(rework); got != "等待 Alpha 返工" {
		t.Errorf("rework: %q", got)
	}
	e.route(e.cliSource(), "gamma", true)
	e.route(e.cliSource(), "alpha", true)
	if got := e.label(routed); got != "等待 Alpha、Gamma 领取" {
		t.Errorf("routes: %q", got)
	}
	// 非 pending 没有 label。
	if got := e.label(rework); got == "<nil>" {
		t.Error("rework is pending")
	}
	e.claim(assigned, "beta")
	if got := e.label(assigned); got != "<nil>" {
		t.Errorf("in_progress label = %q", got)
	}
	// 暂无可领取的智能体：没有任何已批准的智能体。
	e.write(func(tx store.WriteTx) error {
		for _, n := range []string{"alpha", "beta", "gamma"} {
			cl, _ := tx.Client(e.ids[n])
			cl.State = protocol.ClientRejected
			if err := tx.UpdateClient(cl); err != nil {
				return err
			}
		}
		return nil
	})
	if got := e.label(pool); got != "暂无可领取的智能体" {
		t.Errorf("no agent: %q", got)
	}
	// 服务暂停时一律「服务已暂停领取」。
	e.setSetting(protocol.SettingServiceAccepting, false)
	for _, s := range []int64{pool, third, rework, routed} {
		if got := e.label(s); got != "服务已暂停领取" {
			t.Errorf("paused %d: %q", s, got)
		}
	}
	// ItemView 的 eligibility_label 走同一实现（P03 Views 委托）。
	e.read(func(tx store.ReadTx) error {
		it, _ := tx.Item(pool)
		v, err := e.c.Views.ItemView(e.ctx, tx, it, false)
		if err != nil || v.EligibilityLabel == nil || *v.EligibilityLabel != "服务已暂停领取" {
			t.Errorf("item view label: %v %v", v.EligibilityLabel, err)
		}
		return err
	})
}

// E-08：自登记事项不参与路由；测试事项（debug.test_item）不建事项，资格计算与真实事项一致。
func TestE08_TrackedAndTestItem(t *testing.T) {
	e := newP3(t)
	e.route(protocol.SourceIDManual, "beta", true)
	e.route(e.cliSource(), "gamma", true)
	// alpha 自登记，再释放：事项回到 pending，trust=agent、source_id 为空，路由不影响它。
	var seq int64
	var lease string
	e.write(func(tx store.WriteTx) error {
		it, l, err := e.c.Transitions.Track(e.ctx, tx, e.agent("alpha"), &protocol.TasksTrackParams{Title: "改代码"})
		seq, lease = it.Seq, l
		return err
	})
	if err := e.release(seq, "alpha", lease, ""); err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{"alpha", "beta", "gamma"} {
		if !e.eligible(seq, who) {
			t.Fatalf("tracked item not eligible for %s", who)
		}
	}
	if got := e.label(seq); got != LabelOpen {
		t.Fatalf("tracked label %q", got)
	}

	countItems := func() int {
		var n int
		e.read(func(tx store.ReadTx) error {
			items, err := tx.ListItems(store.ItemQuery{})
			n = len(items)
			return err
		})
		return n
	}
	before := countItems()
	test := func(src string) *protocol.DebugTestItemResult {
		t.Helper()
		var r *protocol.DebugTestItemResult
		e.read(func(tx store.ReadTx) error {
			var err error
			r, err = e.c.Eligibility.TestItem(e.ctx, tx, src)
			return err
		})
		return r
	}
	names := func(r *protocol.DebugTestItemResult) []string {
		var out []string
		for _, c := range r.Eligible {
			out = append(out, c.Name)
		}
		return out
	}
	// 有路由：与真实事项一致，只有路由里的智能体。
	r := test(protocol.SourceIDManual)
	if !slices.Equal(names(r), []string{"beta"}) || r.Label != "新消息会路由给 Beta" {
		t.Fatalf("manual routed: %+v", r)
	}
	real := e.pushOwner(t)
	if !e.eligible(real, "beta") || e.eligible(real, "alpha") {
		t.Fatal("real manual item differs")
	}
	before++
	r = test(e.cliSource())
	if !slices.Equal(names(r), []string{"gamma"}) || r.Label != "新消息会路由给 Gamma" {
		t.Fatalf("cli routed: %+v", r)
	}
	// 没有路由：owner 来源谁都能领；第三方来源谁都不能。
	e.route(protocol.SourceIDManual, "beta", false)
	e.route(e.cliSource(), "gamma", false)
	r = test(protocol.SourceIDManual)
	if len(r.Eligible) != 3 || r.Label != "这个来源没有指定路由，任一智能体都可领取" {
		t.Fatalf("manual open: %+v", r)
	}
	r = test(e.cliSource())
	if len(r.Eligible) != 0 || r.Label != "这个来源没有指定路由，消息会等你指派" {
		t.Fatalf("cli open: %+v", r)
	}
	third, _ := e.push(protocol.KindTask, "x", nil)
	if e.eligible(third, "alpha") {
		t.Fatal("real third-party item differs")
	}
	before++
	if got := countItems(); got != before {
		t.Fatalf("test_item created items: %d != %d", got, before)
	}
	// 不存在的来源。
	e.read(func(tx store.ReadTx) error {
		_, err := e.c.Eligibility.TestItem(e.ctx, tx, "src_nope")
		wantCode(t, err, protocol.CodeNotFound)
		return nil
	})
}

// E-09：可以越过路由指派任意已批准的智能体（T4）。
func TestE09_AssignBeyondRoutes(t *testing.T) {
	e := newP3(t)
	e.route(protocol.SourceIDManual, "alpha", true)
	seq := e.pushOwner(t)
	if e.eligible(seq, "gamma") {
		t.Fatal("gamma outside route")
	}
	if err := e.assign(seq, "gamma"); err != nil {
		t.Fatal(err)
	}
	if !e.eligible(seq, "gamma") || e.eligible(seq, "alpha") {
		t.Fatal("assignment beyond routes")
	}
	if got := e.label(seq); got != "等待 Gamma 领取" {
		t.Fatalf("label %q", got)
	}
	if _, _, err := e.claimOnce("gamma", claimNext()); err != nil {
		t.Fatal(err)
	}
}

// ClaimOnce 的错误优先级与持有者再领取（§18.3、§5.10、AM-002 P00-01）。
func TestE_ClaimOnceBranches(t *testing.T) {
	e := newP3(t)
	seq := e.pushOwner(t)
	it, lease, err := e.claimOnce("alpha", claimID(seq))
	if err != nil {
		t.Fatal(err)
	}
	gen := it.ClaimGen
	// 持有者带匹配的 lease 再次 claim：原样返回同一租约，不改代数。
	in := claimID(seq)
	in.Lease = &lease
	it2, l2, err := e.claimOnce("alpha", in)
	if err != nil || l2 != lease || it2.ClaimGen != gen {
		t.Fatalf("holder reclaim: %v %q gen %d", err, l2, it2.ClaimGen)
	}
	// 不带 lease 或 lease 不匹配：已被领取。
	if _, _, err := e.claimOnce("alpha", claimID(seq)); codeOf(err) != protocol.CodeTaskAlreadyClaimed {
		t.Fatalf("no lease: %v", err)
	}
	bad := "nope"
	in.Lease = &bad
	if _, _, err := e.claimOnce("alpha", in); codeOf(err) != protocol.CodeTaskAlreadyClaimed {
		t.Fatalf("bad lease: %v", err)
	}
	// 别人看不到 → NOT_FOUND（§5.11）。
	if _, _, err := e.claimOnce("beta", claimID(seq)); codeOf(err) != protocol.CodeNotFound {
		t.Fatalf("beta: %v", err)
	}
	// 接手：旧租约以 taken_over 结束，新租约生效。
	tk := claimID(seq)
	yes := true
	tk.Takeover = &yes
	_, l3, err := e.claimOnce("alpha", tk)
	if err != nil || l3 == "" || l3 == lease {
		t.Fatalf("takeover: %v", err)
	}
	if r := e.leaseByToken(seq, lease); r.EndReason == nil || *r.EndReason != protocol.LeaseTakenOver {
		t.Fatalf("old lease %+v", r)
	}
	// 暂停：claim 被拦截，接手不受影响（§5.4）。
	e.setSetting(protocol.SettingServiceAccepting, false)
	if _, _, err := e.claimOnce("alpha", claimNext()); codeOf(err) != protocol.CodeServicePaused {
		t.Fatalf("paused next: %v", err)
	}
	if _, _, err := e.claimOnce("alpha", tk); err != nil {
		t.Fatalf("paused takeover: %v", err)
	}
	// 暂停时看不到的事项仍是 NOT_FOUND（第 7 级先于第 8 级）。
	if _, _, err := e.claimOnce("beta", claimID(seq)); codeOf(err) != protocol.CodeNotFound {
		t.Fatalf("paused invisible: %v", err)
	}
	e.setSetting(protocol.SettingServiceAccepting, true)
	// 曾经持有、释放后被改派给别人：凭旧租约仍可见（§5.11），但没有资格 → NOT_ELIGIBLE。
	_, curTok, err := e.claimOnce("alpha", tk)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.release(seq, "alpha", curTok, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.assign(seq, "beta"); err != nil {
		t.Fatal(err)
	}
	in2 := claimID(seq)
	in2.Lease = &curTok
	if _, _, err := e.claimOnce("alpha", in2); codeOf(err) != protocol.CodeNotEligible {
		t.Fatalf("not eligible: %v", err)
	}
	// 等待验收、已闭环的事项：执行者可见，不可领取。
	done := e.pushOwner(t)
	l4 := e.claim(done, "gamma")
	_ = e.submit(done, "gamma", l4)
	if _, _, err := e.claimOnce("gamma", claimID(done)); codeOf(err) != protocol.CodeTaskAlreadyClaimed {
		t.Fatalf("awaiting review (holder kept, I-2): %v", err)
	}
	if err := e.uiAct(done, e.c.Transitions.Accept); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.claimOnce("gamma", claimID(done)); codeOf(err) != protocol.CodeTaskNotClaimable {
		t.Fatalf("done: %v", err)
	}
	// 已被移除的智能体（阻塞调用期间）：UNAUTHENTICATED。
	p := e.agent("gamma")
	e.write(func(tx store.WriteTx) error {
		cl, _ := tx.Client(e.ids["gamma"])
		cl.State = protocol.ClientRemoved
		return tx.UpdateClient(cl)
	})
	err = e.try(func(tx store.WriteTx) error {
		_, _, err := e.c.Claims.ClaimOnce(context.Background(), tx, p, claimNext())
		return err
	})
	wantCode(t, err, protocol.CodeUnauthenticated)
}
