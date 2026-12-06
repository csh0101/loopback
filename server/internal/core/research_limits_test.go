package core

import (
	"context"
	"fmt"
	"testing"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func TestAM041CandidateViewTruncatesAt200(t *testing.T) {
	e := newP3(t)
	ctx := context.Background()
	now := e.clk.Now()
	e.write(func(tx store.WriteTx) error {
		rt := tx.(store.ResearchWriteTx)
		for i := 0; i < researchCandidateViewMax+1; i++ {
			candidate := &store.ResearchCandidate{ID: fmt.Sprintf("rc_%026d", i), State: store.ResearchCandidateNew,
				Title: fmt.Sprintf("候选 %d", i), Version: 1, FirstSeenAt: now, LastAddedAt: now}
			if err := rt.InsertResearchCandidate(candidate); err != nil {
				return err
			}
		}
		return nil
	})
	ui := Principal{Role: protocol.RoleUI, Features: []string{protocol.FeatureResearch}}
	e.read(func(tx store.ReadTx) error {
		list, err := e.c.Research.List(ctx, tx, ui, &protocol.ResearchListParams{})
		if err != nil || list.TotalCount != researchCandidateViewMax+1 || len(*list.Candidates) != researchCandidateViewMax || !list.Truncated {
			t.Fatalf("list total=%d len=%d truncated=%v err=%v", list.TotalCount, len(*list.Candidates), list.Truncated, err)
		}
		snapshot, err := e.c.Research.Snapshot(ctx, tx)
		if err != nil || snapshot.TotalCount != researchCandidateViewMax+1 || len(snapshot.Candidates) != researchCandidateViewMax || !snapshot.Truncated {
			t.Fatalf("snapshot total=%d len=%d truncated=%v err=%v", snapshot.TotalCount, len(snapshot.Candidates), snapshot.Truncated, err)
		}
		count, err := tx.(store.ResearchReader).CountResearchCandidates(store.ResearchCandidateNew)
		if err != nil || count != researchCandidateViewMax+1 {
			t.Fatalf("stored count=%d err=%v", count, err)
		}
		return nil
	})
}
