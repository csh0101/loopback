// Package core 是回环的业务规则：状态机 T1–T25、不变量 I-1 至 I-11、租约、资格与领取顺序、
// 可见性、幂等、撤销、客户端注册与审批、来源与系统提醒（SPEC §4、§5、§6.3、§9.3、§9.6）。
//
// 分层（§3.5）：core 只依赖 protocol、store、config。需要别的包的能力时，在本包声明接口，
// 由那个包实现、在 cmd/loopbackd 里注入（Notifier、ArtifactHooks、Presence、SnoozeFunc）。
//
// 文件归属（PACKAGES.json）：
//   - api.go、doc.go：P00（冻结接口与空实现，不随实现改动）
//   - transitions.go、leases.go、visibility.go、timeline.go：P03
//   - eligibility.go、claim.go、wait.go：P07
//   - idempotency.go、undo.go：P08
//   - clients.go：P12
//   - datalife.go：P13
//   - sources.go：P14
//
// 实现方式：每个能力是一个接口（Transitions、Leases……），Core 持有它们。api.go 为每个接口
// 提供一个空实现和一个构造变量（newTransitions 等）。实现包在自己的文件里用 init() 替换构造变量，
// 例如 transitions.go 里写 `func init() { newTransitions = func(c *Core) Transitions { return &transitions{c} } }`，
// 不需要改 api.go。空实现分两种：大多数返回 protocol.ErrNotImplemented（线上为 INTERNAL）；
// 跨波次的接缝（Undo、Eligibility.Label、Waits.OnCommit、Notifier、ArtifactHooks、Presence）用“中性”空实现，
// 不报错也不产生效果，让较早波次的包能先跑通测试。
package core
