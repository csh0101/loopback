package e2e

import (
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"os/exec"
	"path/filepath"
	"testing"
	"unicode"
)

// TestI2_NormalizeTextStripsBidiControl 覆盖 AM-022：§4.2 的规范化统一去掉 Unicode Bidi_Control
// （U+061C、U+200E、U+200F、U+202A–U+202E、U+2066–U+2069），其余规则不变。
func TestI2_NormalizeTextStripsBidiControl(t *testing.T) {
	for _, tc := range []struct {
		in        string
		firstLine bool
		want      string
	}{
		{"\u202Eevil\u202C name", false, "evil name"},
		{"a\u2066b\u2069c", false, "abc"},
		{"\u200E\u200F\u061C", false, ""},
		{"  x \u202A\n y\u202B  ", false, "x y"},
		{"标题\u2067\u2068\n第二行", true, "标题"},
		{"tab\there\x00\x7f\u0085", false, "tab here"},
		{"普通 文字", false, "普通 文字"},
	} {
		if got := core.NormalizeText(tc.in, tc.firstLine); got != tc.want {
			t.Errorf("NormalizeText(%q, %v) = %q, want %q", tc.in, tc.firstLine, got, tc.want)
		}
	}
	// 表内每个 Bidi_Control 码点都被去掉。
	for _, rt := range unicode.Bidi_Control.R16 {
		for r := rune(rt.Lo); r <= rune(rt.Hi); r += rune(rt.Stride) {
			if got := core.NormalizeText("a"+string(r)+"b", false); got != "ab" {
				t.Errorf("U+%04X 未被去掉：%q", r, got)
			}
		}
	}
}

// Reopen a pre-AM-022 database. Updating only the registration and create paths
// leaves previously persisted controls visible in subscriptions, details and CLI views.
func TestE2E10LegacyViews(t *testing.T) {
	s := i2Start(t)
	ui := s.ui()
	agent := s.agent(ui, "worker")
	src := protocol.SourceIDCLIPrefix + s.source(ui, "bot")
	id := i2Assigned(ui, agent, "before")
	s.p.stop()
	sql := "UPDATE clients SET display_name='显'||char(8238)||'示',letter=char(8295)||'名';" +
		"UPDATE sources SET display_name='来'||char(8238)||'源',letter=char(8295)||'源' WHERE type='cli';" +
		"UPDATE items SET title='标'||char(8294)||'题' WHERE title='before';"
	cmd := exec.Command("/usr/bin/sqlite3", filepath.Join(s.d.Data, "loopback.db"), sql)
	cmd.Env = s.d.env()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("seed legacy database: %v %s", err, out)
	}
	s.boot()
	ui = s.ui()
	sub := s.subscribe()
	sub.mu.Lock()
	cl, source, item := sub.clients[agent], sub.sources[src], sub.items[id]
	sub.mu.Unlock()
	if cl.DisplayName != "显示" || cl.Letter != "名" || source.DisplayName != "来源" || source.Letter != "源" {
		t.Error("legacy client/source projection")
	}
	if item.Title != "标题" || item.Assignee == nil || item.Assignee.DisplayName != "显示" || item.Assignee.Letter != "名" {
		t.Error("legacy item projection")
	}
	var task protocol.TasksGetResult
	s.ctlJSON(&task, "--agent", "worker", "tasks", "get", id)
	if task.Task.Title != "标题" {
		t.Error("legacy task projection")
	}
}
