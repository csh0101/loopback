package skilltext

import _ "embed"

// Name 是 Skill 的 frontmatter name（§8.1）。
const Name = "loopback-tasks"

// markdown 是 skill/loopback-tasks/SKILL.md 的副本（go:embed 不能引用包目录之外的文件）；
// TestC07_EmbeddedCopyMatchesSource 保证两者逐字节相同（§8.1、C-07）。
//
//go:embed SKILL.md
var markdown []byte

// Markdown 返回内嵌的 SKILL.md 原文（§8.1）。每次返回一份新的副本，调用方修改它不影响内嵌内容。
func Markdown() []byte { return append([]byte(nil), markdown...) }
