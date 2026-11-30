package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"github.com/csh0101/loopback/server/internal/platform"
	"github.com/csh0101/loopback/server/internal/rpc"
)

// serveDiag 在诊断通道上服务（AM-003）：数据目录不可用、回退目录不安全或正常 socket 无法绑定时调用。
// 诊断 socket 只响应 hello、status（mode=degraded，degraded_reason 写明原因和路径），其他方法返回 STORAGE_UNAVAILABLE。
// 诊断目录本身也不安全时，把原因写到 stderr 和 <诊断目录>.stderr.log，以 78 退出。
func (r *runner) serveDiag(ctx context.Context, reason string, paths ...string) int {
	full := rpc.DiagReason(reason, paths...)
	dc := r.diagDir
	if dc.Err != nil {
		return r.diagFatal(dc.Dir, dc.Err, full)
	}
	if err := rpc.CheckDiagDir(dc.Dir, r.o.UID); err != nil {
		return r.diagFatal(dc.Dir, err, full)
	}
	if r.diagHeldElsewhere(dc.Dir) {
		return exitOK
	}
	bound, err := rpc.BindDiag(dc.Dir, r.o.UID)
	if err != nil {
		// 两个实例同时到达时，落败者的 BindDiag 报“已被占用”：再看一次锁，按单实例规则以 0 退出。
		if !errors.Is(err, rpc.ErrDiagUnsafe) && r.diagHeldElsewhere(dc.Dir) {
			return exitOK
		}
		// 诊断目录不安全，或其中的 d.sock 不是 socket 等：诊断通道无法提供（AM-003，以 78 退出）。
		return r.diagFatal(dc.Dir, err, full)
	}
	defer func() { _ = bound.Close() }() // 关闭监听器（删除 socket）并释放诊断锁

	opts := rpc.DiagServerOptions(r.cfg, Version, reason, paths...)
	opts.Peers = platform.SystemPeerVerifier{}
	srv, err := rpc.NewServerWith(opts, rpc.ServerExtras{Logger: r.log})
	if err != nil {
		r.log.Error("无法启动诊断服务", "detail", err.Error())
		return exitFailure
	}
	r.log.Warn("进入诊断通道：只响应 hello 与 status", "socket", bound.Path(), "degraded_reason", full)
	return r.serve(ctx, srv, bound.Listener(), bound.Path())
}

// diagHeldElsewhere 报告诊断通道是否已由另一个实例持有：与正常的单实例锁一样，调用方以 0 退出（§3.6、§16 F7）。
func (r *runner) diagHeldElsewhere(dir string) bool {
	lock, acquired, err := platform.TryLock(rpc.DiagPathsFor(dir).Lock)
	if err != nil {
		return false
	}
	if !acquired {
		r.log.Info("诊断通道已由另一个 loopbackd 提供", "dir", dir)
		return true
	}
	_ = lock.Release()
	return false
}

// diagFatal 处理诊断目录不安全、诊断 socket 无法绑定的情况（AM-003）：原因写到 stderr（LaunchAgent 的 StandardErrorPath）
// 与 <诊断目录>.stderr.log，两处各自尽力而为，然后以 78 退出，由 launchd 按 ThrottleInterval 重试。
func (r *runner) diagFatal(dir string, cause error, degraded string) int {
	msg := fmt.Sprintf("%s loopbackd: 无法提供诊断通道（%s）：%v；降级原因：%s\n",
		time.Now().UTC().Format(time.RFC3339), dir, cause, degraded)
	_, _ = fmt.Fprint(r.o.Stderr, msg)
	appendStderrLog(dir+".stderr.log", msg)
	if r.logFile != nil {
		r.log.Error("无法提供诊断通道", "dir", dir, "detail", cause.Error(), "degraded_reason", degraded)
	}
	return exitDiagFail
}

// appendStderrLog 追加一行到 path：不跟随符号链接，只写本用户的普通文件，权限 0600。失败时静默跳过。
func appendStderrLog(path, msg string) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return
	}
	// /tmp 人人可写：拒绝别人预先放好的硬链接（链接数必须为 1）。
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() || st.Nlink != 1 {
		return
	}
	_, _ = f.WriteString(msg)
}
