// Command loopbackd 是回环的本机常驻任务服务（SPEC §3.1、§3.6、§18.1）。
//
// 启动顺序（§18.1）：加载配置 → 确保数据目录 → 对 <data_dir>/loopbackd.lock 加非阻塞 flock（拿不到就以 0 退出）
// → 打开数据库（必要时先一致备份再迁移）→ 确保 ui.token → 在持锁状态下校验 socket 目录并绑定 → 服务。
// 配置非法、数据库损坏、版本过新、迁移失败、无法访问数据文件、ui.token 不合规时进入降级模式（§16 F8）；
// 数据目录不可用或回退目录不安全时改走诊断通道（AM-003）；诊断目录也不安全时以 78 退出。
package main

import (
	"context"
	"io"
	"os"
	"os/signal"
	"syscall"
)

// Version 由构建脚本用 -ldflags "-X main.Version=..." 写入（§3.6 版本一致性检查）。
var Version = "0.1.0-dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	go func() {
		// 第一次信号开始有序关闭；之后恢复默认行为，再收到信号就直接结束进程。
		<-ctx.Done()
		stop()
	}()
	home, _ := os.UserHomeDir()
	code := run(ctx, options{
		Args:   os.Args[1:],
		Getenv: os.Getenv,
		Home:   home,
		UID:    os.Getuid(),
		Stdout: os.Stdout,
		Stderr: os.Stderr,
	})
	stop()
	os.Exit(code)
}

// options 是一次运行的输入；单元测试直接构造它在进程内调用 run。
type options struct {
	Args   []string
	Getenv func(string) string
	Home   string
	UID    int
	Stdout io.Writer
	Stderr io.Writer
	// Ready 在服务开始接受连接时收到 socket 路径（测试用；生产为 nil）。
	Ready func(socket string)
}
