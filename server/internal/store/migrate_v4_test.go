package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestAM041MigrationV4Shell 验证 v3 → v4 的一致备份、DDL 空壳与旧行默认值。
// 不通过研究事务接口写入，也不声称 W1 的候选读写、清除或导出已经实现。
func TestAM041MigrationV4Shell(t *testing.T) {
	if SchemaVersion != 4 || len(migrations) != SchemaVersion {
		t.Fatalf("SchemaVersion=%d, len(migrations)=%d", SchemaVersion, len(migrations))
	}
	ctx := context.Background()
	opts := testOptions(testDataDir(t))
	oldAny, err := openWith(ctx, opts, migrations[:3])
	if err != nil {
		t.Fatal(err)
	}
	old := oldAny.(*sqlStore)
	var itemSeq int64
	if _, err := old.Write(ctx, func(tx WriteTx) error {
		// v3 没有 research_json：用旧时代的显式列写入，避免新 Item 读写路径访问 v4 列。
		legacy := sampleItem("v3 普通事项")
		origin, err := toJSON(legacy.Origin)
		if err != nil {
			return err
		}
		plan, err := toJSON(legacy.Plan)
		if err != nil {
			return err
		}
		if _, err := tx.(*writeTx).q.ExecContext(ctx, `INSERT INTO items(seq,kind,state,title,summary,origin_json,ref_key,round,plan_json,
			progress_text,progress_rev,tracked,reminded_round,created_at,updated_at,state_entered_at,group_entered_at,version)
			VALUES(1,?,?,?,'summary',?,'',1,?,'',0,0,0,?,?,?, ?,1)`,
			string(legacy.Kind), string(legacy.State), legacy.Title, origin, plan, fmtTime(t0), fmtTime(t0), fmtTime(t0), fmtTime(t0)); err != nil {
			return err
		}
		itemSeq = 1
		if _, err := tx.(*writeTx).q.ExecContext(ctx, `UPDATE meta SET value='2' WHERE key='next_item_seq'`); err != nil {
			return err
		}
		return tx.AppendEventLog(t0, "v3 普通活动")
	}); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	st := openTest(t, opts)
	if v := userVersion(t, opts.Path); v != 4 {
		t.Fatalf("user_version = %d, want 4", v)
	}
	backups, err := filepath.Glob(filepath.Join(opts.BackupDir, "loopback-v3-*.db"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("backups = %v, err = %v", backups, err)
	}
	if v := userVersion(t, backups[0]); v != 3 {
		t.Fatalf("backup user_version = %d, want 3", v)
	}
	for _, table := range []string{"research_candidates", "folo_favorites"} {
		var count int
		if err := st.wconn.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("table %s count=%d", table, count)
		}
	}
	for _, tc := range []struct {
		table, column         string
		notNull, defaultValue int
	}{
		{table: "items", column: "research_json", notNull: 0, defaultValue: 0},
		{table: "event_log", column: "research", notNull: 1, defaultValue: 1},
	} {
		var count int
		if err := st.wconn.QueryRowContext(ctx, `SELECT "notnull", count(*) FROM pragma_table_info(?) WHERE name=?`, tc.table, tc.column).Scan(&tc.notNull, &count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("%s.%s missing", tc.table, tc.column)
		}
	}
	var researchNull int
	if err := st.wconn.QueryRowContext(ctx, `SELECT count(*) FROM items WHERE seq=? AND research_json IS NULL`, itemSeq).Scan(&researchNull); err != nil {
		t.Fatal(err)
	}
	if researchNull != 1 {
		t.Fatal("existing item research_json must default to NULL")
	}
	var oldLogFlag int
	if err := st.wconn.QueryRowContext(ctx, `SELECT research FROM event_log WHERE text=?`, "v3 普通活动").Scan(&oldLogFlag); err != nil {
		t.Fatal(err)
	}
	if oldLogFlag != 0 {
		t.Fatalf("existing event_log.research=%d, want 0", oldLogFlag)
	}

	// 只验证 v4 DDL 的外键级联；不调用尚未实现的研究事务方法。
	candidateID, favoriteID := "rc_migration_test", "fav_migration_test"
	if _, err := st.wconn.ExecContext(ctx, `INSERT INTO research_candidates(seq,id,state,title,version,item_seq,first_seen_at,last_added_at)
		VALUES(900,?,'new','migration',1,?,?,?)`, candidateID, itemSeq, fmtTime(t0), fmtTime(t0)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.wconn.ExecContext(ctx, `INSERT INTO folo_favorites(id,candidate_seq,ord,folo_ref,dedup_key,title,favorited_at,received_at)
		VALUES(?,900,1,'fav_ref','dedup_ref','migration',?,?)`, favoriteID, fmtTime(t0), fmtTime(t0)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.wconn.ExecContext(ctx, `DELETE FROM items WHERE seq=?`, itemSeq); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"research_candidates", "folo_favorites"} {
		var count int
		if err := st.wconn.QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("%s did not cascade: %d", table, count)
		}
	}

	fresh := filepath.Join(t.TempDir(), "fresh.db")
	freshAny, err := openWith(ctx, Options{Path: fresh}, migrations)
	if err != nil {
		t.Fatal(err)
	}
	freshStore := freshAny.(*sqlStore)
	if err := freshStore.Close(); err != nil {
		t.Fatal(err)
	}
	if v := userVersion(t, fresh); v != 4 {
		t.Fatalf("fresh user_version = %d, want 4", v)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(fresh), "backups")); !os.IsNotExist(err) {
		t.Fatalf("新库不应生成备份：%v", err)
	}
}
