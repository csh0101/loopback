// Package config 负责静态配置、路径解析和用户设置的默认值与校验（SPEC §14）。
//
// 三端（App、服务、CLI）MUST 使用同一套路径解析规则（§14.1、§7.1）；Go 端以本包为准，
// Swift 端用 server/testdata/paths/ 的金样例对齐（P-12）。
//
// 本文件只冻结接口；实现由 P04（server/internal/config/**）完成。本包只依赖 protocol。
package config
