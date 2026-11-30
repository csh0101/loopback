package core

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// TestP13_JSONStringLenMatchesEncoder：导出分片按 encoding/json 的实际转义长度计算预算（§6.1、§14.1）。
func TestP13_JSONStringLenMatchesEncoder(t *testing.T) {
	samples := []string{"", "abc", "中文<>&\"\\\n\r\t\x00\x1f", "  ", "emoji 😀", string([]byte{0xff, 'a'})}
	r := rand.New(rand.NewPCG(1, 2))
	alphabet := []rune("ab中<>&\"\\\n\t\x01 😀 ")
	for range 200 {
		var sb strings.Builder
		for range r.IntN(50) {
			sb.WriteRune(alphabet[r.IntN(len(alphabet))])
		}
		samples = append(samples, sb.String())
	}
	for _, s := range samples {
		b, _ := json.Marshal(s)
		if got, want := JSONStringLen(s), len(b)-2; got != want {
			t.Fatalf("JSONStringLen(%q) = %d, want %d", s, got, want)
		}
	}
	// splitChunk 不切开多字节字符，且转义后不超过预算。
	s := strings.Repeat("中<", 100)
	for budget := 1; budget < 50; budget++ {
		end := splitChunk(s, 0, budget)
		b, _ := json.Marshal(s[:end])
		if len(b)-2 > budget {
			t.Fatalf("budget %d: end %d, encoded %d", budget, end, len(b)-2)
		}
		if end < len(s) {
			r, size := []rune(s[end:])[0], len(string([]rune(s[end:])[0]))
			if len(b)-2+jsonRuneLen(r, size) <= budget {
				t.Fatalf("budget %d: stopped early at %d", budget, end)
			}
		}
	}
}

func TestP13_NextRetentionAt(t *testing.T) {
	sh, _ := time.LoadLocation("Asia/Shanghai")
	cases := []struct{ now, want string }{
		{"2026-11-02T02:00:00Z", "2026-11-02T19:30:00Z"}, // 10:00 本地 → 当天 03:30 已过，次日 03:30（UTC 前一天 19:30）
		{"2026-11-01T19:29:59Z", "2026-11-01T19:30:00Z"}, // 03:29:59 本地 → 当天 03:30
		{"2026-11-01T19:30:00Z", "2026-11-02T19:30:00Z"}, // 恰好 03:30 → 下一天
	}
	for _, c := range cases {
		now, _ := time.Parse(time.RFC3339, c.now)
		if got := NextRetentionAt(now, sh).Format(time.RFC3339); got != c.want {
			t.Fatalf("NextRetentionAt(%s) = %s, want %s", c.now, got, c.want)
		}
	}
}

// TestP13_RetentionPurgesClosedOnly：保留期清理删除到期的 done 事项，不删未闭环事项；forever 不删；
// 时钟回拨不会重复执行（SPEC §13.4，D-03 的服务端部分）。
func TestP13_RetentionPurgesClosedOnly(t *testing.T) {
	e := newP3(t)
	old := e.create(protocol.AssignToSelf, "")
	e.must(func(tx store.WriteTx) (*store.Item, error) {
		it, _ := tx.Item(old)
		return e.c.Transitions.Accept(e.ctx, tx, e.ui(), &protocol.ItemActionParams{ItemID: id(old), ExpectedVersion: &it.Version})
	})
	openSeq := e.create(protocol.AssignToSelf, "")
	e.clk.Advance(31 * 24 * time.Hour)

	run := func(force bool) bool {
		var ran bool
		e.write(func(tx store.WriteTx) error {
			var err error
			ran, _, err = RunRetentionIfDue(e.ctx, e.c, tx, force)
			return err
		})
		return ran
	}
	// forever：不删。
	e.write(func(tx store.WriteTx) error { return tx.PutSettings(protocol.Settings{protocol.SettingPrivacyRetention: "forever"}) })
	if !run(true) {
		t.Fatal("forced run should run")
	}
	if e.item(old) == nil {
		t.Fatal("forever must keep done items")
	}
	e.write(func(tx store.WriteTx) error { return tx.PutSettings(protocol.Settings{protocol.SettingPrivacyRetention: "30d"}) })
	// next_retention_at 在未来：不执行。
	if run(false) {
		t.Fatal("retention ran before next_retention_at")
	}
	e.clk.Advance(24 * time.Hour)
	if !run(false) {
		t.Fatal("retention did not run when due")
	}
	e.read(func(tx store.ReadTx) error {
		if _, err := tx.Item(old); err != store.ErrNotFound {
			t.Fatalf("expired done item kept: %v", err)
		}
		if _, err := tx.Item(openSeq); err != nil {
			t.Fatalf("open item deleted: %v", err)
		}
		return nil
	})
	// 时钟回拨一天：next_retention_at 仍在未来，不重复执行。
	e.clk.SetWall(e.clk.Now().Add(-24 * time.Hour))
	if run(false) {
		t.Fatal("retention re-ran after clock went backwards")
	}
	if err := SweepFileDeletions(e.ctx, e.c); err != nil {
		t.Fatal(err)
	}
}

// TestP13_ArchiveTruncatesAtLineLimit：一页超出发出行上限时提前截断并给出 next（§6.1、§6.5.4）。
func TestP13_ArchiveTruncatesAtLineLimit(t *testing.T) {
	e := newP3(t)
	e.c.Config.RPCMaxLineBytes = 65536
	src := protocol.SourceIDManual
	for i := range 120 {
		e.write(func(tx store.WriteTx) error {
			it, err := e.c.Transitions.CreateFromSource(e.ctx, tx, NewSourceItem{Kind: protocol.KindTask, Title: fmt.Sprintf("归档 %d", i),
				Summary: strings.Repeat("长<", 250), Origin: protocol.Origin{SourceID: &src, SourceType: protocol.SourceTypeManual,
					ChannelLabel: "手动记录", Trust: protocol.TrustOwner, ContentTrust: protocol.ContentTrustOwner}, Reason: "t", Actor: ActorSystem})
			if err != nil {
				return err
			}
			_, err = e.c.Transitions.Dismiss(e.ctx, tx, e.ui(), &protocol.ItemActionParams{ItemID: id(it.Seq), ExpectedVersion: &it.Version})
			return err
		})
		e.clk.Advance(time.Second)
	}
	seen := map[string]bool{}
	var before *protocol.ArchiveCursor
	pages := 0
	for {
		var res *protocol.ItemsArchiveResult
		e.read(func(tx store.ReadTx) error {
			var err error
			res, err = e.c.DataLife.Archive(e.ctx, tx, &protocol.ItemsArchiveParams{Before: before, Limit: ptrInt(200)})
			return err
		})
		pages++
		b, _ := json.Marshal(res)
		if len(b) > 65536-ResponseReserve {
			t.Fatalf("page %d is %d bytes", pages, len(b))
		}
		for _, it := range res.Items {
			if seen[it.ID] {
				t.Fatalf("duplicate %s", it.ID)
			}
			seen[it.ID] = true
		}
		if res.Next == nil {
			break
		}
		before = res.Next
	}
	if len(seen) != 120 || pages < 2 {
		t.Fatalf("archive returned %d items in %d pages", len(seen), pages)
	}
}

func ptrInt(v int) *int { return &v }

// TestD04_ExportCursorAndConsistency：导出游标在同一份快照上推进，中途的写入不影响拼接结果（§13.4）。
func TestD04_ExportCursorAndConsistency(t *testing.T) {
	e := newP3(t)
	e.c.Config.RPCMaxLineBytes = 65536
	for range 80 {
		e.create(protocol.AssignToSelf, "")
	}
	var text strings.Builder
	var cursor *string
	first := true
	for {
		var res *protocol.DataExportResult
		e.read(func(tx store.ReadTx) error {
			var err error
			res, err = e.c.DataLife.Export(context.Background(), tx, &protocol.DataExportParams{Cursor: cursor})
			return err
		})
		b, _ := json.Marshal(res.Chunk)
		if len(b) > ExportChunkBudget(e.c.Config)+2 {
			t.Fatalf("chunk too large: %d", len(b))
		}
		text.WriteString(res.Chunk)
		if first {
			first = false
			e.create(protocol.AssignToSelf, "") // 导出过程中的新写入不进入这次导出
		}
		if res.Next == nil {
			break
		}
		cursor = res.Next
	}
	var doc ExportDocument
	if err := json.Unmarshal([]byte(text.String()), &doc); err != nil {
		t.Fatalf("export JSON: %v", err)
	}
	if len(doc.Items) != 80 || doc.Format != ExportFormat || doc.Version != ExportVersion {
		t.Fatalf("export: %d items, %s v%d", len(doc.Items), doc.Format, doc.Version)
	}
	if cursor == nil {
		t.Fatal("expected more than one chunk")
	}
	// 用完的游标失效。
	e.read(func(tx store.ReadTx) error {
		_, err := e.c.DataLife.Export(context.Background(), tx, &protocol.DataExportParams{Cursor: cursor})
		wantCode(t, err, protocol.CodeBadRequest)
		return nil
	})
}
