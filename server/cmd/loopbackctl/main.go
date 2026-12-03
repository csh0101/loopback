// Command loopbackctl 是回环的命令行客户端（SPEC §7）。它不访问数据库或成果仓库（§3.1）。
package main

import (
	"context"
	"os"

	"github.com/csh0101/loopback/server/internal/cli"
	_ "github.com/csh0101/loopback/server/internal/cli/commands" // 登记全部子命令（AM-002 P00-14）
	"github.com/csh0101/loopback/server/internal/config"
)

// Version 由构建脚本用 -ldflags "-X main.Version=..." 写入。
var Version = "0.1.0-dev"

func main() {
	home, _ := os.UserHomeDir()
	code := cli.Main(context.Background(), cli.Options{
		Args:    os.Args[1:],
		Stdin:   os.Stdin,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		Env:     config.Env{Getenv: os.Getenv, Home: home, UID: os.Getuid()},
		Version: Version,
	})
	os.Exit(int(code))
}
