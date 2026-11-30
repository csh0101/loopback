package store

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"
)

func TestI1ArtifactOrphanedAtRoundTrip(t *testing.T) {
	st := newStore(t)
	seq := insertItem(t, st, "artifact")
	later := t0.Add(time.Hour)
	a := &Artifact{ID: "art_i1", ItemSeq: seq, CreatedAt: t0, OrphanedAt: &t0, State: ArtifactOrphaned}
	mustWrite(t, st, func(tx WriteTx) error { return tx.InsertArtifact(a) })
	for i, want := range []*time.Time{&t0, nil, &later} {
		if i > 0 {
			a.OrphanedAt = want
			mustWrite(t, st, func(tx WriteTx) error { return tx.UpdateArtifact(a) })
		}
		mustRead(t, st, func(tx ReadTx) error {
			got, err := tx.Artifact(a.ID)
			if err != nil {
				return err
			}
			if (got.OrphanedAt == nil) != (want == nil) || (want != nil && !got.OrphanedAt.Equal(*want)) {
				t.Fatalf("orphaned_at = %v, want %v", got.OrphanedAt, want)
			}
			return nil
		})
	}
}

func TestI1MigrationStorageFull(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	var pages int
	if err := st.wconn.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	if _, err := st.wconn.ExecContext(ctx, "PRAGMA max_page_count="+strconv.Itoa(pages)); err != nil {
		t.Fatal(err)
	}
	err := migrate(ctx, st.wconn, []migration{{name: "allocation", up: execAll("CREATE TABLE migration_alloc AS SELECT zeroblob(1048576) AS data")}}, 0)
	if !errors.Is(err, ErrMigration) || !errors.Is(err, ErrFull) {
		t.Fatalf("migrate = %v, want ErrMigration and ErrFull", err)
	}
}
