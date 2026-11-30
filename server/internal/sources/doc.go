// Package sources 定义来源适配器的内部契约（SPEC §9.1）。具体适配器在子包里（v1：sources/feishu）。
//
// 分层（§3.5）：internal/sources/* 不依赖 rpc。适配器 MUST NOT 直接写数据库，规范化的消息交给 core
// 在单写事务里建事项并推进水位。本包为 P00 冻结的接口文件。
package sources
