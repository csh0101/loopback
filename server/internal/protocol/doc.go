// Package protocol 定义回环 socket 协议的全部线上类型（SPEC §6）。
//
// 本包在第 0b 波冻结（SPEC 附录 E）：§6.4 的类型、§6.5 的方法签名、§6.6 的事件、
// §6.8 的错误码，以及错误码到 loopbackctl 退出码的映射（§7.3）。修改只能走变更申请
// （docs/contracts/amendments.md）。
//
// 约定（与 SPEC §6.4 的 TypeScript 写法一一对应）：
//   - 必填且非 null 的字段：值类型，无 omitempty。
//   - `| null` 的字段：指针类型，无 omitempty，nil 序列化为 null。
//   - `?` 的字段：带 omitempty；数值、布尔等“零值有意义”的可选字段用指针。
//   - 必填数组用 List[T]：nil 也序列化为 []，避免出现 null。
//   - 必填对象用 Object / Settings / TimelineData：nil 也序列化为 {}。
//   - 时间用 Time：UTC RFC 3339，精确到毫秒（§4.2）。
//
// 本包不得依赖任何其他 internal 包（§3.5）。金样例在 server/testdata/protocol/（P-10）。
package protocol
