package core

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func TestAM041ResearchListLaunchIgnoreAndAcceptance(t *testing.T) {
	e := newP3(t)
	ctx := context.Background()
	now := e.clk.Now()
	ui := Principal{Role: protocol.RoleUI, Features: []string{protocol.FeatureResearch}}
	legacyUI := Principal{Role: protocol.RoleUI}
	var candidate *store.ResearchCandidate
	e.write(func(tx store.WriteTx) error {
		rt := tx.(store.ResearchWriteTx)
		candidate = &store.ResearchCandidate{ID: "rc_01JDQ80GGGGGGGGGGGGGGGGGGG", State: store.ResearchCandidateNew,
			Title: "候选", Version: 1, FirstSeenAt: now, LastAddedAt: now}
		if err := rt.InsertResearchCandidate(candidate); err != nil {
			return err
		}
		for i, ref := range []string{"ref_a", "ref_b", "ref_c"} {
			if err := rt.InsertResearchFavorite(&store.ResearchFavorite{ID: "fav_" + ref, CandidateSeq: candidate.Seq,
				Ord: i + 1, FoloRef: ref, DedupKey: ref, Title: "收藏", FavoritedAt: now, ReceivedAt: now}); err != nil {
				return err
			}
		}
		return nil
	})
	e.read(func(tx store.ReadTx) error {
		list, err := e.c.Research.List(ctx, tx, ui, &protocol.ResearchListParams{})
		if err != nil || list.TotalCount != 1 || len(*list.Candidates) != 1 || (*list.Candidates)[0].FavoriteCount != 3 {
			t.Fatalf("list = %+v, %v", list, err)
		}
		detail, err := e.c.Research.List(ctx, tx, ui, &protocol.ResearchListParams{CandidateID: candidate.ID})
		if err != nil || detail.Candidate == nil || detail.Candidate.FavoriteCount != 3 || detail.Candidate.SourcesOmitted != 0 {
			t.Fatalf("detail = %+v, %v", detail, err)
		}
		return nil
	})
	e.c.Config.ResearchMaxSourcesPerTask = 2
	e.read(func(tx store.ReadTx) error {
		detail, err := e.c.Research.List(ctx, tx, ui, &protocol.ResearchListParams{CandidateID: candidate.ID})
		if err != nil || len(detail.Candidate.Favorites) != 2 || detail.Candidate.SourcesOmitted != 1 {
			t.Fatalf("limited detail = %+v, %v", detail, err)
		}
		return nil
	})
	launch := &protocol.ResearchLaunchParams{CandidateID: candidate.ID, ExpectedVersion: protocol.Ptr(int64(1)),
		Question: "研究问题", Decision: "做决定", AssignTo: protocol.AssignTo{Kind: protocol.AssignToAgent, ClientID: protocol.Ptr(e.ids["alpha"])},
		Skill: protocol.ResearchSkillDeepMemo, ExternalSources: protocol.Ptr(true), AcknowledgeSourceLimit: protocol.Ptr(true)}
	var item *store.Item
	e.write(func(tx store.WriteTx) error {
		var err error
		item, err = e.c.Transitions.LaunchResearch(ctx, tx, ui, launch)
		return err
	})
	if item == nil || item.AssigneeClientID == nil || *item.AssigneeClientID != e.ids["alpha"] || item.Origin.Trust != protocol.TrustOwner || !IsResearchItem(item) {
		t.Fatalf("launch item = %+v", item)
	}
	e.read(func(tx store.ReadTx) error {
		launched, err := e.c.Research.List(ctx, tx, ui, &protocol.ResearchListParams{CandidateID: candidate.ID})
		var pe *protocol.Error
		if !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidState || pe.Details[protocol.DetailItemID] != item.ID() {
			t.Fatalf("launched detail should be INVALID_STATE: %+v, %v", launched, err)
		}
		declared := e.agent("alpha")
		declared.Features = []string{protocol.FeatureResearch}
		if _, err := e.c.Visibility.GetVisible(ctx, tx, declared, item.ID(), ""); err != nil {
			t.Fatalf("declared agent should see research item: %v", err)
		}
		if _, err := e.c.Visibility.GetVisible(ctx, tx, legacyAgentPrincipal(e, "alpha"), item.ID(), ""); err == nil {
			t.Fatal("legacy agent must not see research item")
		}
		return nil
	})
	e.write(func(tx store.WriteTx) error {
		item.State = protocol.StateAwaitingReview
		return tx.UpdateItem(item)
	})
	e.write(func(tx store.WriteTx) error {
		return tx.InsertSubmission(&store.Submission{ItemSeq: item.Seq, Round: 1, Summary: "未验证项：无", SubmittedAt: now, SubmittedBy: e.ids["alpha"]})
	})
	e.write(func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Accept(ctx, tx, ui, &protocol.ItemActionParams{ItemID: item.ID(), ExpectedVersion: protocol.Ptr(int64(1))})
		return err
	})
	e.read(func(tx store.ReadTx) error {
		events, err := tx.Timeline(item.Seq)
		if err != nil {
			return err
		}
		for _, event := range events {
			if event.Type == protocol.TLItemAccepted {
				if event.Data[protocol.TimelineDataRound] != json.Number("1") || event.Data[protocol.TimelineDataArtifacts] == nil {
					t.Fatalf("accepted timeline data = %+v", event.Data)
				}
				return nil
			}
		}
		t.Fatal("accepted timeline event missing")
		return nil
	})
	ignored := &store.ResearchCandidate{ID: "rc_01JDQ80HHHHHHHHHHHHHHHHHHH", State: store.ResearchCandidateNew,
		Title: "忽略", Version: 1, FirstSeenAt: now, LastAddedAt: now}
	e.write(func(tx store.WriteTx) error { return tx.(store.ResearchWriteTx).InsertResearchCandidate(ignored) })
	e.write(func(tx store.WriteTx) error {
		return e.c.Transitions.IgnoreResearch(ctx, tx, ui, &protocol.ResearchIgnoreParams{CandidateID: ignored.ID, ExpectedVersion: protocol.Ptr(int64(1))})
	})
	e.read(func(tx store.ReadTx) error {
		list, err := e.c.Research.List(ctx, tx, ui, &protocol.ResearchListParams{})
		if err != nil || list.TotalCount != 0 || len(*list.Candidates) != 0 {
			t.Fatalf("ignored list = %+v, %v", list, err)
		}
		return nil
	})
	_ = legacyUI
	_ = store.ResearchCandidateNew
	_ = time.Second
}

func legacyAgentPrincipal(e *p3Env, name string) Principal {
	p := e.agent(name)
	p.Features = nil
	return p
}
