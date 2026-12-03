// 平台探针后台进程：验证 LaunchAgent、Unix socket、经 /usr/bin/security 读写钥匙串。
package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const service = "dev.loopback.probe"

var build = "v1" // 用 -ldflags "-X main.build=v2" 模拟重新编译

func out() string {
	if p := os.Getenv("PROBE_OUT"); p != "" {
		return p
	}
	return "/tmp/loopback-probe/daemon-results.txt"
}

func record(format string, a ...any) {
	f, err := os.OpenFile(out(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s build=%s pid=%d %s\n", time.Now().Format(time.RFC3339), build, os.Getpid(), fmt.Sprintf(format, a...))
}

func security(timeout time.Duration, args ...string) (string, error) {
	cmd := exec.Command("/usr/bin/security", args...)
	done := make(chan struct{})
	var b []byte
	var err error
	go func() { b, err = cmd.CombinedOutput(); close(done) }()
	select {
	case <-done:
		return strings.TrimSpace(string(b)), err
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		return "", fmt.Errorf("timeout after %s (可能在等待授权弹窗)", timeout)
	}
}

func main() {
	mode := "serve"
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	switch mode {
	case "secret-set":
		_, _ = security(15*time.Second, "delete-generic-password", "-s", service, "-a", "probe")
		o, err := security(15*time.Second, "add-generic-password", "-s", service, "-a", "probe", "-w", "probe-secret-"+build, "-U")
		record("secret-set err=%v out=%q", err, o)
	case "secret-get":
		o, err := security(15*time.Second, "find-generic-password", "-s", service, "-a", "probe", "-w")
		record("secret-get err=%v ok=%v", err, strings.HasPrefix(o, "probe-secret-"))
	case "secret-del":
		_, err := security(15*time.Second, "delete-generic-password", "-s", service, "-a", "probe")
		record("secret-del err=%v", err)
	case "serve":
		sock := os.Getenv("PROBE_SOCK")
		if sock == "" {
			sock = "/tmp/loopback-probe/p.sock"
		}
		_ = os.MkdirAll(filepath.Dir(sock), 0o700)
		_ = os.Remove(sock)
		ln, err := net.Listen("unix", sock)
		record("serve listen=%s err=%v launchd=%v", sock, err, os.Getenv("XPC_SERVICE_NAME"))
		if err != nil {
			os.Exit(1)
		}
		_ = os.Chmod(sock, 0o600)
		// 在 launchd 下顺带读一次钥匙串，验证后台上下文能否无弹窗读取
		o, kerr := security(15*time.Second, "find-generic-password", "-s", service, "-a", "probe", "-w")
		record("serve keychain-read err=%v ok=%v", kerr, strings.HasPrefix(o, "probe-secret-"))
		for {
			c, err := ln.Accept()
			if err != nil {
				continue
			}
			fmt.Fprintf(c, "{\"ok\":true,\"build\":%q}\n", build)
			c.Close()
		}
	}
}
