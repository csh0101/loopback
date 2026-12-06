package notify

import (
	"strings"
	"sync"
	"testing"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

type researchPushRecord struct {
	notify   protocol.Notify
	research bool
}

type researchPusher struct {
	mu             sync.Mutex
	ordinaryOnline bool
	researchOnline bool
	sameTarget     bool
	got            []researchPushRecord
}

func (p *researchPusher) PushNotify(n protocol.Notify, seq int64) bool {
	return p.PushNotifyFor(n, seq, false)
}

func (p *researchPusher) PushNotifyFor(n protocol.Notify, _ int64, research bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if research && !p.researchOnline || !research && !p.ordinaryOnline {
		return false
	}
	p.got = append(p.got, researchPushRecord{notify: n, research: research})
	return true
}

func (p *researchPusher) take() []researchPushRecord {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.got
	p.got = nil
	return out
}

func (p *researchPusher) SameTarget() bool { return p.sameTarget }

func TestAM041DigestCombinesSameTarget(t *testing.T) {
	e := newP11Env(t, p11Local(0, 10, 20, 0))
	pu := &researchPusher{ordinaryOnline: true, researchOnline: true, sameTarget: true}
	e.pol.SetPusher(pu)
	e.set(protocol.SettingNotifyDigest, true)
	e.set(protocol.SettingNotifyDigestFreq, DigestHourly)
	e.tick()
	ordinary := e.newItem(protocol.StateAwaitingReview, "普通成果")
	research := e.newItem(protocol.StateAwaitingReview, "研究成果")
	e.write(func(tx store.WriteTx) error {
		item, err := tx.Item(research)
		if err != nil {
			return err
		}
		item.ResearchJSON = []byte(`{"schema_version":1,"question":"q","decision":"d","skill":"deep-research-memo","external_sources":true,"candidate_id":"rc_1","sources":[],"sources_omitted":0}`)
		return tx.UpdateItem(item)
	})
	e.intent(protocol.NotifyReview, ordinary, "review:ordinary", "普通成果")
	e.intent(protocol.NotifyReview, research, "review:research", "研究成果")
	e.at(p11Local(0, 11, 0, 0))
	e.tick()
	got := pu.take()
	if len(got) != 1 || !got[0].research || got[0].notify.Title != "2 件成果等待验收" {
		t.Fatalf("digest combined summary = %+v", got)
	}
}

func TestAM041DNDCombinesSameTarget(t *testing.T) {
	e := newP11Env(t, p11Local(0, 22, 0, 0))
	pu := &researchPusher{ordinaryOnline: true, researchOnline: true, sameTarget: true}
	e.pol.SetPusher(pu)
	ordinary := e.newItem(protocol.StateAwaitingReview, "普通成果")
	research := e.newItem(protocol.StateAwaitingReview, "研究成果")
	e.write(func(tx store.WriteTx) error {
		item, err := tx.Item(research)
		if err != nil {
			return err
		}
		item.ResearchJSON = []byte(`{"schema_version":1,"question":"q","decision":"d","skill":"deep-research-memo","external_sources":true,"candidate_id":"rc_1","sources":[],"sources_omitted":0}`)
		return tx.UpdateItem(item)
	})
	e.intent(protocol.NotifyReview, ordinary, "review:ordinary", "普通成果")
	e.intent(protocol.NotifyReview, research, "review:research", "研究成果")
	e.flush()
	e.at(p11Local(1, 8, 0, 0))
	e.tick()
	got := pu.take()
	if len(got) != 1 || !got[0].research || got[0].notify.Title != "免打扰期间：2 件事项需要你" {
		t.Fatalf("DND combined summary = %+v", got)
	}
}

func TestAM041ResearchNotificationsRouteAndAckByCapability(t *testing.T) {
	e := newP11Env(t, p11Local(0, 10, 0, 0))
	pu := &researchPusher{ordinaryOnline: true, researchOnline: true}
	e.pol.SetPusher(pu)
	ordinary := e.newItem(protocol.StateAwaitingReview, "普通事项")
	research := e.newItem(protocol.StateAwaitingReview, "研究事项")
	e.write(func(tx store.WriteTx) error {
		item, err := tx.Item(research)
		if err != nil {
			return err
		}
		item.ResearchJSON = []byte(`{"schema_version":1,"question":"q","decision":"d","skill":"deep-research-memo","external_sources":true,"candidate_id":"rc_1","sources":[],"sources_omitted":0}`)
		return tx.UpdateItem(item)
	})
	e.intent(protocol.NotifyReview, ordinary, "review:ordinary", "普通事项")
	e.intent(protocol.NotifyReview, research, "review:research", "研究事项")
	e.flush()
	got := pu.take()
	if len(got) != 2 || got[0].research || !got[1].research {
		t.Fatalf("routed notifications = %+v", got)
	}
	e.write(func(tx store.WriteTx) error {
		return e.pol.AckWithResearch(e.ctx, tx, []string{e.intents()["review:research"].ID}, false)
	})
	if state := e.state("review:research"); state == store.IntentAcked {
		t.Fatal("legacy connection acked research intent")
	}
	e.write(func(tx store.WriteTx) error {
		return e.pol.AckWithResearch(e.ctx, tx, []string{"review:research"}, false)
	})
	if len(e.item(research).ResearchJSON) == 0 {
		t.Fatal("research item brief not persisted")
	}
	e.write(func(tx store.WriteTx) error {
		return e.pol.AckWithResearch(e.ctx, tx, []string{e.intents()["review:research"].ID}, true)
	})
	if state := e.state("review:research"); state != store.IntentAcked {
		t.Fatalf("declared connection did not ack research intent: %s", state)
	}
}

func TestAM041SameTargetCombinesResearchAndOrdinarySummary(t *testing.T) {
	e := newP11Env(t, p11Local(0, 10, 0, 0))
	pu := &researchPusher{ordinaryOnline: true, researchOnline: true, sameTarget: true}
	e.pol.SetPusher(pu)
	ordinary := e.newItem(protocol.StateAwaitingReview, "普通事项")
	research := e.newItem(protocol.StateAwaitingReview, "研究事项")
	e.write(func(tx store.WriteTx) error {
		item, err := tx.Item(research)
		if err != nil {
			return err
		}
		item.ResearchJSON = []byte(`{"schema_version":1,"question":"q","decision":"d","skill":"deep-research-memo","external_sources":true,"candidate_id":"rc_1","sources":[],"sources_omitted":0}`)
		return tx.UpdateItem(item)
	})
	for _, key := range []string{"o1", "o2"} {
		e.intent(protocol.NotifyReview, ordinary, "review:"+key, "普通事项")
	}
	for _, key := range []string{"r1", "r2"} {
		e.intent(protocol.NotifyReview, research, "review:"+key, "研究事项")
	}
	e.connect()
	got := pu.take()
	if len(got) != 1 || !got[0].research || !strings.Contains(got[0].notify.Title, "2 件") {
		t.Fatalf("same-target summary = %+v", got)
	}
	if !strings.Contains(got[0].notify.Body, "普通事项") || !strings.Contains(got[0].notify.Body, "研究事项") {
		t.Fatalf("combined summary body = %q", got[0].notify.Body)
	}
	e.ack(got[0].notify.ID)
	for _, key := range []string{"review:o1", "review:o2", "review:r1", "review:r2"} {
		if state := e.state(key); state != store.IntentAcked {
			t.Fatalf("%s state = %s, want acked", key, state)
		}
	}
}

func TestAM041SeparateTargetsKeepDistinctSummaries(t *testing.T) {
	e := newP11Env(t, p11Local(0, 10, 0, 0))
	pu := &researchPusher{ordinaryOnline: true, researchOnline: true, sameTarget: false}
	e.pol.SetPusher(pu)
	ordinary := e.newItem(protocol.StateAwaitingReview, "普通事项")
	research := e.newItem(protocol.StateAwaitingReview, "研究事项")
	e.write(func(tx store.WriteTx) error {
		item, err := tx.Item(research)
		if err != nil {
			return err
		}
		item.ResearchJSON = []byte(`{"schema_version":1,"question":"q","decision":"d","skill":"deep-research-memo","external_sources":true,"candidate_id":"rc_1","sources":[],"sources_omitted":0}`)
		return tx.UpdateItem(item)
	})
	for _, key := range []string{"o1", "o2"} {
		e.intent(protocol.NotifyReview, ordinary, "review:"+key, "普通事项")
	}
	for _, key := range []string{"r1", "r2"} {
		e.intent(protocol.NotifyReview, research, "review:"+key, "研究事项")
	}
	e.connect()
	got := pu.take()
	if len(got) != 2 || got[0].research == got[1].research {
		t.Fatalf("separate-target summaries = %+v", got)
	}
}

func TestAM041ResearchSummarySplitsAndWaitsForQualifiedConnection(t *testing.T) {
	e := newP11Env(t, p11Local(0, 10, 0, 0))
	pu := &researchPusher{ordinaryOnline: true, researchOnline: false}
	e.pol.SetPusher(pu)
	ordinary := e.newItem(protocol.StateAwaitingReview, "普通事项")
	research := e.newItem(protocol.StateAwaitingReview, "研究事项")
	e.write(func(tx store.WriteTx) error {
		item, err := tx.Item(research)
		if err != nil {
			return err
		}
		item.ResearchJSON = []byte(`{"schema_version":1,"question":"q","decision":"d","skill":"deep-research-memo","external_sources":true,"candidate_id":"rc_1","sources":[],"sources_omitted":0}`)
		return tx.UpdateItem(item)
	})
	e.intent(protocol.NotifyReview, ordinary, "review:o1", "普通事项一")
	e.intent(protocol.NotifyReview, ordinary, "review:o2", "普通事项二")
	e.intent(protocol.NotifyReview, research, "review:r1", "研究事项一")
	e.intent(protocol.NotifyReview, research, "review:r2", "研究事项二")
	e.connect()
	got := pu.take()
	if len(got) != 1 || got[0].research {
		t.Fatalf("ordinary away summary = %+v", got)
	}
	for _, record := range got {
		if record.notify.Body == "" || record.notify.Title == "" {
			t.Fatalf("empty summary: %+v", record)
		}
	}
	// 研究汇总没有合格连接：汇总与原始意图都不能变成 pushed。
	var summaries []*store.NotifyIntent
	e.read(func(tx store.ReadTx) error {
		ns, err := tx.ListNotifyIntents(store.NotifyQuery{})
		if err != nil {
			return err
		}
		summaries = ns
		return nil
	})
	for _, n := range summaries {
		if n.CollapseKey == "review:r1" || n.CollapseKey == "review:r2" {
			if n.State != store.IntentPending {
				t.Fatalf("unqualified research intent state = %s", n.State)
			}
		}
	}
	pu.researchOnline = true
	e.connect()
	got = pu.take()
	if len(got) == 0 {
		t.Fatal("qualified connection did not receive research summary")
	}
	for _, record := range got {
		if record.research && record.notify.ItemID != nil && *record.notify.ItemID != protocol.FormatItemID(ordinary) && *record.notify.ItemID != protocol.FormatItemID(research) {
			t.Fatalf("unexpected research target: %+v", record)
		}
	}
}
