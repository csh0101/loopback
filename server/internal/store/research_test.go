package store

import (
	"context"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
)

func TestAM041ResearchStoreRoundTripAndClear(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 6, 4, 0, 0, 0, time.UTC)
	var candidateSeq int64
	c, err := st.Write(ctx, func(tx WriteTx) error {
		rt := tx.(ResearchWriteTx)
		candidate := &ResearchCandidate{ID: "rc_01JDQ80GGGGGGGGGGGGGGGGGGG", State: ResearchCandidateNew,
			Title: "候选", Version: 1, FirstSeenAt: now, LastAddedAt: now}
		if err := rt.InsertResearchCandidate(candidate); err != nil {
			return err
		}
		candidateSeq = candidate.Seq
		favorite := &ResearchFavorite{ID: "fav_01JDQ80GGGGGGGGGGGGGGGGGGG", CandidateSeq: candidateSeq, Ord: 1,
			FoloRef: "ref_1", DedupKey: "https://example.test/a", Title: "收藏", FavoritedAt: now, ReceivedAt: now}
		if err := rt.InsertResearchFavorite(favorite); err != nil {
			return err
		}
		if err := rt.AppendEventLog(now, "普通活动"); err != nil {
			return err
		}
		return rt.AppendResearchEventLog(now, "研究活动")
	})
	if err != nil {
		t.Fatal(err)
	}
	if !c.Changes.ResearchCandidates {
		t.Fatal("candidate change not registered")
	}
	mustRead(t, st, func(tx ReadTx) error {
		rt := tx.(ResearchReader)
		candidate, err := rt.ResearchCandidate("rc_01JDQ80GGGGGGGGGGGGGGGGGGG")
		if err != nil || candidate.Seq != candidateSeq || candidate.Title != "候选" {
			t.Fatalf("candidate = %+v, %v", candidate, err)
		}
		favorite, err := rt.ResearchFavoriteByFoloRef("ref_1")
		if err != nil || favorite.ID != "fav_01JDQ80GGGGGGGGGGGGGGGGGGG" || favorite.URL != nil {
			t.Fatalf("favorite = %+v, %v", favorite, err)
		}
		byKey, err := rt.ResearchFavoriteByDedupKey("https://example.test/a")
		if err != nil || byKey.ID != favorite.ID {
			t.Fatalf("dedup lookup = %+v, %v", byKey, err)
		}
		all, err := rt.EventLogFiltered(10, true)
		if err != nil || len(all) != 2 || all[0].Research || !all[1].Research {
			t.Fatalf("all log = %+v, %v", all, err)
		}
		ordinary, err := rt.EventLogFiltered(10, false)
		if err != nil || len(ordinary) != 1 || ordinary[0].Research {
			t.Fatalf("ordinary log = %+v, %v", ordinary, err)
		}
		return nil
	})
	mustWrite(t, st, func(tx WriteTx) error {
		rt := tx.(ResearchWriteTx)
		candidate, err := rt.ResearchCandidate("rc_01JDQ80GGGGGGGGGGGGGGGGGGG")
		if err != nil {
			return err
		}
		candidate.State = ResearchCandidateIgnored
		candidate.Version++
		if err := rt.UpdateResearchCandidate(candidate); err != nil {
			return err
		}
		if err := rt.SetMeta(ResearchMetaCursor, "next"); err != nil {
			return err
		}
		return rt.SetMeta(ResearchMetaSyncedAt, protocol.NewTime(now).String())
	})
	mustWrite(t, st, func(tx WriteTx) error { return tx.(ResearchWriteTx).ClearResearchData() })
	mustRead(t, st, func(tx ReadTx) error {
		rt := tx.(ResearchReader)
		if _, err := rt.ResearchCandidate("rc_01JDQ80GGGGGGGGGGGGGGGGGGG"); !isNotFound(err) {
			t.Fatalf("candidate not cleared: %v", err)
		}
		if n, err := rt.CountResearchCandidates(ResearchCandidateNew); err != nil || n != 0 {
			t.Fatalf("new count = %d, %v", n, err)
		}
		if _, ok, err := tx.Meta(ResearchMetaCursor); err != nil || ok {
			t.Fatalf("cursor not cleared: ok=%v, %v", ok, err)
		}
		return nil
	})
}
