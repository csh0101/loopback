// Package store 是回环唯一打开 SQLite 的包（SPEC §3.5、I-6、§13.1）。
//
// 它提供：
//   - 单写事务通道（BEGIN IMMEDIATE 串行化）与并发只读事务（§5、§13.1）；
//   - 全局事件序号 event_cursor：每个提交成功的写事务加 1（§6.7）；
//   - 变更集 ChangeSet：事务内记录哪些对象变了，提交后用于广播（§6.6）；
//   - §4 全部实体的行类型与读写方法、迁移与一致备份（§13.2）、quick_check 与版本检查（§16 F8）。
//
// 本文件只冻结接口；实现由 P01（server/internal/store/**）完成。
// 业务规则（状态机、资格、幂等语义）不在这里，在 internal/core。
package store
