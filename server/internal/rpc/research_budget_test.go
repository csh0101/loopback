package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func TestAM041CandidateSummaryAndDetailByteBudget(t *testing.T) {
	e := newP13(t, nil)
	e.c.Config.ResearchMaxSourcesPerTask = 20
	ctx := context.Background()
	now := e.clk.Now()
	e.write(func(tx store.WriteTx) error {
		rt := tx.(store.ResearchWriteTx)
		for i := 0; i < researchCandidateViewMaxForTest; i++ {
			candidate := &store.ResearchCandidate{ID: fmt.Sprintf("rc_%026d", i), State: store.ResearchCandidateNew,
				Title: fmt.Sprintf("候选 %d", i), Version: 1, FirstSeenAt: now, LastAddedAt: now}
			if err := rt.InsertResearchCandidate(candidate); err != nil {
				return err
			}
			for j := 0; j < 20; j++ {
				favorite := &store.ResearchFavorite{ID: fmt.Sprintf("fav_%026d_%02d", i, j), CandidateSeq: candidate.Seq,
					Ord: j + 1, FoloRef: fmt.Sprintf("ref_%d_%d", i, j), DedupKey: fmt.Sprintf("https://example.test/%d/%d", i, j),
					Title: fmt.Sprintf("收藏 %d %d", i, j), FavoritedAt: now, ReceivedAt: now}
				if err := rt.InsertResearchFavorite(favorite); err != nil {
					return err
				}
			}
		}
		return nil
	})
	maxLine := core.OutLineLimit(e.c.Config)
	snapshot, err := BuildSnapshotForResearch(ctx, e.c, maxLine, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range snapshot.Events {
		if n, err := eventLineLen(event); err != nil || n > maxLine {
			t.Fatalf("snapshot event %s line=%d max=%d err=%v", event.Event, n, maxLine, err)
		}
	}
	var snapshotData protocol.SnapshotMetaData
	for _, event := range snapshot.Events {
		if event.Event == protocol.EventSnapshotMeta {
			if err := protocol.DecodeWire(event.Data, &snapshotData); err != nil {
				t.Fatal(err)
			}
		}
	}
	if snapshotData.ResearchCandidates == nil || snapshotData.ResearchCandidates.TotalCount != researchCandidateViewMaxForTest {
		t.Fatalf("snapshot candidates = %+v", snapshotData.ResearchCandidates)
	}
	changed, err := protocol.NewEvent(protocol.EventResearchChanged, 1, snapshotData.ResearchCandidates)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := eventLineLen(changed); err != nil || n > maxLine {
		t.Fatalf("research.changed line=%d max=%d err=%v", n, maxLine, err)
	}
	ui := core.Principal{Role: protocol.RoleUI, Features: []string{protocol.FeatureResearch}}
	var detail *protocol.ResearchListResult
	if err := e.st.Read(ctx, func(tx store.ReadTx) error {
		var err error
		detail, err = e.c.Research.List(ctx, tx, ui, &protocol.ResearchListParams{CandidateID: "rc_00000000000000000000000000"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if detail == nil || len(detail.Candidate.Favorites) != 20 || detail.Candidate.SourcesOmitted != 0 {
		t.Fatalf("detail sources=%d omitted=%d", len(detail.Candidate.Favorites), detail.Candidate.SourcesOmitted)
	}
	encoded, err := json.Marshal(detail)
	if err != nil || len(encoded) > maxLine {
		t.Fatalf("detail line=%d max=%d err=%v", len(encoded), maxLine, err)
	}
}

const researchCandidateViewMaxForTest = 200
