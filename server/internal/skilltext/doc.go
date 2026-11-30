// Package skilltext 内嵌接入 Skill 原文 skill/loopback-tasks/SKILL.md，供 `loopbackctl skill print` 输出
// （SPEC §8.1、C-07：与源文件逐字节相同）。
//
// go:embed 不能引用包目录之外的文件，实现方（P15）在本目录放一份副本并用测试保证与源文件一致。
// 本文件只冻结接口。
package skilltext
