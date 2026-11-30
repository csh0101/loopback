package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/csh0101/loopback/server/internal/protocol"
)

func TestItemSequenceReservation(t *testing.T) {
	st := newStore(t)
	var seq int64
	mustWrite(t, st, func(tx WriteTx) error { var err error; seq, err = tx.NextItemSeq(); return err })
	insert := func(tx WriteTx) error { it := sampleItem("reserved"); it.Seq = seq; return tx.InsertItem(it) }
	mustWrite(t, st, insert)
	mustWrite(t, st, func(tx WriteTx) error { return tx.ClearAll() })
	if _, err := st.Write(context.Background(), insert); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("reused seq %d: %v", seq, err)
	}
	for _, key := range []string{MetaEventCursor, MetaNextItemSeq, MetaInstanceID, MetaSchemaVersion} {
		if _, err := st.Write(context.Background(), func(tx WriteTx) error { return tx.SetMeta(key, "0") }); err == nil {
			t.Fatalf("changed reserved key %s", key)
		}
	}
}

func TestSingleUnansweredExchange(t *testing.T) {
	st := newStore(t)
	seq := insertItem(t, st, "item")
	ex := Exchange{ItemSeq: seq, Round: 1, AskedAt: t0}
	mustWrite(t, st, func(tx WriteTx) error { return tx.InsertExchange(&ex) })
	next := Exchange{ItemSeq: seq, Round: 2, AskedAt: t0}
	if _, err := st.Write(context.Background(), func(tx WriteTx) error { return tx.InsertExchange(&next) }); !errors.Is(err, ErrDuplicate) {
		t.Fatal(err)
	}
	mustWrite(t, st, func(tx WriteTx) error {
		ex.Withdrawn = true
		if err := tx.UpdateExchange(&ex); err != nil {
			return err
		}
		return tx.InsertExchange(&next)
	})
}

func TestLeaseNeverPersistedInMutationResult(t *testing.T) {
	st := newStore(t)
	for _, method := range []protocol.Method{protocol.MethodTasksClaim, protocol.MethodTasksTrack} {
		mustWrite(t, st, func(tx WriteTx) error {
			return tx.PutIdempotency(&IdempotencyRecord{Method: method, RequestID: string(method), CreatedAt: t0, Result: json.RawMessage(`{"lease":"private-lease-test-marker","cursor":9007199254740993}`)})
		})
		mustRead(t, st, func(tx ReadTx) error {
			r, err := tx.Idempotency("", string(method))
			if err != nil {
				return err
			}
			if string(r.Result) != `{"cursor":9007199254740993,"lease":""}` {
				t.Fatalf("result = %s", r.Result)
			}
			return nil
		})
	}
	for _, path := range []string{st.opts.Path, st.opts.Path + "-wal"} {
		data, err := os.ReadFile(path)
		if err != nil || bytes.Contains(data, []byte("private-lease-test-marker")) {
			t.Fatalf("lease in %s or read failed: %v", path, err)
		}
	}
}

func TestExpiredWriteHandle(t *testing.T) {
	st := newStore(t)
	var saved WriteTx
	mustWrite(t, st, func(tx WriteTx) error { saved = tx; return nil })
	if err := saved.SetMeta("late", "write"); !errors.Is(err, sql.ErrTxDone) {
		t.Fatalf("expired handle: %v", err)
	}
}

func TestRecoveredSavepointPanic(t *testing.T) {
	st := newStore(t)
	_, err := st.Write(context.Background(), func(tx WriteTx) error {
		defer func() { recover() }()
		return tx.Savepoint(func(tx WriteTx) error {
			if err := tx.SetMeta("partial", "x"); err != nil {
				return err
			}
			panic("interrupted")
		})
	})
	if err == nil {
		t.Fatal("committed after panic")
	}
	mustRead(t, st, func(tx ReadTx) error {
		_, ok, err := tx.Meta("partial")
		if ok || tx.Cursor() != 0 {
			t.Fatal("partial write")
		}
		return err
	})
}

func TestOpenRejectsDamagedSequence(t *testing.T) {
	st := newStore(t)
	insertItem(t, st, "live")
	if _, err := st.wconn.ExecContext(context.Background(), `UPDATE meta SET value='1' WHERE key='next_item_seq'`); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	before := fileHash(t, st.opts.Path)
	if db, err := Open(context.Background(), st.opts); db != nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Open = %v, %v", db, err)
	}
	if fileHash(t, st.opts.Path) != before {
		t.Fatal("damaged database modified")
	}
}

func TestFull_StoreSnapshot10000(t *testing.T) {
	st := newStore(t)
	mustWrite(t, st, func(tx WriteTx) error {
		for i := 0; i < 10000; i++ {
			if err := tx.InsertItem(sampleItem("snapshot")); err != nil {
				return err
			}
		}
		return nil
	})
	mustRead(t, st, func(tx ReadTx) error {
		items, err := tx.ListItems(ItemQuery{States: []protocol.State{protocol.StateTodo}})
		if err != nil {
			return err
		}
		counts, err := tx.CountGroups()
		if err != nil {
			return err
		}
		if len(items) != 10000 || counts.Need != 10000 || items[9999].Seq != 10000 || tx.Cursor() != 1 {
			t.Fatalf("snapshot items=%d counts=%+v cursor=%d", len(items), counts, tx.Cursor())
		}
		return nil
	})
}

func TestOpenRejectsInvalidUserVersion(t *testing.T) {
	for _, v := range []string{"-1", "0"} {
		t.Run(v, func(t *testing.T) {
			st := newStore(t)
			if _, err := st.wconn.ExecContext(context.Background(), "PRAGMA user_version="+v); err != nil {
				t.Fatal(err)
			}
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
			before := fileHash(t, st.opts.Path)
			if db, err := Open(context.Background(), st.opts); db != nil || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("unexpected open: %v %v", db, err)
			}
			if fileHash(t, st.opts.Path) != before {
				t.Fatal("invalid database modified")
			}
		})
	}
}
