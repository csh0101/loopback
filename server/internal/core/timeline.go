package core

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func init() { newTimeline = func(c *Core) Timeline { return &timeline{c} } }

// timeline 实现 Timeline（SPEC §4.1.7、I-5）。
type timeline struct{ c *Core }

// Append 追加一条时间线事件（SPEC §4.1.7、§5 第 3 步、I-5）。at 取注入时钟的墙钟；
// 事件的 cursor 由存储填为本事务的 event_cursor，撤销时据此删除（§5.7）。
func (t *timeline) Append(_ context.Context, tx store.WriteTx, item *store.Item, actor string, typ protocol.TimelineType, text string, data protocol.Object) error {
	if actor == "" {
		actor = ActorSystem
	}
	return tx.AppendTimeline(&store.TimelineEvent{
		ItemSeq: item.Seq, At: t.c.Clock.Now(), Actor: actor, Type: typ, Text: text, Data: data,
	})
}

// ---- 文本规范化（SPEC §4.2） ----

// Ellipsis 是截断时追加的省略号，计入长度（SPEC §4.2 第 4 步）。
const Ellipsis = "…"

// NormalizeText 按 SPEC §4.2 规范化文本：firstLine 为 true 时先切出第一行；去掉 C0/C1 控制字符
// 与 Unicode Bidi_Control 双向控制符（AM-022），换行替换为空格；连续空白合并为一个空格并去掉首尾空白。
// 不截断（截断见 TruncateRunes）。
func NormalizeText(s string, firstLine bool) string {
	if firstLine {
		if i := strings.IndexAny(s, "\r\n"); i >= 0 {
			s = s[:i]
		}
	}
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' || unicode.IsSpace(r) {
			space = true
			continue
		}
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) || unicode.Is(unicode.Bidi_Control, r) {
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

// TruncateRunes 按 Unicode 码点截断到 max（含末尾的「…」），SPEC §4.2 第 4 步。max<=0 时返回空串。
func TruncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	rs := []rune(s)
	return strings.TrimRight(string(rs[:max-1]), " ") + Ellipsis
}

// NormalizeTruncate 规范化后截断到 max 个码点（SPEC §4.2、§9.5.3）。
func NormalizeTruncate(s string, max int, firstLine bool) string {
	return TruncateRunes(NormalizeText(s, firstLine), max)
}

// prefix 返回文案里引用的「前 n 字」（SPEC §5.3 T10、T16 的文案），按 §4.2 规范化后截断。
func prefix(s string, n int) string { return NormalizeTruncate(s, n, false) }

// runeLen 返回码点数。
func runeLen(s string) int { return utf8.RuneCountInString(s) }
