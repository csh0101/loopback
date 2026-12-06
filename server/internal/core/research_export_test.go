package core

import (
	"context"
	"testing"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func TestAM041ExportV3AndClearResearchData(t *testing.T) {
	e := newP3(t)
	ctx := context.Background()
	now := e.clk.Now()
	var itemSeq int64
	e.write(func(tx store.WriteTx) error {
		if err := e.c.Sources.EnsureBuiltin(ctx, tx); err != nil {
			return err
		}
		sourceID := protocol.SourceIDManual
		item := &store.Item{Kind: protocol.KindSelf, State: protocol.StateTodo, Title: "研究导出", Summary: "",
			Origin: protocol.Origin{SourceID: &sourceID, SourceType: protocol.SourceTypeManual, ChannelLabel: "手动记录",
				Trust: protocol.TrustOwner, ContentTrust: protocol.ContentTrustOwner, ReceivedAt: protocol.NewTime(now)},
			Round: 1, CreatedAt: now, UpdatedAt: now, StateEnteredAt: now, GroupEnteredAt: now, Version: 1}
		item.ResearchJSON = []byte(`{"schema_version":1,"question":"研究问题","decision":"决策","skill":"deep-research-memo","external_sources":true,"candidate_id":"rc_01JDQ80GGGGGGGGGGGGGGGGGGG","sources":[],"sources_omitted":0}`)
		if err := tx.InsertItem(item); err != nil {
			return err
		}
		itemSeq = item.Seq
		rt := tx.(store.ResearchWriteTx)
		candidate := &store.ResearchCandidate{ID: "rc_01JDQ80GGGGGGGGGGGGGGGGGGG", State: store.ResearchCandidateLaunched,
			Title: "候选", Version: 2, ItemSeq: &itemSeq, FirstSeenAt: now, LastAddedAt: now, LaunchedAt: &now}
		if err := rt.InsertResearchCandidate(candidate); err != nil {
			return err
		}
		if err := rt.InsertResearchFavorite(&store.ResearchFavorite{ID: "fav_01JDQ80GGGGGGGGGGGGGGGGGGG", CandidateSeq: candidate.Seq,
			Ord: 1, FoloRef: "ref_1", DedupKey: "https://example.test/a", Title: "收藏", FavoritedAt: now, ReceivedAt: now}); err != nil {
			return err
		}
		return rt.SetMeta(store.ResearchMetaCursor, "cursor-1")
	})
	var doc *ExportDocument
	e.read(func(tx store.ReadTx) error {
		var err error
		doc, err = BuildExport(ctx, e.c, tx)
		return err
	})
	if doc.Version != 3 || len(doc.ResearchCandidates.Candidates) != 1 || len(doc.ResearchCandidates.Candidates[0].Favorites) != 1 ||
		doc.ResearchCandidates.Cursor != "cursor-1" || len(doc.Items) != 1 || doc.Items[0].Research == nil {
		t.Fatalf("export = %+v", doc)
	}
	e.write(func(tx store.WriteTx) error {
		return e.c.DataLife.Clear(ctx, tx, e.ui(), &protocol.DataClearParams{Confirm: protocol.DataClearConfirm})
	})
	e.read(func(tx store.ReadTx) error {
		doc, err := BuildExport(ctx, e.c, tx)
		if err != nil {
			return err
		}
		if doc.Version != 3 || len(doc.Items) != 0 || len(doc.ResearchCandidates.Candidates) != 0 || doc.ResearchCandidates.Cursor != "" {
			t.Fatalf("cleared export = %+v", doc)
		}
		return nil
	})
}
