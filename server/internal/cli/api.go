package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"sync"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
)

// ErrNotImplemented 是第 0b 波骨架占位。
var ErrNotImplemented = errors.New("cli: not implemented")

// 重试参数（SPEC §7.1）：只对“没把请求发出去”的失败自动重试，最多 3 次，间隔 0.5、1、2 秒。
var RetryDelays = []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second}

// DefaultTimeout 是单次 RPC 的默认超时（§7.1 --timeout）。
const DefaultTimeout = 30 * time.Second

// 固定的人类可读输出（§7.2、§7.3）。
const (
	MsgServiceDown     = "回环服务未运行"
	MsgSandboxed       = "无法连接回环服务：当前环境禁止访问本地 socket（可能处于沙箱中）"
	MsgServerIdentity  = "回环服务身份异常"
	MsgOutcomeUnknown  = "结果未知"
	MsgCredentialsFail = "无法保存回环凭据：%s 不可写（可能处于沙箱中）"
	TaskLinePrefix     = "TASK="
	LeaseLinePrefix    = "LEASE="
)

// Dialer 连接 socket。测试注入（C-04：EPERM、EACCES 的沙箱提示）。
type Dialer func(ctx context.Context, socketPath string) (net.Conn, error)

// Options 是一次 loopbackctl 运行的输入。cmd/loopbackctl 用真实环境填写；测试注入。
type Options struct {
	Args    []string // 不含程序名
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	Env     config.Env
	Version string
	Dial    Dialer // nil 时用 net.Dialer
}

// mainFunc 由 root.go（P05）在 init() 里替换。
var mainFunc = func(ctx context.Context, o Options) protocol.ExitCode {
	fmt.Fprintln(o.Stderr, "error: INTERNAL")
	fmt.Fprintln(o.Stderr, "loopbackctl: not implemented")
	return protocol.ExitOther
}

// Main 运行 loopbackctl 并返回退出码（§7.3）。
func Main(ctx context.Context, o Options) protocol.ExitCode { return mainFunc(ctx, o) }

// ExitError 让命令以指定退出码结束；Code 为协议错误时 stderr 第一行是 `error: <CODE>`（§7.3）。
type ExitError struct {
	Exit protocol.ExitCode
	Code protocol.ErrorCode // 协议错误码；本地错误为空
	Err  error
}

// Error 实现 error。
func (e *ExitError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("exit %d", e.Exit)
	}
	return e.Err.Error()
}

// Unwrap 返回内部错误。
func (e *ExitError) Unwrap() error { return e.Err }

// Identity 是调用身份（§7.1 --agent / --source）。
type Identity struct {
	Kind protocol.ClientKind // 空表示匿名
	Name string
}

// CallOptions 是一次 RPC 的选项。
type CallOptions struct {
	Timeout time.Duration // 0 用 DefaultTimeout；wait 类调用传各自的总时长
	// RequestID 由调用方生成：`<操作 ID>-<序号>`（§5.6、§7.1）；变更方法必填。
	RequestID string
}

// Transport 是到服务的 RPC 通道（§7.1 重试与结果未知）。由 transport.go（P05）实现。
// 收到 ok:false 时返回 *protocol.Error，不自动重试；连不上返回退出码 2 的 *ExitError。
type Transport interface {
	Call(ctx context.Context, method protocol.Method, params any, result any, opt CallOptions) error
	// InstanceID 返回服务的 instance_id（hello），用于按实例存凭据。
	InstanceID(ctx context.Context) (string, error)
	Close() error
}

// TransportOptions 是建立通道的参数。
type TransportOptions struct {
	SocketPath string
	Token      string // 空表示匿名
	Dial       Dialer
	Version    string
}

// newTransport 由 transport.go（P05）在 init() 里替换。
var newTransport = func(o TransportOptions) (Transport, error) { return nil, ErrNotImplemented }

// NewTransport 建立 RPC 通道（连接时校验服务端 uid，§6.1）。
func NewTransport(o TransportOptions) (Transport, error) { return newTransport(o) }

// 凭据存取（§7.1；格式 protocol.CredentialsFile）。由 credentials.go（P05）在 init() 里替换。
var (
	loadCredentials = func(configDir string) (*protocol.CredentialsFile, error) { return nil, ErrNotImplemented }
	saveCredential  = func(configDir, instanceID, name string, c protocol.Credential) error { return ErrNotImplemented }
)

// LoadCredentials 读取 <configDir>/credentials.json；不存在时返回空文件。
func LoadCredentials(configDir string) (*protocol.CredentialsFile, error) {
	return loadCredentials(configDir)
}

// SaveCredential 加文件锁、写临时文件、原子替换，权限 0600（§7.1）。失败时调用方以退出码 8 结束。
func SaveCredential(configDir, instanceID, name string, c protocol.Credential) error {
	return saveCredential(configDir, instanceID, name, c)
}

// Context 是传给命令的运行上下文（由 root.go 构造）。
type Context struct {
	Options
	Paths    config.Paths
	Identity Identity
	Lease    string        // --lease / LOOPBACK_LEASE
	JSON     bool          // --json：stdout 恰好一个 JSON 文档
	Timeout  time.Duration // --timeout
	// Connect 按当前身份建立通道（token 取 LOOPBACK_TOKEN 或凭据文件）。
	Connect func(ctx context.Context) (Transport, error)
	// NewOpID 生成一条命令的操作 ID；RPC 的 request_id 为 `<op>-<序号>`（§5.6）。
	NewOpID func() string
	// Emit 输出成功结果：--json 时把 v 编码为 stdout 上唯一的 JSON 文档，否则调用 human。
	Emit func(v any, human func(w io.Writer)) error
}

// Command 是一条 loopbackctl 命令（§7.2）。Path 例如 []string{"tasks", "claim"}。
type Command struct {
	Path    []string
	Summary string
	Run     func(ctx context.Context, c *Context, args []string) error
}

var (
	cmdMu    sync.Mutex
	commands = map[string]Command{}
)

// Register 登记命令（cli/commands 在 init() 里调用）。路径重复时 panic。
func Register(c Command) {
	cmdMu.Lock()
	defer cmdMu.Unlock()
	key := fmt.Sprint(c.Path)
	if _, dup := commands[key]; dup {
		panic("cli: duplicate command " + key)
	}
	commands[key] = c
}

// Commands 返回已登记的命令，按路径排序。
func Commands() []Command {
	cmdMu.Lock()
	defer cmdMu.Unlock()
	out := make([]Command, 0, len(commands))
	for _, c := range commands {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return fmt.Sprint(out[i].Path) < fmt.Sprint(out[j].Path) })
	return out
}
