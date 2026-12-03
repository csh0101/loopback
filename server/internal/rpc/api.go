package rpc

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/csh0101/loopback/server/internal/artifacts"
	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/notify"
	"github.com/csh0101/loopback/server/internal/outbound"
	"github.com/csh0101/loopback/server/internal/platform"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/sources/feishu"
)

// Services 是 core 之外、handler 需要的服务（由 cmd/loopbackd 构造并注入）。降级模式下为 nil。
type Services struct {
	Notify    *notify.Policy     // handlers_notify.go（P11）、subscribe.go 推送（P13）
	Artifacts *artifacts.Service // handlers_artifacts.go（P09）
	Feishu    *feishu.Adapter    // handlers_feishu.go（P16）
	Outbound  *outbound.Service  // handlers_feishu.go 的 items.reply_source（P16）
}

// ErrNotImplemented 是第 0b 波骨架占位。
var ErrNotImplemented = errors.New("rpc: not implemented")

// 连接级常量（SPEC §6.1、§17.8）。
const (
	IdleTimeout           = 60 * time.Second // 空闲连接 MAY 关闭；等待或订阅中的连接不算空闲
	MaxConnsPerClient     = 16
	MaxPendingRegistrants = 10
)

// Options 是服务参数（SPEC §18.1）。
type Options struct {
	Config config.Static
	// Core 为 nil 表示降级模式（§16 F8）：只有 hello、status 正常，其他请求返回 STORAGE_UNAVAILABLE。
	Core *core.Core
	// DegradedReason 是降级原因（status.degraded_reason），Core 为 nil 时必填。
	DegradedReason string
	// Services 是 handler 需要的其他服务；Core 为 nil 时可为 nil。
	Services *Services
	// Registry 是方法登记表；nil 时用 Default。
	Registry *Registry
	// Peers 取对端身份；测试注入假实现（P-09、P-13）。
	Peers platform.PeerVerifier
	// ReadUIToken 读取 paths.ui_token 文件的当前内容（§6.3 UI 身份第 1 条）。
	ReadUIToken   func() (string, error)
	ServerVersion string
	InstanceID    string
	StartedAt     time.Time
}

// Server 是 socket 服务。
type Server interface {
	// Serve 在 ln 上接受连接直到 ctx 结束或 Shutdown。每个连接先做 getpeereid 校验（§6.1）。
	Serve(ctx context.Context, ln *net.UnixListener) error
	// Shutdown 停止接受新连接并关闭现有连接。
	Shutdown(ctx context.Context) error
}

// 构造变量：server.go（P02）在 init() 里替换。
var (
	newServer = func(opts Options) (Server, error) { return nil, ErrNotImplemented }
	listen    = func(path string, fallbackDir bool) (*net.UnixListener, error) { return nil, ErrNotImplemented }
)

// NewServer 构造服务（SPEC §18.2）。
func NewServer(opts Options) (Server, error) { return newServer(opts) }

// Listen 绑定 socket（SPEC §6.1、§16 F7）：调用方已持单实例锁；删除残留的 socket 后 bind；
// 父目录 0700、socket 0600。fallbackDir 为 true 时先按 §14.1 校验回退目录。
func Listen(path string, fallbackDir bool) (*net.UnixListener, error) {
	return listen(path, fallbackDir)
}

// ConnInfo 是连接信息。
type ConnInfo struct {
	ID   uint64
	Peer platform.PeerInfo
}

// Env 是一次请求的上下文，传给每个 handler（SPEC §18.2）。
type Env struct {
	Core      *core.Core
	Principal core.Principal
	// Token 是请求信封里的 token 原文（clients.register 的“token 匹配”判断需要，§6.3）。不得记日志。
	Token     string
	Method    *protocol.MethodInfo
	RequestID string   // params.request_id（可为空）
	RawParams []byte   // 自行编排事务的 Call handler 交给 Mutator 计算原始参数指纹（§5.6）。
	Server    *Options // hello/status 在降级模式也能读取版本、启动时间和原因。
	Conn      ConnInfo
	Config    config.Static
	Services  *Services
}

// EventSink 接收订阅事件（SPEC §6.6）。Send 在缓冲满时返回错误，服务随即断开该订阅（rpc.subscriber_buffer）。
type EventSink interface {
	Send(ev protocol.Event) error
}
