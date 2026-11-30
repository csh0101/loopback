package skilltext

// Name 是 Skill 的 frontmatter name（§8.1）。
const Name = "loopback-tasks"

// placeholder 在 P15 写好 SKILL.md 之前使用。
const placeholder = "---\nname: loopback-tasks\ndescription: 占位，等待 P15 写入正文\n---\n"

// Markdown 返回内嵌的 SKILL.md 原文（§8.1）。
func Markdown() []byte { return []byte(placeholder) }
