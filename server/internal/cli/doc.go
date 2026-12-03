// Package cli 是 loopbackctl 的实现（SPEC §7）。它 MUST NOT 访问数据库或成果仓库（§3.1、CR-5），
// 只依赖 protocol、config、skilltext（§3.5）。
//
// 文件归属：api.go、doc.go 为 P00；root.go、transport.go、credentials.go、output.go 为 P05；
// 子包 cli/commands/** 为 P15（在 init() 里调用 Register 登记命令）。
// 实现文件在 init() 里替换本包的构造变量（mainFunc、newTransport、loadCredentials、saveCredential），不改 api.go。
package cli
