// Package feishu 是飞书机器人来源适配器：长连接与状态、规则引擎、表情取原消息、水位与补齐、
// 配对与 owner 确认、回复来源、SDK 日志脱敏（SPEC §9.4、§9.5、§9.7、§18.8）。
//
// 分层（§3.5）：不依赖 rpc；不直接写数据库，经 core 在单写事务里建事项与推进水位。
// 本文件只冻结接口；实现由 P16（server/internal/sources/feishu/**）完成。
package feishu
