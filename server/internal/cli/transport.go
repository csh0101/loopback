package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/csh0101/loopback/server/internal/protocol"
)

func init() {
	newTransport = newTransportImpl
}

// cliMaxLineBytes 是单行信封的长度上限（SPEC §6.1）：超过时 CLI 本地报错，不发出这一行。
const cliMaxLineBytes = 1 << 20

// retryDelays 是“请求没发出去”时的重试间隔（SPEC §7.1）。测试把它改成 0，避免等待。
var retryDelays = append([]time.Duration(nil), RetryDelays...)

// peerUID 读取已连接 socket 的对端 uid（SPEC §6.1）。测试注入它来模拟服务端 uid 不符。
var peerUID = systemPeerUID

// errServerIdentity 表示服务端 uid 与自身不一致（SPEC §6.1、§7.3）。
var errServerIdentity = errors.New(MsgServerIdentity)

// methodIndex 是 protocol.Methods 的索引，用于判断幂等与变更属性（SPEC §5.6、AM-002）。
var methodIndex = func() map[protocol.Method]protocol.MethodInfo {
	m := make(map[protocol.Method]protocol.MethodInfo, len(protocol.Methods))
	for _, info := range protocol.Methods {
		m[info.Name] = info
	}
	return m
}()

// transport 是到服务的 NDJSON RPC 通道（SPEC §6.1）。一个连接上的请求按顺序执行，调用方串行使用它。
type transport struct {
	opt TransportOptions

	mu         sync.Mutex
	conn       net.Conn
	br         *bufio.Reader
	token      string
	instanceID string
	helloDone  bool
	seq        int
}

// newTransportImpl 实现 Transport 的构造（SPEC §6.1）：连上后校验服务端 uid，再用 hello 取 instance_id。
func newTransportImpl(o TransportOptions) (Transport, error) {
	if o.SocketPath == "" {
		return nil, &ExitError{Exit: protocol.ExitUsage, Err: errors.New("未指定 socket 路径")}
	}
	t := &transport{opt: o, token: o.Token}
	if err := t.handshake(context.Background()); err != nil {
		t.Close()
		return nil, err
	}
	return t, nil
}

// SetToken 更换后续请求携带的 token（§6.3）。Connect 在读到凭据文件后用它补上身份。
func (t *transport) SetToken(token string) {
	t.mu.Lock()
	t.token = token
	t.mu.Unlock()
}

// InstanceID 返回 hello 结果里的 instance_id（SPEC §6.5.5）；降级模式下为 ""（对应 JSON 的 null）。
func (t *transport) InstanceID(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.helloDone {
		if err := t.handshakeLocked(ctx); err != nil {
			return "", err
		}
	}
	return t.instanceID, nil
}

// Close 关闭连接（SPEC §7.1）。
func (t *transport) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.dropLocked()
}

// handshake 用匿名身份调用 hello，取得 instance_id 并校验协议版本（SPEC §6.5.5、§6.9）。
func (t *transport) handshake(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.handshakeLocked(ctx)
}

func (t *transport) handshakeLocked(ctx context.Context) error {
	version := t.opt.Version
	if version == "" {
		version = "dev"
	}
	var res protocol.HelloResult
	params := protocol.HelloParams{Client: protocol.HelloClient{Kind: "cli", Version: version}}
	if err := t.callLocked(ctx, protocol.MethodHello, params, &res, CallOptions{Timeout: DefaultTimeout}); err != nil {
		return err
	}
	if res.Protocol.Min != 0 || res.Protocol.Max != 0 {
		if res.Protocol.Min > protocol.Version || res.Protocol.Max < protocol.Version {
			return protocol.NewError(protocol.CodeUnsupportedVersion,
				fmt.Sprintf("服务端支持协议 %d..%d，CLI 使用 %d", res.Protocol.Min, res.Protocol.Max, protocol.Version))
		}
	}
	t.instanceID = res.InstanceID
	t.helloDone = true
	return nil
}

// Call 发一次 RPC（SPEC §7.1 的重试与“结果未知”）。
// 只有没把请求发出去的失败才按 0.5、1、2 秒退避重试 3 次；请求已发出但没收到响应时，用同一个 request_id 重发一次。
// 收到 ok:false 时直接返回 *protocol.Error，不重试。
func (t *transport) Call(ctx context.Context, method protocol.Method, params any, result any, opt CallOptions) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.callLocked(ctx, method, params, result, opt)
}

func (t *transport) callLocked(ctx context.Context, method protocol.Method, params any, result any, opt CallOptions) error {
	if err := ctx.Err(); err != nil {
		return contextExitError(err)
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	line, reqID, err := t.encodeLocked(method, params, opt.RequestID)
	if err != nil {
		return &ExitError{Exit: protocol.ExitOther, Err: err}
	}
	payload := append(line, '\n')

	attempt := 0     // 已经用掉的“没发出去”重试次数
	written := false // 是否已经把请求写到连接上
	resent := false  // 是否已经为重发用掉唯一一次机会

	for {
		if t.conn == nil {
			if derr := t.dialLocked(ctx); derr != nil {
				if written {
					// 重发时连不上：请求确实已经发出过，按结果未知结束（§7.1）。
					return outcomeUnknownError(method)
				}
				if serr := t.retryAfter(ctx, &attempt, derr); serr != nil {
					return serr
				}
				continue
			}
		}

		deadline := time.Now().Add(timeout)
		if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
			deadline = d
		}
		_ = t.conn.SetDeadline(deadline)

		n, werr := t.conn.Write(payload)
		if werr != nil {
			_ = t.dropLocked()
			if n == 0 && !written {
				// 一个字节都没写出去：属于“没把请求发出去”，可以退避重试（§7.1）。
				if serr := t.retryAfter(ctx, &attempt, werr); serr != nil {
					return serr
				}
				continue
			}
			written = true
		} else {
			written = true
		}

		if werr == nil {
			resp, rerr := t.readResponseLocked(deadline)
			if rerr == nil {
				return decodeResponse(reqID, resp, result)
			}
			_ = t.dropLocked()
		}

		// 请求已发出、没收到响应：用同一个 request_id 重发一次，由服务端的幂等记录给出原结果（§7.1）。
		if resent {
			return outcomeUnknownError(method)
		}
		resent = true
	}
}

// retryAfter 在还有配额时等待下一个退避间隔；配额用完时返回连接错误（退出码 2）。
func (t *transport) retryAfter(ctx context.Context, attempt *int, cause error) error {
	if *attempt >= len(retryDelays) {
		return connectionExitError(cause)
	}
	delay := retryDelays[*attempt]
	*attempt++
	return sleepCtx(ctx, delay)
}

// encodeLocked 构造请求信封（SPEC §6.2）；同一个 request_id 在重试之间保持不变（§5.6）。
func (t *transport) encodeLocked(method protocol.Method, params any, requestID string) ([]byte, string, error) {
	t.seq++
	id := requestID
	if id == "" {
		id = fmt.Sprintf("c-%d", t.seq)
	}
	raw, err := encodeParams(method, params, requestID)
	if err != nil {
		return nil, "", err
	}
	req := protocol.Request{V: protocol.Version, ID: id, Method: method, Token: t.token, Params: raw}
	line, err := json.Marshal(req)
	if err != nil {
		return nil, "", err
	}
	if len(line) > cliMaxLineBytes {
		return nil, "", protocol.NewError(protocol.CodePayloadTooLarge, "请求超过单行上限")
	}
	return line, id, nil
}

// encodeParams 序列化参数，并在方法接受 request_id 时把它放进 params（SPEC §5.6）。
func encodeParams(method protocol.Method, params any, requestID string) (json.RawMessage, error) {
	if params == nil {
		params = struct{}{}
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	info, known := methodIndex[method]
	if requestID == "" || !known || !info.Idempotent {
		return raw, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	if obj == nil {
		obj = map[string]json.RawMessage{}
	}
	if _, ok := obj["request_id"]; !ok {
		encoded, err := json.Marshal(requestID)
		if err != nil {
			return nil, err
		}
		obj["request_id"] = encoded
	}
	return json.Marshal(obj)
}

// decodeResponse 把成功信封的 result 解到 result；失败信封返回 *protocol.Error（不重试，§6.2）。
func decodeResponse(reqID string, resp *protocol.Response, result any) error {
	if resp == nil {
		return &ExitError{Exit: protocol.ExitOther, Err: errors.New("空响应")}
	}
	if !resp.OK || resp.Error != nil {
		if resp.Error == nil {
			return protocol.NewError(protocol.CodeInternal, "服务端返回了失败信封但没有 error")
		}
		return resp.Error
	}
	if resp.ID != "" && reqID != "" && resp.ID != reqID {
		return protocol.NewError(protocol.CodeInternal, fmt.Sprintf("响应 id %q 与请求 id %q 不一致", resp.ID, reqID))
	}
	if result == nil || len(resp.Result) == 0 {
		return nil
	}
	if err := json.Unmarshal(resp.Result, result); err != nil {
		return &ExitError{Exit: protocol.ExitOther, Err: fmt.Errorf("解析结果失败: %w", err)}
	}
	return nil
}

// dialLocked 建立连接并校验服务端 uid（SPEC §6.1）。
func (t *transport) dialLocked(ctx context.Context) error {
	dial := t.opt.Dial
	if dial == nil {
		dial = defaultDial
	}
	conn, err := dial(ctx, t.opt.SocketPath)
	if err != nil {
		return err
	}
	uid, err := peerUID(conn)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("%w：%v", errServerIdentity, err)
	}
	if uid != os.Getuid() {
		_ = conn.Close()
		return fmt.Errorf("%w：对端 uid %d，自身 uid %d", errServerIdentity, uid, os.Getuid())
	}
	t.conn = conn
	t.br = bufio.NewReader(conn)
	return nil
}

// readResponseLocked 读一行响应（SPEC §6.1）。
func (t *transport) readResponseLocked(deadline time.Time) (*protocol.Response, error) {
	if t.br == nil {
		return nil, errors.New("未连接")
	}
	_ = t.conn.SetReadDeadline(deadline)
	line, err := t.br.ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	if len(line) > cliMaxLineBytes {
		return nil, errors.New("响应超过单行上限")
	}
	var resp protocol.Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return nil, fmt.Errorf("解析响应失败: %w", err)
	}
	return &resp, nil
}

// dropLocked 关闭当前连接（下一次请求会重新建立）。
func (t *transport) dropLocked() error {
	t.br = nil
	if t.conn == nil {
		return nil
	}
	err := t.conn.Close()
	t.conn = nil
	return err
}

// defaultDial 用标准库拨号（§6.1）。
func defaultDial(ctx context.Context, socketPath string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", socketPath)
}

// systemPeerUID 读取对端 uid。macOS 与 BSD 用 LOCAL_PEERCRED（getpeereid 的底层调用）。
func systemPeerUID(c net.Conn) (int, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return 0, errors.New("不是 Unix socket 连接")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var uid int
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, err := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		if err != nil {
			credErr = err
			return
		}
		uid = int(cred.Uid)
	}); err != nil {
		return 0, err
	}
	if credErr != nil {
		return 0, credErr
	}
	return uid, nil
}

// connectionExitError 把连接失败折算成退出码 2 的本地错误（SPEC §7.3）。
// 拨号返回 EPERM、EACCES 时给出沙箱提示；服务端 uid 不符时给出身份异常提示。
// 其余失败保留底层原因（%w），AM-003 的诊断 socket 回退据此判断 ENOENT、ECONNREFUSED。
func connectionExitError(cause error) error {
	if cause != nil && (errors.Is(cause, syscall.EPERM) || errors.Is(cause, syscall.EACCES)) {
		return &ExitError{Exit: protocol.ExitUnavailable, Err: errors.New(MsgSandboxed)}
	}
	if cause != nil && errors.Is(cause, errServerIdentity) {
		return &ExitError{Exit: protocol.ExitUnavailable, Err: cause}
	}
	if cause == nil {
		return &ExitError{Exit: protocol.ExitUnavailable, Err: errors.New(MsgServiceDown)}
	}
	return &ExitError{Exit: protocol.ExitUnavailable, Err: fmt.Errorf("%s：%w", MsgServiceDown, cause)}
}

// defaultDiagSocketPath 返回降级模式诊断 socket 的默认路径（AM-003）。
func defaultDiagSocketPath() string {
	return fmt.Sprintf("/tmp/loopback-%d-diag/d.sock", os.Getuid())
}

// diagSocketPath 返回诊断 socket 路径；测试替换它，避免真的读写 /tmp/loopback-<uid>-diag。
var diagSocketPath = defaultDiagSocketPath

// isSocketAbsent 判断连接失败是否属于“socket 不存在或没人监听”（AM-003）：
// 只有这两类失败才去试诊断 socket，其他失败（沙箱、身份异常）照原样报告。
func isSocketAbsent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)
}

// outcomeUnknownError 表示变更请求可能已被执行（SPEC §7.1、§7.3 退出码 2）。
func outcomeUnknownError(method protocol.Method) error {
	return &ExitError{
		Exit: protocol.ExitUnavailable,
		Err:  fmt.Errorf("%s：%s 可能已经执行，请核对后再重试", MsgOutcomeUnknown, method),
	}
}

// contextExitError 把 context 取消折算成本地错误。
func contextExitError(err error) error {
	return &ExitError{Exit: protocol.ExitUnavailable, Err: fmt.Errorf("已取消：%v", err)}
}

// sleepCtx 等待 d，期间响应 context 取消。
func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		if err := ctx.Err(); err != nil {
			return contextExitError(err)
		}
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return contextExitError(ctx.Err())
	case <-timer.C:
		return nil
	}
}
