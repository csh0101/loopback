package core

import (
	"context"
	"errors"
	"testing"

	"github.com/csh0101/loopback/server/internal/protocol"
	sourcespkg "github.com/csh0101/loopback/server/internal/sources"
	"github.com/csh0101/loopback/server/internal/store"
)

type fixedCandidateSource struct {
	pages   []sourcespkg.FetchResult
	calls   int
	onFetch func()
	err     error
}

func (f *fixedCandidateSource) Start(context.Context) error { return nil }
func (f *fixedCandidateSource) Stop() error                 { return nil }
func (f *fixedCandidateSource) Status() sourcespkg.Status {
	return sourcespkg.Status{Status: protocol.SourceOK}
}
func (f *fixedCandidateSource) Fetch(_ context.Context, cursor string, limit int) (sourcespkg.FetchResult, error) {
	if limit <= 0 {
		return sourcespkg.FetchResult{}, errors.New("bad limit")
	}
	f.calls++
	if f.onFetch != nil {
		f.onFetch()
	}
	if f.err != nil {
		return sourcespkg.FetchResult{}, f.err
	}
	if f.calls <= len(f.pages) {
		return f.pages[f.calls-1], nil
	}
	return sourcespkg.FetchResult{NextCursor: cursor}, nil
}

func TestAM041PauseDuringSyncIsNotOverwritten(t *testing.T) {
	e := newP3(t)
	ctx := context.Background()
	ui := Principal{Role: protocol.RoleUI, Features: []string{protocol.FeatureResearch}}
	source := &fixedCandidateSource{pages: []sourcespkg.FetchResult{{Favorites: []sourcespkg.RawFavorite{{FoloRef: "pause-ref", Title: "暂停测试"}}}}}
	source.onFetch = func() {
		e.write(func(tx store.WriteTx) error {
			return e.c.Research.Pause(ctx, tx, ui, &protocol.FoloPauseParams{Paused: protocol.Ptr(true)})
		})
	}
	e.c.ResearchSource = source
	e.write(func(tx store.WriteTx) error {
		if err := e.c.Sources.EnsureBuiltin(ctx, tx); err != nil {
			return err
		}
		return e.c.Sources.SetStatus(ctx, tx, protocol.SourceIDFolo, protocol.SourceOK, "")
	})
	if err := e.c.Research.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	e.read(func(tx store.ReadTx) error {
		src, err := tx.Source(protocol.SourceIDFolo)
		if err != nil || src.Status != protocol.SourcePaused {
			t.Fatalf("finishSync overwrote pause: %+v, %v", src, err)
		}
		return nil
	})
	source.onFetch = func() {
		e.write(func(tx store.WriteTx) error {
			return e.c.Research.Pause(ctx, tx, ui, &protocol.FoloPauseParams{Paused: protocol.Ptr(true)})
		})
	}
	source.err = errors.New("temporary fetch failure")
	e.write(func(tx store.WriteTx) error {
		return e.c.Sources.SetStatus(ctx, tx, protocol.SourceIDFolo, protocol.SourceOK, "")
	})
	if err := e.c.Research.Sync(ctx); err == nil {
		t.Fatal("expected fetch error")
	}
	e.read(func(tx store.ReadTx) error {
		src, err := tx.Source(protocol.SourceIDFolo)
		if err != nil || src.Status != protocol.SourcePaused {
			t.Fatalf("syncError overwrote pause: %+v, %v", src, err)
		}
		return nil
	})
}

func TestAM041CandidateIngestionAggregationAndSnapshot(t *testing.T) {
	e := newP3(t)
	ctx := context.Background()
	source := &fixedCandidateSource{pages: []sourcespkg.FetchResult{{NextCursor: "page-2", HasMore: false, Favorites: []sourcespkg.RawFavorite{
		{FoloRef: "a", Title: "异步任务队列恢复策略", URL: "https://example.test/a?utm_source=x"},
		{FoloRef: "a-dup", Title: "重复收藏", URL: "https://example.test/a"},
		{FoloRef: "b", Title: "异步任务队列的重试策略", URL: "https://example.test/b"},
		{FoloRef: "b-dup", Title: "异步任务队列的重试边界", URL: "https://example.test/b2"},
		{FoloRef: "c", Title: "完全不同的收藏", URL: ""},
		{FoloRef: "", Title: "坏数据"},
	}}}}
	e.c.ResearchSource = source
	e.write(func(tx store.WriteTx) error {
		if err := e.c.Sources.EnsureBuiltin(ctx, tx); err != nil {
			return err
		}
		return e.c.Sources.SetStatus(ctx, tx, protocol.SourceIDFolo, protocol.SourceOK, "")
	})
	if err := e.c.Research.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	e.read(func(tx store.ReadTx) error {
		rt := tx.(store.ResearchReader)
		candidates, err := rt.ListResearchCandidates(store.ResearchCandidateQuery{States: []store.ResearchCandidateState{store.ResearchCandidateNew}})
		if err != nil || len(candidates) != 3 {
			t.Fatalf("candidates = %+v, %v", candidates, err)
		}
		counts := map[string]int{}
		duplicates := map[string]int{}
		for _, candidate := range candidates {
			favorites, err := rt.ListResearchFavorites(candidate.Seq)
			if err != nil {
				return err
			}
			counts[candidate.Title] = len(favorites)
			duplicates[candidate.Title] = candidate.DuplicateCount
		}
		if counts["异步任务队列恢复策略"] != 1 || duplicates["异步任务队列恢复策略"] != 1 ||
			counts["异步任务队列的重试策略"] != 2 || counts["完全不同的收藏"] != 1 {
			t.Fatalf("counts=%v duplicates=%v", counts, duplicates)
		}
		cursor, ok, err := tx.Meta(store.ResearchMetaCursor)
		if err != nil || !ok || cursor != "page-2" {
			t.Fatalf("cursor=%q ok=%v err=%v", cursor, ok, err)
		}
		log, err := rt.EventLogFiltered(10, true)
		if err != nil || len(log) == 0 || !log[len(log)-1].Research || log[len(log)-1].Text != "Folo 收藏已进入研究候选：4 条" {
			t.Fatalf("research log = %+v, %v", log, err)
		}
		return nil
	})
	e.read(func(tx store.ReadTx) error {
		snapshot, err := e.c.Research.Snapshot(ctx, tx)
		if err != nil || snapshot.TotalCount != 3 || len(snapshot.Candidates) != 3 {
			t.Fatalf("snapshot = %+v, %v", snapshot, err)
		}
		for _, candidate := range snapshot.Candidates {
			switch candidate.Title {
			case "异步任务队列恢复策略":
				if candidate.FavoriteCount != 1 || candidate.DuplicateCount != 1 {
					t.Fatalf("summary = %+v", candidate)
				}
			case "异步任务队列的重试策略":
				if candidate.FavoriteCount != 2 {
					t.Fatalf("summary = %+v", candidate)
				}
			}
		}
		return nil
	})
	ui := Principal{Role: protocol.RoleUI, Features: []string{protocol.FeatureResearch}}
	e.write(func(tx store.WriteTx) error {
		return e.c.Research.Pause(ctx, tx, ui, &protocol.FoloPauseParams{Paused: protocol.Ptr(true)})
	})
	calls := source.calls
	if err := e.c.Research.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if source.calls != calls {
		t.Fatal("paused source must not fetch")
	}
	e.read(func(tx store.ReadTx) error {
		src, err := tx.Source(protocol.SourceIDFolo)
		if err != nil || src.Status != protocol.SourcePaused {
			t.Fatalf("paused source = %+v, %v", src, err)
		}
		return nil
	})
	_ = store.ResearchCandidateLaunched
}
