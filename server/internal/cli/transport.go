package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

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

var errOutcomeUnknown = errors.New(MsgOutcomeUnknown)
var errSandboxed = errors.New(MsgSandboxed)
var errDisconnected = errors.New(MsgServiceDown)

// IsDisconnected identifies connection loss for P15 wait loops (§7.1).
func IsDisconnected(err error) bool { return errors.Is(err, errDisconnected) }

// errServerIdentity 表示服务端 uid 无法核实或与自身不一致（SPEC §6.1、§7.3）。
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
	opt     TransportOptions
	timeout time.Duration
	delays  []time.Duration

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
	tr, err := openTransport(context.Background(), o, DefaultTimeout, retryDelays)
	if err != nil {
		return nil, err
	}
	return tr, nil
}

func openTransport(ctx context.Context, o TransportOptions, timeout time.Duration, delays []time.Duration) (*transport, error) {
	if o.SocketPath == "" {
		return nil, &ExitError{Exit: protocol.ExitUsage, Err: errors.New("未指定 socket 路径")}
	}
	t := &transport{opt: o, token: o.Token, timeout: timeout, delays: delays}
	if err := t.handshake(ctx); err != nil {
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

func (t *transport) helloParams() protocol.HelloParams {
	version := t.opt.Version
	if version == "" {
		version = "dev"
	}
	return protocol.HelloParams{Client: protocol.HelloClient{Kind: "cli", Version: version, Features: []string{protocol.FeatureResearch}}}
}

func (t *transport) handshakeLocked(ctx context.Context) error {
	var res protocol.HelloResult
	params := t.helloParams()
	if err := t.callLocked(ctx, protocol.MethodHello, params, &res, CallOptions{Timeout: t.timeout}); err != nil {
		return err
	}
	if err := checkProtocol(res.Protocol); err != nil {
		return err
	}
	t.instanceID = derefInstanceID(res.InstanceID)
	t.helloDone = true
	return nil
}

func checkProtocol(r protocol.ProtocolRange) error {
	if r.Min > protocol.Version || r.Max < protocol.Version {
		return protocol.NewError(protocol.CodeUnsupportedVersion, fmt.Sprintf("服务端支持协议 %d..%d，CLI 使用 %d", r.Min, r.Max, protocol.Version))
	}
	return nil
}

// SetTransportToken installs a newly issued registration token before wait_approval (§6.3).
func SetTransportToken(tr Transport, token string) error {
	setter, ok := tr.(interface{ SetToken(string) })
	if !ok {
		return errors.New("通道不支持更新凭据")
	}
	setter.SetToken(token)
	return nil
}

// IsOutcomeUnknown identifies a mutation whose reply was lost (§7.1).
func IsOutcomeUnknown(err error) bool { return errors.Is(err, errOutcomeUnknown) }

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
		timeout = t.timeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	line, reqID, err := t.encodeLocked(method, params, opt.RequestID)
	if err != nil {
		return err
	}
	payload := append(line, '\n')

	attempt := 0     // 已经用掉的“没发出去”重试次数
	written := false // 是否已经把请求写到连接上
	resent := false  // 是否已经为重发用掉唯一一次机会

	for {
		if t.conn == nil {
			if derr := t.dialLocked(ctx); derr != nil {
				if errors.Is(derr, errServerIdentity) {
					return connectionExitError(derr)
				}
				if written {
					// 重发时连不上：请求确实已经发出过，按结果未知结束（§7.1）。
					return outcomeUnknownError(method)
				}
				if serr := t.retryAfter(ctx, &attempt, derr); serr != nil {
					return serr
				}
				continue
			}
			if t.helloDone {
				if err := t.verifyInstance(ctx); err != nil {
					_ = t.dropLocked()
					if written {
						return outcomeUnknownError(method)
					}
					if IsDisconnected(err) {
						if serr := t.retryAfter(ctx, &attempt, err); serr != nil {
							return serr
						}
						continue
					}
					return err
				}
			}
		}

		resp, n, err := t.exchange(ctx, payload)
		if err == nil {
			return decodeResponse(reqID, resp, result)
		}
		_ = t.dropLocked()
		if n == 0 && !written {
			if serr := t.retryAfter(ctx, &attempt, err); serr != nil {
				return serr
			}
			continue
		}
		// A partial write cannot prove that the peer discarded the request.
		written = true
		if !methodIndex[method].Mutation {
			return connectionExitError(err)
		}
		if resent || method == protocol.MethodClientsRegister || ctx.Err() != nil {
			return outcomeUnknownError(method)
		}
		resent = true
	}
}

// verifyInstance checks the new connection before sending credentials or replaying a mutation (§7.1).
func (t *transport) verifyInstance(ctx context.Context) error {
	line, id, err := t.encodeLocked(protocol.MethodHello, t.helloParams(), "")
	if err != nil {
		return err
	}
	resp, _, err := t.exchange(ctx, append(line, '\n'))
	if err != nil {
		return connectionExitError(err)
	}
	var res protocol.HelloResult
	if err := decodeResponse(id, resp, &res); err != nil {
		return err
	}
	if err := checkProtocol(res.Protocol); err != nil {
		return err
	}
	if derefInstanceID(res.InstanceID) == "" {
		return ErrDegraded
	}
	if derefInstanceID(res.InstanceID) != t.instanceID {
		return &ExitError{Exit: protocol.ExitUnavailable, Err: errors.New("回环服务实例已更换")}
	}
	return nil
}

// exchange bounds both I/O directions by the caller's deadline and cancellation.
func (t *transport) exchange(ctx context.Context, payload []byte) (*protocol.Response, int, error) {
	conn := t.conn
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, 0, err
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()); close(done) })
	defer func() {
		if !stop() {
			<-done
		}
	}()
	n, err := conn.Write(payload)
	if err != nil {
		return nil, n, err
	}
	if n != len(payload) {
		return nil, n, io.ErrShortWrite
	}
	resp, err := t.readResponseLocked()
	return resp, n, err
}

// retryAfter 在还有配额时等待下一个退避间隔；配额用完时返回连接错误（退出码 2）。
func (t *transport) retryAfter(ctx context.Context, attempt *int, cause error) error {
	if *attempt >= len(t.delays) {
		return connectionExitError(cause)
	}
	delay := t.delays[*attempt]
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
	if method == protocol.MethodHello {
		req.Token = ""
	}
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
	if !known || !info.Mutation || method == protocol.MethodClientsRegister {
		return raw, nil
	}
	if len(requestID) == 0 || utf8.RuneCountInString(requestID) > 64 {
		return nil, UsageError("request_id 长度必须为 1–64")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	if obj == nil {
		obj = map[string]json.RawMessage{}
	}
	encoded, err := json.Marshal(requestID)
	if err != nil {
		return nil, err
	}
	if prev, ok := obj["request_id"]; ok && string(prev) != string(encoded) {
		return nil, UsageError("request_id 与 CallOptions 不一致")
	}
	obj["request_id"] = encoded
	return json.Marshal(obj)
}

// decodeResponse 把成功信封的 result 解到 result；失败信封返回 *protocol.Error（不重试，§6.2）。
func decodeResponse(reqID string, resp *protocol.Response, result any) error {
	if resp == nil {
		return &ExitError{Exit: protocol.ExitOther, Err: errors.New("空响应")}
	}
	if resp.V != protocol.Version {
		return protocol.NewError(protocol.CodeUnsupportedVersion, "响应协议版本不匹配")
	}
	if resp.ID != reqID {
		return protocol.NewError(protocol.CodeInternal, fmt.Sprintf("响应 id %q 与请求 id %q 不一致", resp.ID, reqID))
	}
	if !resp.OK || resp.Error != nil {
		if resp.Error == nil {
			return protocol.NewError(protocol.CodeInternal, "服务端返回了失败信封但没有 error")
		}
		return resp.Error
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
func (t *transport) readResponseLocked() (*protocol.Response, error) {
	if t.br == nil {
		return nil, errors.New("未连接")
	}
	var line []byte
	for {
		part, err := t.br.ReadSlice('\n')
		if len(line)+len(part) > cliMaxLineBytes+1 {
			return nil, errors.New("响应超过单行上限")
		}
		line = append(line, part...)
		if err == nil {
			break
		}
		if err != bufio.ErrBufferFull {
			return nil, err
		}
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
	if IsDisconnected(cause) {
		return cause
	}
	if cause != nil && (errors.Is(cause, syscall.EPERM) || errors.Is(cause, syscall.EACCES)) {
		return &ExitError{Exit: protocol.ExitUnavailable, Err: errSandboxed}
	}
	if cause != nil && errors.Is(cause, errServerIdentity) {
		return &ExitError{Exit: protocol.ExitUnavailable, Err: cause}
	}
	if cause == nil {
		return &ExitError{Exit: protocol.ExitUnavailable, Err: errors.New(MsgServiceDown)}
	}
	return &ExitError{Exit: protocol.ExitUnavailable, Err: fmt.Errorf("%w：%w", errDisconnected, cause)}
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
		Err:  fmt.Errorf("%w：%s 可能已经执行，请核对后再重试", errOutcomeUnknown, method),
	}
}

// contextExitError 把 context 取消折算成本地错误。
func contextExitError(err error) error {
	return &ExitError{Exit: protocol.ExitUnavailable, Err: fmt.Errorf("已取消：%w", err)}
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

// derefInstanceID 把 hello 结果里可为 null 的 instance_id 转成字符串；null 记为 ""（降级模式，AM-005）。
func derefInstanceID(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
