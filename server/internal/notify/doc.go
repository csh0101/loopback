// Package notify 是通知策略：同事务登记意图与 collapse_key、免打扰与合并摘要、推送、ack 与离线汇总
// （SPEC §12、§18.10）。它实现 core.Notifier，并监听提交以推送 pending 意图。
//
// 本文件只冻结接口；实现由 P11（server/internal/notify/**、rpc/handlers_notify.go）完成。
package notify
