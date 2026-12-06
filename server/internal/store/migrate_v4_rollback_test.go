package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestAM041W4RollbackRestoresV3 在隔离目录验证真实回滚：
// v3 → v4 备份 → 写入研究候选 → 旧二进制拒绝 v4 → 恢复 v3 备份。
// 证明回滚会丢失迁移后的研究数据，但保留迁移前事项；不接触真实数据库。
func TestAM041W4RollbackRestoresV3(t *testing.T) {
	ctx := context.Background()
	opts := testOptions(testDataDir(t))

	oldAny, err := openWith(ctx, opts, migrations[:3])
	if err != nil {
		t.Fatal(err)
	}
	old := oldAny.(*sqlStore)
	legacy := sampleItem("v3 回滚前事项")
	origin, err := toJSON(legacy.Origin)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := toJSON(legacy.Plan)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Write(ctx, func(tx WriteTx) error {
		if _, err := tx.(*writeTx).q.ExecContext(ctx, `INSERT INTO items(seq,kind,state,title,summary,origin_json,ref_key,round,plan_json,
			progress_text,progress_rev,tracked,reminded_round,created_at,updated_at,state_entered_at,group_entered_at,version)
			VALUES(1,?,?,?,'summary',?,'',1,?,'',0,0,0,?,?,?, ?,1)`,
			string(legacy.Kind), string(legacy.State), legacy.Title, origin, plan,
			fmtTime(t0), fmtTime(t0), fmtTime(t0), fmtTime(t0)); err != nil {
			return err
		}
		if _, err := tx.(*writeTx).q.ExecContext(ctx, `UPDATE meta SET value='2' WHERE key='next_item_seq'`); err != nil {
			return err
		}
		return tx.AppendEventLog(t0, "v3 回滚前活动")
	}); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	st := openTest(t, opts) // v4，生成 loopback-v3-<时间>.db 备份。
	if _, err := st.wconn.ExecContext(ctx, `INSERT INTO research_candidates(seq,id,state,title,version,item_seq,first_seen_at,last_added_at)
		VALUES(900,'rc_w4_rollback','new','回滚后丢失的研究',1,1,?,?)`, fmtTime(t0), fmtTime(t0)); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	backups, err := filepath.Glob(filepath.Join(opts.BackupDir, "loopback-v3-*.db"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("backups = %v, err = %v", backups, err)
	}
	if v := userVersion(t, backups[0]); v != 3 {
		t.Fatalf("backup user_version = %d, want 3", v)
	}

	// 旧二进制不能写 v4 库。
	if _, err := openWith(ctx, opts, migrations[:3]); !errors.Is(err, ErrTooNew) {
		t.Fatalf("old binary should reject v4, got %v", err)
	}

	// 恢复备份：模拟停服务后隔离 db、wal、shm，再复制 v3 备份。
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(opts.Path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	backup, err := os.ReadFile(backups[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(opts.Path, backup, 0o600); err != nil {
		t.Fatal(err)
	}

	restoredAny, err := openWith(ctx, opts, migrations[:3])
	if err != nil {
		t.Fatal(err)
	}
	restored := restoredAny.(*sqlStore)
	defer restored.Close()
	if v := userVersion(t, opts.Path); v != 3 {
		t.Fatalf("restored user_version = %d, want 3", v)
	}
	var title string
	if err := restored.wconn.QueryRowContext(ctx, `SELECT title FROM items WHERE seq=1`).Scan(&title); err != nil {
		t.Fatal(err)
	}
	if title != legacy.Title {
		t.Fatalf("restored title = %q, want %q", title, legacy.Title)
	}
	var oldLog int
	if err := restored.wconn.QueryRowContext(ctx, `SELECT count(*) FROM event_log WHERE text='v3 回滚前活动'`).Scan(&oldLog); err != nil {
		t.Fatal(err)
	}
	if oldLog != 1 {
		t.Fatalf("v3 activity log count = %d, want 1", oldLog)
	}
	for _, table := range []string{"research_candidates", "folo_favorites"} {
		var count int
		if err := restored.wconn.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("restored v3 still has %s", table)
		}
	}
	var researchColumn int
	if err := restored.wconn.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('items') WHERE name='research_json'`).Scan(&researchColumn); err != nil {
		t.Fatal(err)
	}
	if researchColumn != 0 {
		t.Fatal("restored v3 items still has research_json")
	}
}
