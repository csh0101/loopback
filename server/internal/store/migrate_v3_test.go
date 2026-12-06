package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestI1_MigrationV3OrphanedAt：v2 的数据库升级到 v3 时先做一致备份，迁移后 artifacts 表有可为空的
// orphaned_at 列（SPEC §13.2、AM-006 P01-3）。
func TestI1_MigrationV3OrphanedAt(t *testing.T) {
	if SchemaVersion < 3 || len(migrations) != SchemaVersion {
		t.Fatalf("SchemaVersion=%d, len(migrations)=%d", SchemaVersion, len(migrations))
	}
	ctx := context.Background()
	dir := testDataDir(t)
	opts := testOptions(dir)
	old, err := openWith(ctx, opts, migrations[:2])
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	if v := userVersion(t, opts.Path); v != 2 {
		t.Fatalf("user_version = %d, want 2", v)
	}

	stAny, err := openWith(ctx, opts, migrations[:3])
	if err != nil {
		t.Fatal(err)
	}
	st := stAny.(*sqlStore)
	t.Cleanup(func() { st.Close() })
	if v := userVersion(t, opts.Path); v != 3 {
		t.Fatalf("user_version = %d, want 3", v)
	}
	backups, err := filepath.Glob(filepath.Join(opts.BackupDir, "loopback-v2-*.db"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("backups = %v, err = %v", backups, err)
	}
	if v := userVersion(t, backups[0]); v != 2 {
		t.Fatalf("backup user_version = %d, want 2", v)
	}
	var notNull, n int
	if err := st.wconn.QueryRowContext(ctx,
		`SELECT "notnull", count(*) FROM pragma_table_info('artifacts') WHERE name = 'orphaned_at'`).Scan(&notNull, &n); err != nil {
		t.Fatal(err)
	}
	if n != 1 || notNull != 0 {
		t.Fatalf("orphaned_at: count=%d notnull=%d", n, notNull)
	}

	// 新建的库直接就是 v3。
	fresh := filepath.Join(t.TempDir(), "fresh.db")
	freshAny, err := openWith(ctx, Options{Path: fresh}, migrations[:3])
	if err != nil {
		t.Fatal(err)
	}
	freshStore := freshAny.(*sqlStore)
	freshStore.Close()
	if v := userVersion(t, fresh); v != 3 {
		t.Fatalf("fresh user_version = %d", v)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(fresh), "backups")); !os.IsNotExist(err) {
		t.Fatalf("新库不应生成备份：%v", err)
	}
}
