package core

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func (e *p3Env) canSee(seq int64, who, lease string) bool {
	e.t.Helper()
	var ok bool
	e.read(func(tx store.ReadTx) error {
		it, err := tx.Item(seq)
		if err != nil {
			return err
		}
		ok, err = e.c.Visibility.CanSee(e.ctx, tx, e.agent(who), it, lease)
		return err
	})
	return ok
}

// §5.11 的五个条件，以及 self/wait/alert 永远不可见。
func TestVisibility_Rules(t *testing.T) {
	e := newP3(t)
	pool := e.create(protocol.AssignToPool, "")          // owner、无路由：eligible → 都能看到
	assigned := e.create(protocol.AssignToAgent, "beta") // 指派给 beta
	third, _ := e.push(protocol.KindTask, "t1", nil)     // third_party、无路由：谁都看不到
	self := e.create(protocol.AssignToSelf, "")
	held := e.create(protocol.AssignToPool, "")
	lh := e.claim(held, "alpha")
	cases := []struct {
		seq   int64
		who   string
		lease string
		want  bool
	}{
		{pool, "alpha", "", true}, {pool, "gamma", "", true},
		{assigned, "beta", "", true}, {assigned, "alpha", "", false},
		{third, "alpha", "", false},
		{self, "alpha", "", false},
		{held, "alpha", "", true}, {held, "beta", "", false}, {held, "beta", lh, false},
	}
	for i, c := range cases {
		if got := e.canSee(c.seq, c.who, c.lease); got != c.want {
			t.Errorf("case %d: canSee(%d,%s) = %v, want %v", i, c.seq, c.who, got, c.want)
		}
	}
	// 路由：third_party 事项只有路由里的智能体能看到（E-02 的可见性部分）。
	e.write(func(tx store.WriteTx) error {
		return tx.AddRoute(protocol.Route{SourceID: protocol.SourceIDCLIPrefix + e.ids["src"], ClientID: e.ids["gamma"]})
	})
	if !e.canSee(third, "gamma", "") || e.canSee(third, "alpha", "") {
		t.Fatal("route visibility")
	}
	// 执行者在 awaiting_review、done 时能看到；释放后只凭曾经的租约能看到。
	_ = e.submit(held, "alpha", lh)
	_ = e.reject(held, "改")
	_ = e.assign(held, "beta")
	if e.canSee(held, "alpha", "") {
		t.Fatal("executor sees pending item assigned to someone else")
	}
	if !e.canSee(held, "alpha", lh) {
		t.Fatal("former lease should keep visibility")
	}
	lb := e.claim(held, "beta")
	_ = e.submit(held, "beta", lb)
	if !e.canSee(held, "beta", "") {
		t.Fatal("executor cannot see awaiting_review")
	}
	_ = e.uiAct(held, e.c.Transitions.Accept)
	if !e.canSee(held, "beta", "") {
		t.Fatal("executor cannot see done")
	}
	// ui 看到全部；source 看不到。
	e.read(func(tx store.ReadTx) error {
		it, _ := tx.Item(self)
		if ok, _ := e.c.Visibility.CanSee(e.ctx, tx, e.ui(), it, ""); !ok {
			t.Error("ui cannot see")
		}
		if ok, _ := e.c.Visibility.CanSee(e.ctx, tx, e.source(), it, ""); ok {
			t.Error("source can see")
		}
		return nil
	})
}

func TestVisibility_GetVisibleIDForms(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	self := e.create(protocol.AssignToSelf, "")
	e.read(func(tx store.ReadTx) error {
		for _, s := range []string{"task_1", "task_001", "1"} {
			it, err := e.c.Visibility.GetVisible(e.ctx, tx, e.agent("alpha"), s, "")
			if err != nil || it.Seq != seq {
				t.Errorf("%s: %v", s, err)
			}
		}
		_, err := e.c.Visibility.GetVisible(e.ctx, tx, e.agent("alpha"), "task_x", "")
		wantCode(t, err, protocol.CodeBadRequest)
		_, err = e.c.Visibility.GetVisible(e.ctx, tx, e.agent("alpha"), "task_999", "")
		wantCode(t, err, protocol.CodeNotFound)
		_, err = e.c.Visibility.GetVisible(e.ctx, tx, e.agent("alpha"), id(self), "")
		wantCode(t, err, protocol.CodeNotFound) // 存在但看不到，也是 NOT_FOUND
		return nil
	})
}

// ---- 视图投影（§6.4） ----

func TestViews_ItemView(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	for round := 1; round <= 4; round++ {
		l := e.claim(seq, "alpha")
		if round == 4 {
			_ = e.plan(seq, "alpha", l, "a", "b")
			_ = e.ask(seq, "alpha", l)
			break
		}
		e.addArtifact(seq, "alpha", "art_r"+string(rune('0'+round)))
		_ = e.submit(seq, "alpha", l, "art_r"+string(rune('0'+round)))
		_ = e.reject(seq, "再来")
	}
	var iv, ivTL protocol.ItemView
	e.read(func(tx store.ReadTx) error {
		it, _ := tx.Item(seq)
		var err error
		if iv, err = e.c.Views.ItemView(e.ctx, tx, it, false); err != nil {
			return err
		}
		ivTL, err = e.c.Views.ItemView(e.ctx, tx, it, true)
		return err
	})
	if iv.ID != "task_001" || iv.Group != protocol.GroupNeed || iv.State != protocol.StateWaitingInput || iv.Round != 4 ||
		iv.Holder == nil || iv.Holder.Name != "alpha" || iv.Executor == nil || iv.Question == nil || iv.Question.Seq != 1 ||
		len(iv.Plan) != 2 || iv.Timeline != nil || iv.EligibilityLabel != nil {
		t.Fatalf("item view = %+v", iv)
	}
	if len(iv.Submissions) != 3 || iv.Submissions[0].Round != 3 || iv.Submissions[2].Round != 1 ||
		len(iv.Submissions[0].Artifacts) != 1 || iv.Submissions[0].Artifacts[0].ID != "art_r3" || iv.Submissions[0].By.Name != "alpha" {
		t.Fatalf("submissions = %+v", iv.Submissions)
	}
	if ivTL.Timeline == nil || len(*ivTL.Timeline) != len(e.timeline(seq)) {
		t.Fatal("timeline missing in items.get view")
	}
	// 序列化：必填数组不为 null；timeline 缺省时省略。
	b, _ := json.Marshal(iv)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if _, ok := m["timeline"]; ok {
		t.Fatal("timeline present without withTimeline")
	}
	// 搁置视图与 pending 的 eligibility_label（第 1 波为中性实现 → null）。
	s2 := e.create(protocol.AssignToSelf, "")
	_ = e.snooze(s2, protocol.Snooze10m)
	e.read(func(tx store.ReadTx) error {
		it, _ := tx.Item(s2)
		v, err := e.c.Views.ItemView(e.ctx, tx, it, false)
		if err != nil || v.Group != protocol.GroupLater || v.Snooze == nil || v.Snooze.ResumeState != protocol.StateTodo ||
			v.Snooze.Option == nil || *v.Snooze.Option != protocol.Snooze10m || v.Snooze.Until == nil {
			t.Errorf("snoozed view = %+v", v)
		}
		return err
	})
}

// eligibility_label 来自 Eligibility.Label（P07）：只对 pending 调用。
type p3LabelElig struct {
	stubEligibility
	f func(*store.Item) *string
}

func (l p3LabelElig) Label(_ context.Context, _ store.ReadTx, it *store.Item) (*string, error) {
	return l.f(it), nil
}

func TestViews_EligibilityLabelDelegates(t *testing.T) {
	e := newP3(t)
	calls := 0
	e.c.Eligibility = p3LabelElig{f: func(it *store.Item) *string { calls++; s := "等待领取"; return &s }}
	seq := e.create(protocol.AssignToPool, "")
	self := e.create(protocol.AssignToSelf, "")
	e.read(func(tx store.ReadTx) error {
		it, _ := tx.Item(seq)
		v, _ := e.c.Views.ItemView(e.ctx, tx, it, false)
		if v.EligibilityLabel == nil || *v.EligibilityLabel != "等待领取" {
			t.Errorf("label = %v", v.EligibilityLabel)
		}
		it2, _ := tx.Item(self)
		v2, _ := e.c.Views.ItemView(e.ctx, tx, it2, false)
		if v2.EligibilityLabel != nil {
			t.Error("label on non-pending")
		}
		return nil
	})
	if calls != 1 {
		t.Fatalf("Label calls = %d", calls)
	}
}

func TestViews_TaskView(t *testing.T) {
	e := newP3(t)
	third, _ := e.push(protocol.KindTask, "tv", sp(e.ids["alpha"]))
	l := e.claim(third, "alpha")
	_ = e.ask(third, "alpha", l)
	_ = e.answer(third)
	var tv, tvB protocol.TaskView
	e.read(func(tx store.ReadTx) error {
		it, _ := tx.Item(third)
		tv, _ = e.c.Views.TaskView(e.ctx, tx, it, e.agent("alpha"))
		tvB, _ = e.c.Views.TaskView(e.ctx, tx, it, e.agent("beta"))
		return nil
	})
	if !slices.Equal([]protocol.UntrustedField(tv.UntrustedFields), []protocol.UntrustedField{protocol.UntrustedTitle,
		protocol.UntrustedSummary, protocol.UntrustedSenderLabel}) {
		t.Fatalf("untrusted = %v", tv.UntrustedFields)
	}
	if tv.Assignee == nil || *tv.Assignee != "alpha" || !tv.HeldByMe || tvB.HeldByMe || len(tv.Exchanges) != 1 ||
		tv.Exchanges[0].Answer == nil || tv.PreviousSubmission != nil || tv.Origin.SourceType != "cli" ||
		tv.Origin.Trust != protocol.TrustThirdParty {
		t.Fatalf("task view = %+v", tv)
	}
	// 快速记录：标题可信。
	own := e.create(protocol.AssignToPool, "")
	e.read(func(tx store.ReadTx) error {
		it, _ := tx.Item(own)
		v, _ := e.c.Views.TaskView(e.ctx, tx, it, e.agent("alpha"))
		if len(v.UntrustedFields) != 0 {
			t.Errorf("owner untrusted = %v", v.UntrustedFields)
		}
		b, _ := json.Marshal(v)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		if m["untrusted_fields"] == nil || m["exchanges"] == nil || m["plan"] == nil {
			t.Errorf("required arrays serialized as null: %s", b)
		}
		return nil
	})
}

func TestViews_ClientAndSource(t *testing.T) {
	e := newP3(t)
	a := e.create(protocol.AssignToPool, "")
	b := e.create(protocol.AssignToPool, "")
	la := e.claim(a, "alpha")
	e.claim(b, "alpha")
	_ = e.submit(a, "alpha", la)
	var trackedSeq int64
	var trackedLease string
	e.write(func(tx store.WriteTx) error {
		it, lease, err := e.c.Transitions.Track(e.ctx, tx, e.agent("alpha"), &protocol.TasksTrackParams{Title: "自登记"})
		if err != nil {
			return err
		}
		trackedSeq, trackedLease = it.Seq, lease
		return err
	})
	if err := e.ask(trackedSeq, "alpha", trackedLease); err != nil {
		t.Fatal(err)
	}
	if err := e.snooze(trackedSeq, protocol.Snooze10m); err != nil {
		t.Fatal(err)
	}
	e.read(func(tx store.ReadTx) error {
		cl, _ := tx.Client(e.ids["alpha"])
		cv, err := e.c.Views.ClientView(e.ctx, tx, cl)
		if err != nil || cv.HeldCount != 3 || cv.TrackedOpenCount != 1 || cv.Online == nil || *cv.Online ||
			cv.State != protocol.ClientViewStateApproved || cv.ApprovedAt == nil {
			t.Errorf("client view = %+v %v", cv, err)
		}
		sc, _ := tx.Client(e.ids["src"])
		sv, _ := e.c.Views.ClientView(e.ctx, tx, sc)
		if sv.Online != nil || sv.Kind != protocol.ClientSource {
			t.Errorf("source client view = %+v", sv)
		}
		ref, _ := e.c.Views.ClientRef(e.ctx, tx, "cli_gone")
		if ref == nil || !ref.Removed {
			t.Errorf("missing ref = %+v", ref)
		}
		if r, _ := e.c.Views.ClientRef(e.ctx, tx, ""); r != nil {
			t.Error("empty ref not nil")
		}
		return nil
	})
	e.write(func(tx store.WriteTx) error {
		return tx.UpsertSource(&store.Source{ID: protocol.SourceIDFeishu, Type: protocol.SourceTypeFeishu, DisplayName: "飞书",
			Letter: "飞", Status: protocol.SourceUnconfigured, StatusSince: p3T0,
			Config: protocol.Object{"app_id": "cli_a1", "secret_set": true, "bot_name": "回环", "app_secret": "LEAK", "nested": []any{protocol.Object{"api_Token": "LEAK", "public": "ok"}}}})
	})
	e.read(func(tx store.ReadTx) error {
		s, _ := tx.Source(protocol.SourceIDFeishu)
		sv, err := e.c.Views.SourceView(e.ctx, tx, s)
		if err != nil || sv.Routable || sv.Feishu == nil || sv.Feishu.AppID == nil || *sv.Feishu.AppID != "cli_a1" ||
			!sv.Feishu.SecretSet || sv.Feishu.OwnerLabel != nil || sv.Config["app_secret"] != nil {
			t.Errorf("feishu view = %+v %+v", sv, sv.Feishu)
		}
		nested := sv.Config["nested"].([]any)[0].(protocol.Object)
		if _, ok := sv.Config["secret_set"]; ok || len(nested) != 1 || nested["public"] != "ok" {
			t.Fatalf("unexpected public config %#v", sv.Config)
		}
		m, _ := tx.Source(protocol.SourceIDManual)
		mv, _ := e.c.Views.SourceView(e.ctx, tx, m)
		if !mv.Routable || mv.Feishu != nil || mv.Type != protocol.SourceViewTypeManual {
			t.Errorf("manual view = %+v", mv)
		}
		svc, err := e.c.Views.ServiceView(e.ctx, tx)
		if err != nil || !svc.Accepting || svc.Mode != protocol.ModeNormal || svc.ServerVersion != "test" {
			t.Errorf("service = %+v", svc)
		}
		return nil
	})
}

// ---- P-03：§5.10 第 7–14 级（每组同时触发两种错误，断言返回优先级高的） ----

func TestP03_ErrorPrecedenceLevels7to14(t *testing.T) {
	e := newP3(t)
	// 准备：alpha 持有 heldA；beta 被指派 assignedB；reviewA 已提交（租约 submitted）。
	heldA := e.create(protocol.AssignToPool, "")
	leaseA := e.claim(heldA, "alpha")
	assignedB := e.create(protocol.AssignToAgent, "beta")
	reviewA := e.create(protocol.AssignToPool, "")
	leaseR := e.claim(reviewA, "alpha")
	_ = e.submit(reviewA, "alpha", leaseR)
	self := e.create(protocol.AssignToSelf, "")
	stale := e.item(reviewA).Version - 1

	cases := []struct {
		name string
		run  func() error
		want protocol.ErrorCode
	}{
		// 第 5 级 vs 第 7 级：缺 lease 先于看不到。
		{"5>7 missing lease on invisible", func() error { return e.update(assignedB, "alpha", "", "x") }, protocol.CodeBadRequest},
		// 第 7 级 vs 第 10 级：看不到的事项 + 伪造租约。
		{"7>10 invisible+bad lease", func() error { return e.update(assignedB, "alpha", "forged", "x") }, protocol.CodeNotFound},
		// 第 7 级 vs 第 12 级：self 类对智能体不可见，虽然状态也不对。
		{"7>12 self item", func() error { return e.plan(self, "alpha", "forged", "a") }, protocol.CodeNotFound},
		// 第 7 级 vs 第 13 级：看不到 + 非法成果。
		{"7>13 invisible+artifact", func() error { return e.submit(assignedB, "alpha", "forged", "art_none") }, protocol.CodeNotFound},
		// 第 7 级（UI）：不存在的事项 + 过期版本。
		{"7>12 ui missing item", func() error {
			return e.do(func(tx store.WriteTx) (*store.Item, error) {
				return e.c.Transitions.Accept(e.ctx, tx, e.ui(), &protocol.ItemActionParams{ItemID: "task_999", ExpectedVersion: i64(0)})
			})
		}, protocol.CodeNotFound},
		// 第 8 级 vs 第 9 级：暂停 + 规则关闭 → SERVICE_PAUSED（见 TestS07）；这里只测第 9 级。
		// 第 10 级 vs 第 12 级：已提交的租约 + 状态不对。
		{"10>12 ended lease on awaiting_review", func() error { return e.plan(reviewA, "alpha", leaseR, "a") }, protocol.CodeTaskNotHeld},
		// 第 10 级 vs 第 13 级：伪造租约 + 非法成果。
		{"10>13 bad lease+artifact", func() error { return e.submit(heldA, "alpha", "forged", "art_none") }, protocol.CodeTaskNotHeld},
		// 第 10 级 vs 第 12 级（接手）：不是持有者 + 状态不对。
		{"10>12 takeover by non-holder", func() error {
			_, err := e.takeover(reviewA, "beta")
			return err
		}, protocol.CodeNotFound}, // beta 看不到 alpha 待验收的事项：第 7 级
		// 第 11 级 vs 第 12 级：指派给非智能体 + 状态不对。
		{"11>12 assign non-agent on non-pending", func() error { return e.assign(reviewA, "src") }, protocol.CodeNotEligible},
		// 第 12 级内部：INVALID_STATE 先于 VERSION_CONFLICT。
		{"12 invalid_state>version", func() error {
			return e.do(func(tx store.WriteTx) (*store.Item, error) {
				return e.c.Transitions.TakeOver(e.ctx, tx, e.ui(), &protocol.ItemActionParams{ItemID: id(reviewA), ExpectedVersion: i64(stale)})
			})
		}, protocol.CodeInvalidState},
		// 第 12 级：仅版本过期。
		{"12 version", func() error {
			return e.do(func(tx store.WriteTx) (*store.Item, error) {
				return e.c.Transitions.Accept(e.ctx, tx, e.ui(), &protocol.ItemActionParams{ItemID: id(reviewA), ExpectedVersion: i64(stale)})
			})
		}, protocol.CodeVersionConflict},
		// 第 13 级：持有者、状态都对，成果非法。
		{"13 artifact", func() error { return e.submit(heldA, "alpha", leaseA, "art_none") }, protocol.CodeArtifactInvalid},
		// 第 3 级：身份不对（I-1）。
		{"3 agent accept", func() error {
			return e.do(func(tx store.WriteTx) (*store.Item, error) {
				return e.c.Transitions.Accept(e.ctx, tx, e.agent("alpha"), &protocol.ItemActionParams{ItemID: id(reviewA), ExpectedVersion: i64(stale + 1)})
			})
		}, protocol.CodeForbidden},
	}
	for _, c := range cases {
		if got := codeOf(c.run()); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
	// 第 8 级 vs 第 9 级。
	e.setSetting(protocol.SettingRulesTrackAgentTasks, false)
	e.setSetting(protocol.SettingServiceAccepting, false)
	err := e.try(func(tx store.WriteTx) error {
		_, _, err := e.c.Transitions.Track(e.ctx, tx, e.agent("alpha"), &protocol.TasksTrackParams{Title: "x"})
		return err
	})
	wantCode(t, err, protocol.CodeServicePaused)
	// 暂停不拦截持有者方法与接手（§5.4）。
	if err := e.update(heldA, "alpha", leaseA, "暂停中也能改"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.takeover(heldA, "alpha"); err != nil {
		t.Fatal(err)
	}
	// 错误都不改数据：失败的事务回滚。
	p3CheckInvariants(t, e, false)
}
