// Package rpc 是 Unix socket 上的协议服务：NDJSON 帧与上限、双向 uid 校验、身份认证与权限矩阵、
// 限速、按方法分派、订阅与快照分片（SPEC §6、§18.2、§17.2、§17.8）。
//
// 文件归属：
//   - api.go、doc.go、dispatch.go：P00（冻结：服务入口、Env、handler 签名、方法登记表）
//   - server.go、framing.go、auth.go、ratelimit.go、handlers_common.go：P02
//   - handlers_tasks.go：P07；handlers_artifacts.go：P09；handlers_notify.go：P11；
//     handlers_clients.go：P12；handlers_items.go、subscribe.go：P13；handlers_sources.go：P14；
//     handlers_feishu.go：P16
//
// handler 文件在 init() 里调用 RegisterTx / RegisterCall / RegisterStream 把自己登记进 Default，
// 不改 dispatch.go。每个方法由哪个文件实现见 dispatch.go 的 Owners。
package rpc
