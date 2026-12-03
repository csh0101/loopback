package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestEventLogLimit(t *testing.T) {
	st := newStore(t)
	mustWrite(t, st, func(tx WriteTx) error {
		for i := range 505 {
			if err := tx.AppendEventLog(t0, fmt.Sprint(i)); err != nil {
				return err
			}
		}
		return nil
	})
	rollback := errors.New("rollback")
	_, err := st.Write(context.Background(), func(tx WriteTx) error {
		if err := tx.AppendEventLog(t0, "505"); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	mustRead(t, st, func(tx ReadTx) error {
		logs, err := tx.EventLog(0)
		if err != nil {
			return err
		}
		if len(logs) != 500 || logs[0].Text != "5" || logs[499].Text != "504" {
			return fmt.Errorf("unexpected retained logs: count %d", len(logs))
		}
		return nil
	})
}
