package outbound

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/sources"
	"github.com/csh0101/loopback/server/internal/store"
)

type p16Replier func(context.Context, protocol.OriginRef, string, string) (sources.ReplyResult, error)

func (f p16Replier) Reply(ctx context.Context, ref protocol.OriginRef, text, key string) (sources.ReplyResult, error) {
	return f(ctx, ref, text, key)
}

func p16Fixture(t *testing.T) (*core.Core, *store.Item, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "db")
	st, err := store.Open(ctx, store.Options{Path: path, BackupDir: filepath.Join(filepath.Dir(path), "backups")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	c := core.New(core.Deps{Store: st, Config: config.Defaults()})
	var item *store.Item
	if _, err = c.Write(ctx, func(tx store.WriteTx) error {
		if err := c.Sources.EnsureBuiltin(ctx, tx); err != nil {
			return err
		}
		id, message := protocol.SourceIDFeishu, "om_original"
		var err error
		item, err = c.Transitions.CreateFromSource(ctx, tx, core.NewSourceItem{Kind: protocol.KindTask, Title: "测试飞书请求", RefKey: message,
			Origin: protocol.Origin{SourceID: &id, SourceType: protocol.SourceTypeFeishu, Ref: &protocol.OriginRef{MessageID: &message},
				Trust: protocol.TrustThirdParty, ContentTrust: protocol.ContentTrustThirdParty}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return c, item, path
}

func p16RequireCode(t *testing.T, err error, code protocol.ErrorCode) {
	t.Helper()
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != code {
		t.Fatalf("got %v, want %s", err, code)
	}
}

func TestP16X03X04ReplyTransactions(t *testing.T) {
	c, item, path := p16Fixture(t)
	ui := core.Principal{Role: protocol.RoleUI}
	ctx := context.Background()
	const body = "unexpected-secret-reply"
	in := &protocol.ItemsReplySourceParams{ItemID: item.ID(), Text: body}
	var calls atomic.Int32
	svc := New(c, p16Replier(func(ctx context.Context, ref protocol.OriginRef, text, key string) (sources.ReplyResult, error) {
		calls.Add(1)
		if text != body || *ref.MessageID != "om_original" {
			t.Errorf("wrong reply payload")
		}
		// Write in the provider callback to verify the first transaction released
		// the writer and made the pending operation observable.
		if _, err := c.Write(ctx, func(tx store.WriteTx) error {
			row, err := tx.Outbound(key)
			if err == nil && row.State != store.OutboundPending {
				t.Errorf("state before send: %s", row.State)
			}
			return err
		}); err != nil {
			t.Error(err)
		}
		switch key {
		case "refused":
			return sources.ReplyResult{}, &sources.ReplyError{ProviderCode: 230001, Message: body}
		case "timeout":
			return sources.ReplyResult{}, context.DeadlineExceeded
		default:
			return sources.ReplyResult{ProviderMessageID: "om_ref"}, nil
		}
	}))
	for i := 0; i < 2; i++ {
		got, err := svc.Reply(ctx, ui, "sent", in)
		if err != nil || got.OutboundID != "sent" || got.State != "sent" || got.Cursor <= 0 {
			t.Fatalf("sent: %+v %v", got, err)
		}
		_, err = svc.Reply(ctx, ui, "timeout", in)
		p16RequireCode(t, err, protocol.CodeSendOutcomeUnknown)
		_, err = svc.Reply(ctx, ui, "refused", in)
		p16RequireCode(t, err, protocol.CodeSendFailed)
		var pe *protocol.Error
		errors.As(err, &pe)
		if pe.Details[protocol.DetailProviderCode] != 230001 {
			t.Fatalf("provider code not retained: %+v", pe)
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("provider got %d requests", calls.Load())
	}
	changed := *in
	changed.Text = "another body"
	_, err := svc.Reply(ctx, ui, "sent", &changed)
	p16RequireCode(t, err, protocol.CodeBadRequest)
	_, err = New(c, nil).Reply(ctx, ui, "not-connected", in)
	p16RequireCode(t, err, protocol.CodeSourceUnavailable)
	if err = c.Store.Read(ctx, func(tx store.ReadTx) error {
		timeline, err := tx.Timeline(item.Seq)
		if err != nil {
			return err
		}
		replies := 0
		for _, event := range timeline {
			if event.Type == protocol.TLItemReplySent {
				replies++
			}
		}
		if replies != 1 {
			t.Errorf("got %d successful timeline entries", replies)
		}
		for id, state := range map[string]store.OutboundState{"timeout": store.OutboundUnknown, "sent": store.OutboundSent, "refused": store.OutboundFailed} {
			row, err := tx.Outbound(id)
			if err != nil {
				return err
			}
			if row.State != state || len(row.TextSHA256) != 64 {
				t.Errorf("outbound %s: %+v", id, row)
			}
		}
		export, err := c.DataLife.Export(ctx, tx, &protocol.DataExportParams{})
		if err == nil && bytes.Contains([]byte(export.Chunk), []byte(body)) {
			t.Error("reply body found in export")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{path, path + "-wal"} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte(body)) {
			t.Fatalf("reply body found in %s", filepath.Base(file))
		}
	}
}

func TestP16X03ConcurrentAndRestart(t *testing.T) {
	c, item, _ := p16Fixture(t)
	ui := core.Principal{Role: protocol.RoleUI}
	in := &protocol.ItemsReplySourceParams{ItemID: item.ID(), Text: "reply"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	entered, release := make(chan struct{}, 1), make(chan struct{})
	svc := New(c, p16Replier(func(ctx context.Context, _ protocol.OriginRef, _ string, key string) (sources.ReplyResult, error) {
		if key != "pending" {
			t.Errorf("unexpected send after restart: %s", key)
			return sources.ReplyResult{}, sources.ErrDefinite
		}
		select {
		case entered <- struct{}{}:
		default:
			t.Error("duplicate send")
		}
		select {
		case <-release:
			return sources.ReplyResult{}, context.DeadlineExceeded
		case <-ctx.Done():
			return sources.ReplyResult{}, ctx.Err()
		}
	}))
	reply := make(chan error, 1)
	go func() { _, err := svc.Reply(ctx, ui, "pending", in); reply <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("provider not reached")
	}
	_, err := svc.Reply(ctx, ui, "pending", in)
	p16RequireCode(t, err, protocol.CodeSendOutcomeUnknown)
	close(release)
	p16RequireCode(t, <-reply, protocol.CodeSendOutcomeUnknown)
	if _, err = c.Write(ctx, func(tx store.WriteTx) error {
		original, err := tx.Outbound("pending")
		if err != nil {
			return err
		}
		original.ID, original.State = "before-crash", store.OutboundPending
		return tx.InsertOutbound(original)
	}); err != nil {
		t.Fatal(err)
	}
	if err = svc.MarkPendingUnknown(ctx); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Reply(ctx, ui, "before-crash", in)
	p16RequireCode(t, err, protocol.CodeSendOutcomeUnknown)
}
