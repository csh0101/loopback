package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
)

// testDataDir 返回隔离的数据目录，并设置 LOOPBACK_DATA_DIR（PACKAGES meta.rules）。
func testDataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("LOOPBACK_DATA_DIR", dir)
	return dir
}

func testOptions(dir string) Options {
	return Options{Path: filepath.Join(dir, "loopback.db"), BackupDir: filepath.Join(dir, "backups")}
}

func openTest(t *testing.T, opts Options) *sqlStore {
	t.Helper()
	st, err := Open(context.Background(), opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st.(*sqlStore)
}

func newStore(t *testing.T) *sqlStore {
	t.Helper()
	return openTest(t, testOptions(testDataDir(t)))
}

var t0 = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

func sampleItem(title string) *Item {
	src := "src_manual"
	return &Item{
		Kind: protocol.KindSelf, State: protocol.StateTodo, Title: title, Summary: "summary",
		Origin: protocol.Origin{SourceID: &src, SourceType: protocol.SourceTypeManual, ChannelLabel: "快速记录",
			Trust: protocol.TrustOwner, ContentTrust: protocol.ContentTrustOwner, ReceivedAt: protocol.NewTime(t0)},
		Round: 1, CreatedAt: t0, UpdatedAt: t0, StateEnteredAt: t0, GroupEnteredAt: t0, Version: 1,
	}
}

func mustWrite(t *testing.T, st Store, fn func(tx WriteTx) error) Commit {
	t.Helper()
	c, err := st.Write(context.Background(), fn)
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	return c
}

func mustRead(t *testing.T, st Store, fn func(tx ReadTx) error) {
	t.Helper()
	if err := st.Read(context.Background(), fn); err != nil {
		t.Fatalf("Read: %v", err)
	}
}

func insertItem(t *testing.T, st Store, title string) int64 {
	t.Helper()
	var seq int64
	mustWrite(t, st, func(tx WriteTx) error {
		it := sampleItem(title)
		if err := tx.InsertItem(it); err != nil {
			return err
		}
		seq = it.Seq
		return nil
	})
	return seq
}

func isNotFound(err error) bool { return errors.Is(err, ErrNotFound) }

// openRaw 以只读方式直接打开数据库文件（不经 Open，不迁移、不备份），供测试检查文件内容。
func openRaw(path string) (*sql.DB, error) {
	uri, err := fileURI(path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", uri+"?mode=ro")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, db.Ping()
}
