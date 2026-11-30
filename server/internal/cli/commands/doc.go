// Package commands 实现 loopbackctl 的全部子命令（SPEC §7.2），在 init() 里向 cli 登记。
//
// 本包只依赖 cli、protocol、config、skilltext（§3.5、CR-5）：不访问数据库，也不读成果仓库；
// `tasks submit` 只读取用户用 --artifact 指定的本地文件（§7.2）。
//
// cmd/loopbackctl/main.go 需要空导入本包（AM-002 P00-14，由主控补上）。
package commands
