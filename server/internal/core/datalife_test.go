package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/csh0101/loopback/server/internal/config"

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

// TestP13_JSONStringLenInvalidUTF8FollowsEncoder：非法 UTF-8 字节编码后是 `\ufffd`（6 字节）还是字面 U+FFFD（3 字节）
// 取决于 encoding/json 的实现（Go 1.27 起默认 jsonv2），只能以运行中的编码器为准；写死任一值都会在另一种工具链下算错。
func TestP13_JSONStringLenInvalidUTF8FollowsEncoder(t *testing.T) {
	probe, err := json.Marshal("\xff")
	if err != nil {
		t.Fatal(err)
	}
	if jsonInvalidByteLen != len(probe)-2 {
		t.Fatalf("jsonInvalidByteLen = %d, encoder gives %d (%s)", jsonInvalidByteLen, len(probe)-2, probe)
	}
	for _, s := range []string{
		"\xff", "\xff\xff", "\xff\xfe", "a\xc0\x80b", "\xed\xa0\x80", "\xf4\x90\x80\x80",
		"e\xf0\x9f\x98f", "\xc2", "\xe0\x80", "\x80\x80\x80",
		"中\xff文😀\xfe", "\xff\"\\\n\t\x00\x1f<>&", "\xff\u2028\xfe",
	} {
		b, _ := json.Marshal(s)
		if got, want := JSONStringLen(s), len(b)-2; got != want {
			t.Fatalf("JSONStringLen(%q) = %d, want %d (%s)", s, got, want, b)
		}
	}
}

// TestP13_JSONStringLenEveryRuneMatchesEncoder：逐个码点和单字节与编码器比对，覆盖 \b、\f 这类两字节转义、
// 0x7f（不转义）、U+2028/2029 和全部多字节字符。
func TestP13_JSONStringLenEveryRuneMatchesEncoder(t *testing.T) {
	check := func(s string) {
		t.Helper()
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := JSONStringLen(s), len(b)-2; got != want {
			t.Fatalf("JSONStringLen(%q) = %d, want %d (%s)", s, got, want, b)
		}
	}
	for b := 0; b < 256; b++ {
		check(string([]byte{byte(b)}))
	}
	for r := rune(0); r <= utf8.MaxRune; r++ {
		if r >= 0xD800 && r <= 0xDFFF {
			continue
		}
		check(string(r))
	}
}

// TestP13_SplitChunkReassembly：含多字节、转义和非法字节的文本按 1..64 的预算分片后，每片都落在逐字符解码的边界上、
// 按编码器实际输出不超预算、不会提前停下，拼接结果与原文逐字节一致。导出文本经 MarshalExport 后一定是合法 UTF-8，
// 对它来说这个边界就是 utf8.RuneStart 的位置。
func TestP13_SplitChunkReassembly(t *testing.T) {
	encodedLen := func(s string) int {
		t.Helper()
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		return len(b) - 2
	}
	decodeBounds := func(s string) map[int]bool {
		bounds := map[int]bool{0: true, len(s): true}
		for i := 0; i < len(s); {
			_, size := utf8.DecodeRuneInString(s[i:])
			i += size
			bounds[i] = true
		}
		return bounds
	}
	texts := []string{
		"",
		"a",
		"中",
		"中文😀\"\\<>&\b\f\n\r\t\x00\x1f\x7f\u2028\u2029",
		strings.Repeat("中😀\"\\\b<>&\xff\xfe\xc0\x80\xed\xa0\x80", 40),
	}
	for _, text := range texts {
		bounds := decodeBounds(text)
		for budget := 1; budget <= 64; budget++ {
			off := 0
			for off < len(text) {
				end := splitChunk(text, off, budget)
				if end == off {
					// 预算连下一个字符都放不下：不前进是预期（Export 会报预算过小），换下一个预算。
					_, size := utf8.DecodeRuneInString(text[off:])
					if c := encodedLen(text[off : off+size]); c <= budget {
						t.Fatalf("budget %d: stuck at %d although the next rune costs only %d", budget, off, c)
					}
					break
				}
				if !bounds[off] || !bounds[end] {
					t.Fatalf("budget %d: split inside a rune at %d..%d", budget, off, end)
				}
				if utf8.ValidString(text) && (!utf8.RuneStart(text[off]) || (end < len(text) && !utf8.RuneStart(text[end]))) {
					t.Fatalf("budget %d: valid text but %d..%d is not on a rune start", budget, off, end)
				}
				if n := encodedLen(text[off:end]); n > budget {
					t.Fatalf("budget %d: chunk %q encodes to %d bytes", budget, text[off:end], n)
				}
				if end < len(text) {
					r, size := utf8.DecodeRuneInString(text[end:])
					if n := encodedLen(text[off:end]) + jsonRuneLen(r, size); n <= budget {
						t.Fatalf("budget %d: stopped early at %d (%d bytes used, next rune costs %d)", budget, end, n-jsonRuneLen(r, size), jsonRuneLen(r, size))
					}
				}
				off = end
			}
		}
	}
}

// TestD04_ExportChunksWithEscapesAndInvalidUTF8：导出文本里有多字节、需转义字符和非法字节时，
// 每片作为 rpc 响应封包后不超过预算，拼接后是合法 JSON 且内容与原文一致。
func TestD04_ExportChunksWithEscapesAndInvalidUTF8(t *testing.T) {
	e := newP3(t)
	e.c.Config.RPCMaxLineBytes = 65536
	src := protocol.SourceIDManual
	title := fmt.Sprintf("标题 中😀\"\\<>&\b\f\u2028 \xff\xfe")
	for range 40 {
		e.write(func(tx store.WriteTx) error {
			_, err := e.c.Transitions.CreateFromSource(e.ctx, tx, NewSourceItem{Kind: protocol.KindTask, Title: title,
				Summary: strings.Repeat("摘要😀\"<", 40), Origin: protocol.Origin{SourceID: &src, SourceType: protocol.SourceTypeManual,
					ChannelLabel: "手动记录", Trust: protocol.TrustOwner, ContentTrust: protocol.ContentTrustOwner}, Reason: "t", Actor: ActorSystem})
			return err
		})
	}
	var text strings.Builder
	var cursor *string
	pages := 0
	for {
		var res *protocol.DataExportResult
		e.read(func(tx store.ReadTx) error {
			var err error
			res, err = e.c.DataLife.Export(context.Background(), tx, &protocol.DataExportParams{Cursor: cursor})
			return err
		})
		pages++
		line, _ := json.Marshal(res)
		if len(line) > e.c.Config.RPCMaxLineBytes {
			t.Fatalf("page %d: rpc line is %d bytes, limit %d", pages, len(line), e.c.Config.RPCMaxLineBytes)
		}
		chunkLen, _ := json.Marshal(res.Chunk)
		if len(chunkLen)-2 > ExportChunkBudget(e.c.Config) {
			t.Fatalf("page %d: chunk encodes to %d bytes, budget %d", pages, len(chunkLen)-2, ExportChunkBudget(e.c.Config))
		}
		if !utf8.ValidString(res.Chunk) {
			t.Fatalf("page %d: chunk is not valid UTF-8: %q", pages, res.Chunk)
		}
		text.WriteString(res.Chunk)
		if res.Next == nil {
			break
		}
		cursor = res.Next
	}
	if pages < 2 {
		t.Fatalf("expected several pages, got %d", pages)
	}
	var doc ExportDocument
	if err := json.Unmarshal([]byte(text.String()), &doc); err != nil {
		t.Fatalf("export JSON: %v", err)
	}
	if len(doc.Items) != 40 {
		t.Fatalf("export has %d items, want 40", len(doc.Items))
	}
	for _, it := range doc.Items {
		if !strings.Contains(it.Title, "中😀") || !strings.Contains(it.Title, "\ufffd") {
			t.Fatalf("title lost characters: %q", it.Title)
		}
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

// ---- AM-011：提交之后才删除成果文件 ----

// am011Arts 是成果服务的替身：实现 ArtifactHooks 与可选的 PendingFileDeleter，调用时记录当时已提交的状态。
type am011Arts struct {
	nopArtifacts
	c       *Core
	calls   int
	seenAt  []int64 // 每次调用时读到的已提交 event_cursor
	itemsAt []int   // 每次调用时读到的事项数
	err     error
}

func (a *am011Arts) DeletePendingFiles(ctx context.Context) error {
	a.calls++
	_ = a.c.Store.Read(ctx, func(tx store.ReadTx) error {
		items, err := tx.ListItems(store.ItemQuery{})
		a.seenAt = append(a.seenAt, tx.Cursor())
		a.itemsAt = append(a.itemsAt, len(items))
		return err
	})
	return a.err
}

func newAM011(t *testing.T) (*p3Env, *am011Arts, *atomic.Bool) {
	t.Helper()
	dir := t.TempDir()
	fail := &atomic.Bool{}
	st, err := store.Open(context.Background(), store.Options{Path: filepath.Join(dir, "loopback.db"), BackupDir: filepath.Join(dir, "backups"),
		BeforeCommit: func() error {
			if fail.Load() {
				return errors.New("injected commit failure")
			}
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &p3Env{t: t, st: st, clk: NewFakeClock(p3T0, nil), notes: &p3Notifier{}, arts: &p3Artifacts{}, ids: map[string]string{}, ctx: context.Background()}
	arts := &am011Arts{}
	cfg := config.Defaults()
	cfg.Paths.DataDir = dir
	e.c = New(Deps{Store: st, Config: cfg, Clock: e.clk, Version: "test", Artifacts: arts, Snooze: p3Snooze})
	arts.c = e.c
	e.write(func(tx store.WriteTx) error {
		return tx.UpsertSource(&store.Source{ID: protocol.SourceIDManual, Type: protocol.SourceTypeManual, DisplayName: "手动记录",
			Letter: "M", Status: protocol.SourceOK, StatusSince: p3T0})
	})
	return e, arts, fail
}

func TestAM011_ClearDeletesFilesAfterCommit(t *testing.T) {
	e, arts, fail := newAM011(t)
	for range 3 {
		e.create(protocol.AssignToSelf, "")
	}
	clear := func() error {
		_, err := e.st.Write(e.ctx, func(tx store.WriteTx) error {
			return e.c.DataLife.Clear(e.ctx, tx, e.ui(), &protocol.DataClearParams{Confirm: protocol.DataClearConfirm})
		})
		if err != nil {
			return err
		}
		return PostClear(e.ctx, e.c, nil)
	}
	// 提交失败：回滚，不删除任何文件。
	fail.Store(true)
	if err := clear(); err == nil {
		t.Fatal("injected commit failure was ignored")
	}
	fail.Store(false)
	if arts.calls != 0 {
		t.Fatalf("DeletePendingFiles called %d times after a failed commit", arts.calls)
	}
	// 成功：提交之后调用一次，调用时已能读到清除后的状态。
	before := e.cursorNow()
	if err := clear(); err != nil {
		t.Fatal(err)
	}
	if arts.calls != 1 || arts.itemsAt[0] != 0 || arts.seenAt[0] != before+1 {
		t.Fatalf("calls=%d items=%v cursor=%v (before %d)", arts.calls, arts.itemsAt, arts.seenAt, before)
	}
	// 出错只记日志，不影响结果。
	arts.err = errors.New("disk busy")
	if err := clear(); err != nil {
		t.Fatalf("DeletePendingFiles error must not fail the clear: %v", err)
	}
}

func (e *p3Env) cursorNow() int64 {
	var c int64
	e.read(func(tx store.ReadTx) error { c = tx.Cursor(); return nil })
	return c
}

func TestP13ClearInvalidatesExportCursor(t *testing.T) {
	e, _, _ := newAM011(t)
	e.c.Config.RPCMaxLineBytes = ResponseReserve + 256
	e.create(protocol.AssignToSelf, "")
	var cursor *string
	e.read(func(tx store.ReadTx) error {
		part, err := e.c.DataLife.Export(e.ctx, tx, &protocol.DataExportParams{})
		if err == nil {
			cursor = part.Next
		}
		return err
	})
	if cursor == nil {
		t.Fatal("expected multiple export chunks")
	}
	e.write(func(tx store.WriteTx) error {
		return e.c.DataLife.Clear(e.ctx, tx, e.ui(), &protocol.DataClearParams{Confirm: protocol.DataClearConfirm})
	})
	e.read(func(tx store.ReadTx) error {
		_, err := e.c.DataLife.Export(e.ctx, tx, &protocol.DataExportParams{Cursor: cursor})
		wantCode(t, err, protocol.CodeBadRequest)
		return nil
	})
}
