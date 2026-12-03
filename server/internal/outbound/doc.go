// Package outbound 实现「回复来源」的两阶段对外发送记录（SPEC §9.7、§18.11、§17.7、§4.1.11）。
//
// 本文件只冻结接口；实现由 P16（server/internal/outbound/**）完成。
package outbound
