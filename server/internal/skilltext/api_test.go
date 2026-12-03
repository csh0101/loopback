package skilltext

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// sourcePath 是 Skill 原文的位置（SPEC §8.1）。
const sourcePath = "../../../skill/loopback-tasks/SKILL.md"

// TestC07_EmbeddedCopyMatchesSource 覆盖 §19.9 C-07 的前半：内嵌副本与 skill/loopback-tasks/SKILL.md 逐字节相同。
// 修改 Skill 时，把 skill/loopback-tasks/SKILL.md 复制到本目录的 SKILL.md。
func TestC07_EmbeddedCopyMatchesSource(t *testing.T) {
	src, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(Markdown(), src) {
		t.Fatalf("server/internal/skilltext/SKILL.md 与 %s 不一致：请复制原文", sourcePath)
	}
	local, err := os.ReadFile("SKILL.md")
	if err != nil || !bytes.Equal(local, src) {
		t.Fatalf("本目录的 SKILL.md 与原文不一致（err=%v）", err)
	}
}

// TestMarkdownFrontmatter 覆盖 §8.1：frontmatter 的 name 与 description。
func TestMarkdownFrontmatter(t *testing.T) {
	md := string(Markdown())
	if !strings.HasPrefix(md, "---\nname: "+Name+"\n") {
		t.Fatalf("frontmatter 应以 name: %s 开头", Name)
	}
	end := strings.Index(md[4:], "\n---\n")
	if end < 0 {
		t.Fatal("frontmatter 没有结束标记")
	}
	front := md[:end+4]
	for _, want := range []string{"通过 loopbackctl 领取、汇报并提交回环任务", "提交后只会进入等待验收", "只有用户可以闭环"} {
		if !strings.Contains(front, "description:") || !strings.Contains(front, want) {
			t.Fatalf("description 缺少 %q", want)
		}
	}
}

// TestMarkdownReturnsCopy：调用方修改返回值不影响内嵌内容。
func TestMarkdownReturnsCopy(t *testing.T) {
	a := Markdown()
	a[0] = 'X'
	if Markdown()[0] != '-' {
		t.Fatal("Markdown 返回了内嵌内容本身")
	}
}
