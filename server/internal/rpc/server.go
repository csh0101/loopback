package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/platform"
	"github.com/csh0101/loopback/server/internal/protocol"
)

// socket 服务（SPEC §6.1、§18.2）：接受连接并校验对端 uid，按顺序处理每个连接上的请求，
// 依次检查 §5.10 第 1–5 级（帧与信封、身份、权限、限速、参数），再交给方法登记表。

func init() {
	newServer = func(opts Options) (Server, error) { return NewServerWith(opts, ServerExtras{}) }
	listen = listenSocket
}

// WriteTimeout 是单次写回复或事件的超时；对端长时间不读时断开（SPEC §6.1）。
const WriteTimeout = 10 * time.Second

// ErrSubscriberOverflow 是订阅缓冲（rpc.subscriber_buffer）溢出时 EventSink.Send 返回的错误（SPEC §6.6）。
var ErrSubscriberOverflow = errors.New("rpc: subscriber buffer overflow")

// ServerExtras 是 Options 之外的服务参数（日志、测试注入点）。零值即生产默认值。
type ServerExtras struct {
	// Logger 是服务日志（SPEC §15，见 platform.OpenServiceLog）；nil 时丢弃。
	Logger *slog.Logger
	// Now 是限速等使用的时钟；nil 时用 time.Now。
	Now func() time.Time
	// IdleTimeout 覆盖空闲连接超时（SPEC §6.1 默认 60 秒）；0 时用 IdleTimeout。
	IdleTimeout time.Duration
	// SelfUID 覆盖“自身 uid”（SPEC §6.1）；nil 时用 os.Getuid()。
	SelfUID *uint32
}

// NewServerWith 构造服务（SPEC §18.2），可指定日志与测试注入点。NewServer(opts) 等价于 NewServerWith(opts, ServerExtras{})。
func NewServerWith(opts Options, ex ServerExtras) (Server, error) {
	if opts.Core == nil && opts.DegradedReason == "" {
		return nil, errors.New("rpc: degraded mode needs DegradedReason")
	}
	s := &server{opts: opts, reg: opts.Registry, peers: opts.Peers, log: ex.Logger, now: ex.Now,
		idle: ex.IdleTimeout, selfUID: platform.SelfUID(), conns: map[*connState]struct{}{}}
	if s.reg == nil {
		s.reg = Default
	}
	if s.peers == nil {
		s.peers = platform.SystemPeerVerifier{}
	}
	if s.log == nil {
		s.log = platform.DiscardLogger()
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.idle <= 0 {
		s.idle = IdleTimeout
	}
	if ex.SelfUID != nil {
		s.selfUID = *ex.SelfUID
	}
	// Keep room for storage, logging, and accepting a UI socket under the OS fd limit.
	s.maxConns = MaxConnsTotal
	var limits syscall.Rlimit
	if syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limits) == nil && limits.Cur/2 < uint64(s.maxConns) {
		s.maxConns = max(1, int(limits.Cur/2))
	}
	s.maxLine = opts.Config.RPCMaxLineBytes
	if s.maxLine <= 0 {
		s.maxLine = DefaultMaxLineBytes
	}
	// rpc.max_line_bytes 只约束接收；发出的行不超过协议默认值 1 MiB（§6.1、AM-006 P06-4）。
	s.maxOut = min(s.maxLine, DefaultMaxLineBytes)
	s.subBuffer = opts.Config.RPCSubscriberBuffer
	if s.subBuffer <= 0 {
		s.subBuffer = 1000
	}
	s.limiter = NewRateLimiter(opts.Config.RatePerClientRPS, opts.Config.RateBurst, s.now)
	s.perClient = newConnLimiter(MaxConnsPerClient)
	return s, nil
}

type server struct {
	opts      Options
	reg       *Registry
	peers     platform.PeerVerifier
	log       *slog.Logger
	now       func() time.Time
	idle      time.Duration
	selfUID   uint32
	maxConns  int
	maxLine   int // 接收的单行上限（rpc.max_line_bytes）
	maxOut    int // 发出的单行上限：min(rpc.max_line_bytes, 1 MiB)
	subBuffer int
	limiter   *RateLimiter
	perClient *connLimiter

	mu      sync.Mutex
	ln      *net.UnixListener
	closing bool
	conns   map[*connState]struct{}
	nextID  uint64
	wg      sync.WaitGroup
	done    chan struct{}
}

// connState 是一个连接的状态。
type connState struct {
	s    *server
	conn *net.UnixConn
	info ConnInfo
	// ctx 在服务关闭或连接结束时取消；blockCtx 另外在对端关闭写方向时取消，
	// 交给阻塞方法（tasks.wait、clients.wait_approval、subscribe，§6.1）。
	ctx         context.Context
	cancel      context.CancelFunc
	blockCtx    context.Context
	blockCancel context.CancelFunc

	writeMu sync.Mutex

	oversized atomic.Bool

	features []string // AM-041：本连接 hello 声明与服务能力的交集，不跨连接继承
	limitKey string   // 当前计入 perClient 的键（§17.8）
}

// Serve 实现 Server（SPEC §6.1）：接受连接直到 ctx 结束或 Shutdown；返回前关闭全部连接。
// ctx 结束时返回 ctx.Err()，Shutdown 时返回 nil。
func (s *server) Serve(ctx context.Context, ln *net.UnixListener) error {
	s.mu.Lock()
	if s.ln != nil || s.closing {
		s.mu.Unlock()
		return errors.New("rpc: Serve called twice")
	}
	s.ln = ln
	s.done = make(chan struct{})
	s.mu.Unlock()

	stop := context.AfterFunc(ctx, func() { s.closeAll() })
	defer stop()
	var err error
	for {
		c, aerr := ln.AcceptUnix()
		if aerr != nil {
			s.mu.Lock()
			closing := s.closing
			s.mu.Unlock()
			switch {
			case ctx.Err() != nil:
				err = ctx.Err()
			case closing:
				err = nil
			default:
				var ne net.Error
				if errors.As(aerr, &ne) && ne.Timeout() {
					continue
				}
				if errors.Is(aerr, syscall.EMFILE) || errors.Is(aerr, syscall.ENFILE) {
					s.log.Warn("accept 暂时失败", "err", aerr)
					time.Sleep(50 * time.Millisecond)
					continue
				}
				err = aerr
			}
			break
		}
		s.startConn(ctx, c)
	}
	s.closeAll()
	s.wg.Wait()
	close(s.done)
	return err
}

// Shutdown 实现 Server：停止接受新连接、关闭现有连接，等待连接处理结束或 ctx 到期。
func (s *server) Shutdown(ctx context.Context) error {
	s.closeAll()
	s.mu.Lock()
	done := s.done
	s.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *server) closeAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closing {
		s.closing = true
		if s.ln != nil {
			_ = s.ln.Close()
		}
	}
	for cs := range s.conns {
		cs.cancel()
		_ = cs.conn.Close()
	}
}

// startConn 先用 getpeereid 校验对端 uid（§6.1、P-09），不等于自身 uid 就立即关闭。
func (s *server) startConn(ctx context.Context, c *net.UnixConn) {
	peer, err := s.peers.Peer(c)
	if err != nil || peer.UID != s.selfUID {
		s.log.Warn("拒绝连接：对端 uid 不符", "uid", peer.UID, "err", err)
		_ = c.Close()
		return
	}
	// §17.8：每个客户端最多 MaxConnsPerClient 个并发连接。连接建立时先按对端 pid 计数，
	// 认证之后按 client_id 计数（同一个进程就是同一个客户端）。
	peerKey := PeerLimitKey(peer.PID)
	if !s.perClient.acquire(peerKey) {
		s.log.Warn("拒绝连接：该客户端的连接数已满", "pid", peer.PID)
		_ = c.Close()
		return
	}
	s.mu.Lock()
	candidate := &connState{conn: c, info: ConnInfo{Peer: peer}}
	nearCapacity := len(s.conns) >= s.maxConns-min(MaxConnsPerClient, max(1, s.maxConns/4))
	s.mu.Unlock()
	uiCandidate := nearCapacity && s.uiPeer(candidate)
	s.mu.Lock()
	if s.closing || len(s.conns) >= s.maxConns || (nearCapacity && !uiCandidate) {
		s.mu.Unlock()
		s.perClient.release(peerKey)
		s.log.Warn("拒绝连接：连接数已满")
		_ = c.Close()
		return
	}
	s.nextID++
	cs := &connState{s: s, conn: c, info: ConnInfo{ID: s.nextID, Peer: peer}, limitKey: peerKey}
	cs.ctx, cs.cancel = context.WithCancel(context.WithoutCancel(ctx))
	cs.blockCtx, cs.blockCancel = context.WithCancel(cs.ctx)
	s.conns[cs] = struct{}{}
	s.wg.Add(1)
	s.mu.Unlock()
	go cs.serve()
}

type frame struct {
	line []byte
	err  error
}

// serve 按顺序处理请求（§6.1）：读循环在独立 goroutine 里预读下一行，以便在阻塞方法期间发现对端断开；
// 处理循环逐条处理并回复。空闲 s.idle 没有请求时关闭连接（等待、订阅中的连接不算空闲）。
func (cs *connState) serve() {
	s := cs.s
	defer s.wg.Done()
	readerDone := make(chan struct{})
	defer func() {
		cs.cancel()
		_ = cs.conn.Close()
		<-readerDone
		if cs.limitKey != "" {
			s.perClient.release(cs.limitKey)
		}
		s.mu.Lock()
		delete(s.conns, cs)
		s.mu.Unlock()
	}()

	// Keep one pending frame. Shutdown waits until the socket reader exits.
	frames := make(chan frame, 1)
	go func() {
		defer close(readerDone)
		r := newFrameReader(cs.conn, s.maxLine)
		for {
			// After the first byte, even a partial frame has a fixed lifetime.
			_, err := r.r.Peek(1)
			var line []byte
			if err == nil {
				_ = cs.conn.SetReadDeadline(time.Now().Add(s.idle))
				line, err = r.next()
				_ = cs.conn.SetReadDeadline(time.Time{})
			}
			if errors.Is(err, ErrFrameTooLarge) {
				cs.oversized.Store(true)
			}
			if err != nil {
				// 对端关闭、超长行或读错误：结束阻塞中的方法，让它把错误答完后断开。
				cs.blockCancel()
			}
			select {
			case frames <- frame{line: line, err: err}:
			default:
				// A blocked handler must not pin a full read queue forever.
				timer := time.NewTimer(s.idle)
				select {
				case frames <- frame{line: line, err: err}:
				case <-timer.C:
					cs.cancel()
					return
				case <-cs.ctx.Done():
					timer.Stop()
					return
				}
				timer.Stop()
			}
			if cs.ctx.Err() != nil || err != nil {
				return
			}
		}
	}()

	idle := time.NewTimer(s.idle)
	defer idle.Stop()
	for {
		select {
		case <-cs.ctx.Done():
			return
		case <-idle.C:
			s.log.Debug("关闭空闲连接", "conn", cs.info.ID)
			return
		case f := <-frames:
			if f.err != nil {
				if errors.Is(f.err, ErrFrameTooLarge) {
					// §6.1：返回 PAYLOAD_TOO_LARGE 并断开。
					cs.reply("", nil, protocol.NewError(protocol.CodePayloadTooLarge, ""))
					s.logRequest(cs, "", "", anonymous, nil, protocol.CodePayloadTooLarge, 0, nil)
				}
				return
			}
			if !idle.Stop() {
				select {
				case <-idle.C:
				default:
				}
			}
			if !cs.handle(f.line) {
				if cs.oversized.Load() {
					cs.reply("", nil, protocol.NewError(protocol.CodePayloadTooLarge, ""))
				}
				return
			}
			idle.Reset(s.idle)
		}
	}
}

// handle 处理一行请求（§18.2），返回 false 表示随后关闭连接。
func (cs *connState) handle(line []byte) bool {
	s := cs.s
	start := s.now()
	env, perr := parseEnvelope(line) // 第 1 级
	if perr != nil {
		_, closing := cs.reply(env.ID, nil, perr)
		s.logRequest(cs, env.Method, "", anonymous, nil, perr.Code, s.now().Sub(start), nil)
		return !closing
	}
	info := env.Info
	p := anonymous
	fail := func(e *protocol.Error, cause error) bool {
		code, closing := cs.reply(env.ID, nil, e)
		s.logRequest(cs, env.Method, "", p, env.Params, code, s.now().Sub(start), cause)
		return !closing
	}
	if s.opts.Core == nil && info.Name != protocol.MethodHello && info.Name != protocol.MethodStatus {
		// 降级模式（§16 F8）：只有 hello、status 正常。
		return fail(protocol.NewError(protocol.CodeStorageUnavailable, ""), nil)
	}
	ctx := cs.ctx
	if info.Blocking {
		ctx = cs.blockCtx
	}
	// 第 2 级：身份。
	p, perr = s.authenticate(ctx, cs, env.Token, info)
	if perr != nil {
		return fail(perr, nil)
	}
	// 第 2–3 级：权限矩阵。
	if perr = CheckPermission(info, p.Role); perr != nil {
		return fail(perr, nil)
	}
	// 第 4 级：连接数与限速（§17.8）。
	key := LimitKey(p, cs.info.Peer.PID)
	if key != cs.limitKey {
		if !s.perClient.acquire(key) {
			e := RateLimited(time.Second).WithDetail("reason", "too_many_connections")
			code, _ := cs.reply(env.ID, nil, e)
			s.logRequest(cs, env.Method, "", p, env.Params, code, s.now().Sub(start), nil)
			return false
		}
		if cs.limitKey != "" {
			s.perClient.release(cs.limitKey)
		}
		cs.limitKey = key
	}
	if ok, wait := s.limiter.Allow(key); !ok {
		return fail(RateLimited(wait), nil)
	}
	// 第 5 级：参数语法（字段级校验在 Dispatch 里的 Validate）。
	params, requestID, err := DecodeParams(info, env.Params)
	if err != nil {
		return fail(ToProtocolError(err), err)
	}
	if info.Name == protocol.MethodHello {
		hello := params.(*protocol.HelloParams)
		cs.features = protocol.IntersectFeatures(hello.Client.Features, serverFeatures())
	}
	p.Features = cs.features
	if p.Client != nil && s.opts.Core != nil && s.opts.Core.Presence != nil {
		s.opts.Core.Presence.Touch(p.Client.ID) // §18.2 touch_presence
	}
	e := &Env{Core: s.opts.Core, Principal: p, Token: env.Token, Method: info, RequestID: requestID,
		Server: &s.opts, Conn: cs.info, Config: s.opts.Config, Services: s.opts.Services}
	h, ok := s.reg.Lookup(info.Name)
	if !ok {
		return fail(protocol.ErrNotImplemented(string(info.Name)), nil)
	}
	if h.Stream != nil {
		code := cs.stream(ctx, env, e, h, params)
		s.logRequest(cs, env.Method, requestID, p, env.Params, code, s.now().Sub(start), nil)
		return false
	}
	result, err := s.reg.Dispatch(ctx, e, params, env.Params)
	if err != nil {
		pe := ToProtocolError(err)
		code, closing := cs.reply(env.ID, nil, pe)
		s.logRequest(cs, env.Method, requestID, p, env.Params, code, s.now().Sub(start), err)
		return !closing
	}
	code, closing := cs.reply(env.ID, result, nil)
	s.logRequest(cs, env.Method, requestID, p, env.Params, code, s.now().Sub(start), nil)
	return !closing
}

// reply 写一个回复信封，返回实际回复的错误码（成功时为空）与是否必须断开连接。
// 成功结果超过发出上限 min(rpc.max_line_bytes, 1 MiB) 时改为 INTERNAL；连错误信封都放不下（例如请求 id 本身过长）时，
// 写一个固定大小的错误信封再断开（§6.1 MUST NOT 发出超限的行）。
func (cs *connState) reply(id string, result json.RawMessage, e *protocol.Error) (protocol.ErrorCode, bool) {
	var resp protocol.Response
	if e != nil {
		resp = protocol.ErrorResponse(id, e)
	} else {
		resp = protocol.Response{V: protocol.Version, ID: id, OK: true, Result: result}
	}
	b, err := encodeFrame(resp, cs.s.maxOut)
	if err != nil {
		cs.s.log.Error("回复无法发送", "conn", cs.info.ID, "err", err)
		var perr *protocol.Error
		if errors.Is(err, ErrFrameTooLarge) {
			perr = protocol.NewError(protocol.CodeInternal, "响应过大")
			b, err = encodeFrame(protocol.ErrorResponse(id, perr), cs.s.maxOut)
		}
		if err != nil || perr == nil {
			b = []byte(`{"v":1,"id":"","ok":false,"error":{"code":"INTERNAL","message":"响应过大","retryable":false}}` + "\n")
			_ = cs.write(b)
			return protocol.CodeInternal, true
		}
		e = perr
	}
	if err := cs.write(b); err != nil {
		cs.s.log.Debug("写回复失败", "conn", cs.info.ID, "err", err)
		cs.cancel()
	}
	if e != nil {
		return e.Code, false
	}
	return "", false
}

func (cs *connState) write(b []byte) error {
	if len(b)-1 > cs.s.maxOut {
		return ErrFrameTooLarge
	}
	cs.writeMu.Lock()
	defer cs.writeMu.Unlock()
	_ = cs.conn.SetWriteDeadline(time.Now().Add(WriteTimeout))
	_, err := cs.conn.Write(b)
	return err
}

// stream 运行 subscribe（§6.6）：先执行 Validate，再回 {ok:true,result:{}}，然后把 sink 交给 handler，
// 直到 handler 返回、对端断开或缓冲溢出。结束后连接关闭。
func (cs *connState) stream(ctx context.Context, env envelope, e *Env, h Handler, params any) protocol.ErrorCode {
	if h.Validate != nil {
		if err := h.Validate(e, params); err != nil {
			code, _ := cs.reply(env.ID, nil, ToProtocolError(err))
			return code
		}
	}
	if code, _ := cs.reply(env.ID, json.RawMessage("{}"), nil); code != "" {
		return code
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sink := &connSink{cs: cs, ch: make(chan protocol.Event, cs.s.subBuffer), cancel: cancel, done: make(chan struct{})}
	go sink.run(ctx)
	err := h.Stream(ctx, e, params, sink)
	sink.close(ctx)
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, ErrSubscriberOverflow) {
		cs.s.log.Warn("订阅结束", "conn", cs.info.ID, "err", err)
	}
	return ""
}

// connSink 是订阅事件的发送端（EventSink）：Send 不阻塞，缓冲满时返回 ErrSubscriberOverflow 并结束订阅（§6.6）。
type connSink struct {
	cs     *connState
	ch     chan protocol.Event
	cancel context.CancelFunc
	done   chan struct{}

	mu     sync.Mutex
	closed bool
}

// Send 实现 EventSink。
func (k *connSink) Send(ev protocol.Event) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return context.Canceled
	}
	select {
	case k.ch <- ev:
		return nil
	default:
		k.closed = true
		k.cancel()
		k.cs.s.log.Warn("订阅缓冲溢出，断开", "conn", k.cs.info.ID)
		return ErrSubscriberOverflow
	}
}

func (k *connSink) run(ctx context.Context) {
	defer close(k.done)
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-k.ch:
			if !k.writeEvent(ev) {
				k.cancel()
				return
			}
		}
	}
}

func (k *connSink) writeEvent(ev protocol.Event) bool {
	b, err := encodeFrame(ev, k.cs.s.maxOut)
	if err != nil {
		// §6.1：服务端 MUST NOT 发出超限的行；分片由订阅实现负责。
		k.cs.s.log.Error("事件无法发送", "conn", k.cs.info.ID, "event", string(ev.Event), "err", err)
		return false
	}
	return k.cs.write(b) == nil
}

// close 停止接收新事件，并在订阅仍有效时把已缓冲的事件写完。
func (k *connSink) close(ctx context.Context) {
	drain := ctx.Err() == nil
	k.mu.Lock()
	k.closed = true
	k.mu.Unlock()
	k.cancel()
	<-k.done
	for {
		select {
		case ev := <-k.ch:
			if !drain || k.cs.blockCtx.Err() != nil || !k.writeEvent(ev) {
				return
			}
		default:
			return
		}
	}
}

// logRequest 写一条请求日志（§15 字段：method、client、request_id、item_id、code、duration_ms）。
// 不记录 token、参数原文或结果（CR-3）；只从参数里取 item_id/task_id。
func (s *server) logRequest(cs *connState, method protocol.Method, requestID string, p core.Principal, params json.RawMessage,
	code protocol.ErrorCode, d time.Duration, cause error) {
	level := slog.LevelDebug
	switch {
	case code == protocol.CodeInternal:
		level = slog.LevelError
	case code != "":
		level = slog.LevelInfo
	}
	ctx := context.Background()
	if !s.log.Enabled(ctx, level) {
		return
	}
	if protocol.LookupMethod(method) == nil {
		method = ""
	}
	attrs := []slog.Attr{slog.String("method", string(method)), slog.String("client", clientLabel(p)),
		slog.Uint64("conn", cs.info.ID), slog.Int64("duration_ms", d.Milliseconds())}
	if requestID != "" {
		attrs = append(attrs, slog.String("request_id", requestID))
	}
	if id := itemIDOf(params); id != "" {
		attrs = append(attrs, slog.String("item_id", id))
	}
	if code != "" {
		attrs = append(attrs, slog.String("code", string(code)))
	}
	if cause != nil && code == protocol.CodeInternal {
		attrs = append(attrs, slog.String("error_type", fmt.Sprintf("%T", cause)))
	}
	s.log.LogAttrs(ctx, level, "request", attrs...)
}

func clientLabel(p core.Principal) string {
	switch {
	case p.Client != nil:
		return p.Client.Name
	case p.Role == protocol.RoleUI:
		return "ui"
	default:
		return "anonymous"
	}
}

func itemIDOf(params json.RawMessage) string {
	if len(params) == 0 {
		return ""
	}
	var ids struct {
		ItemID any `json:"item_id"`
		TaskID any `json:"task_id"`
	}
	if json.Unmarshal(params, &ids) != nil {
		return ""
	}
	for _, v := range []any{ids.ItemID, ids.TaskID} {
		if s, ok := v.(string); ok {
			if seq, err := protocol.ParseItemID(s); err == nil {
				return protocol.FormatItemID(seq)
			}
		}
	}
	return ""
}

// ---- 诊断通道（AM-003） ----

// diagTryLock 是诊断锁的加锁函数（测试替换；生产为 platform.TryLock）。
var diagTryLock = platform.TryLock

// DiagExitCode 是诊断目录本身也不安全时 loopbackd 的退出码（AM-003）。
const DiagExitCode = 78

// ErrDiagBusy 表示另一个实例持有诊断锁。
var ErrDiagBusy = errors.New("rpc: 诊断通道已被其他实例占用")

// ErrDiagUnsafe 表示诊断目录没通过校验（AM-003）：调用方把原因写到 stderr，并以 DiagExitCode 退出。
var ErrDiagUnsafe = errors.New("rpc: 诊断目录不安全")

// DiagDir 返回诊断目录 /tmp/loopback-<uid>-diag/（AM-003）。
func DiagDir(uid int) string { return fmt.Sprintf("/tmp/loopback-%d-diag", uid) }

// DiagPaths 是诊断通道的文件位置（AM-003）。
type DiagPaths struct {
	Dir    string
	Socket string // d.sock
	Lock   string // loopbackd.lock
}

// DiagPathsFor 返回 dir 下的诊断通道文件位置（AM-003）。测试里可以指定临时目录。
func DiagPathsFor(dir string) DiagPaths {
	return DiagPaths{Dir: dir, Socket: filepath.Join(dir, "d.sock"), Lock: filepath.Join(dir, "loopbackd.lock")}
}

// NewDiagPaths 返回本用户的诊断通道文件位置（AM-003）。
func NewDiagPaths(uid int) DiagPaths { return DiagPathsFor(DiagDir(uid)) }

// BoundSocket 是绑定好的 socket 及其单实例锁。
type BoundSocket struct {
	path string
	ln   *net.UnixListener
	lock platform.Lock
}

// Path 返回 socket 路径。
func (b *BoundSocket) Path() string { return b.path }

// Listener 返回底层监听器，交给 Server.Serve。
func (b *BoundSocket) Listener() *net.UnixListener { return b.ln }

// Close 关闭监听器并释放锁（socket 文件随监听器一起删除）。
func (b *BoundSocket) Close() error {
	err := b.ln.Close()
	if errors.Is(err, net.ErrClosed) {
		err = nil // Serve 结束时已经关闭了监听器
	}
	if b.lock != nil {
		if lerr := b.lock.Release(); lerr != nil && err == nil {
			err = lerr
		}
		b.lock = nil
	}
	return err
}

// DiagReason 组出诊断通道与降级模式共用的 degraded_reason（AM-003）：原因在前，相关路径在后。
func DiagReason(reason string, paths ...string) string {
	var kept []string
	for _, p := range paths {
		if p != "" {
			kept = append(kept, p)
		}
	}
	if len(kept) == 0 {
		return reason
	}
	return reason + "（" + strings.Join(kept, "；") + "）"
}

// CheckDiagDir 按回退目录同样的规则校验诊断目录（AM-003）：属于 uid、权限 0700、不是符号链接；不存在时创建。
// 不合规时返回包装 ErrDiagUnsafe 的错误。
func CheckDiagDir(dir string, uid int) error {
	if err := config.CheckSocketDir(dir, uid); err != nil && !errors.Is(err, config.ErrNotImplemented) {
		return fmt.Errorf("%w: %s: %v", ErrDiagUnsafe, dir, err)
	}
	// 与 config.CheckSocketDir 相同的规则再查一遍（config 未实现时也成立）：不合规就拒绝，不做修正。
	if err := ensurePrivateDir(dir, uid, false); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrDiagUnsafe, dir, err)
	}
	return nil
}

// BindDiag 绑定诊断 socket（AM-003）：先校验诊断目录，再在持锁状态下删除旧 socket 并绑定，
// 最后把 socket 权限设为 0600。诊断目录不安全时返回包装 ErrDiagUnsafe 的错误。
func BindDiag(dir string, uid int) (*BoundSocket, error) {
	paths := DiagPathsFor(dir)
	if err := CheckDiagDir(paths.Dir, uid); err != nil {
		return nil, err
	}
	lock, acquired, err := diagTryLock(paths.Lock)
	if err != nil {
		return nil, fmt.Errorf("rpc: 无法对诊断锁加锁: %w", err)
	}
	if !acquired {
		return nil, ErrDiagBusy
	}
	ln, err := bindSocket(paths.Socket)
	if err != nil {
		_ = lock.Release()
		return nil, err
	}
	return &BoundSocket{path: paths.Socket, ln: ln, lock: lock}, nil
}

// ListenDiag 在本用户的诊断目录绑定诊断 socket（AM-003）。
func ListenDiag(uid int) (*BoundSocket, error) { return BindDiag(DiagDir(uid), uid) }

// DiagServerOptions 返回诊断通道的服务参数（AM-003）：降级模式，只有 hello、status 正常，
// degraded_reason 用 DiagReason 写明原因和相关路径；诊断通道没有 ui.token，也没有数据库。
func DiagServerOptions(cfg config.Static, version, reason string, paths ...string) Options {
	return Options{Config: cfg, DegradedReason: DiagReason(reason, paths...), ServerVersion: version, StartedAt: time.Now()}
}

// ---- 绑定 socket（SPEC §6.1、§16 F7、§17.2） ----

// listenSocket 实现 Listen：父目录 0700（不存在时创建；存在时须属于本用户且不是符号链接），
// 删除残留的 socket（不是 socket 的同名文件不删，返回错误），bind 后 chmod 0600。
func listenSocket(path string, fallbackDir bool) (*net.UnixListener, error) {
	if path == "" {
		return nil, errors.New("rpc: empty socket path")
	}
	// 目录校验在删除旧 socket 之前（AM-003）；调用方此时已持有 <data_dir>/loopbackd.lock。
	dir := filepath.Dir(path)
	if fallbackDir {
		if err := config.CheckSocketDir(dir, os.Getuid()); err != nil && !errors.Is(err, config.ErrNotImplemented) {
			return nil, err
		}
	}
	// 回退目录只校验不修正（§14.1）；数据目录下的 socket 目录由服务自己管理，权限不对时收紧为 0700。
	if err := ensurePrivateDir(dir, os.Getuid(), !fallbackDir); err != nil {
		return nil, err
	}
	return bindSocket(path)
}

// ErrSocketInUse 表示该路径已有活动监听器（SPEC §16 F7、AM-009）。
var ErrSocketInUse = errors.New("socket 正被另一个进程使用")

// bindSocket 删除残留的 socket（不是 socket 的同名文件不删）并绑定，随后把权限设为 0600（SPEC §6.1、§17.2）。
// 调用方负责在此之前校验目录并持有单实例锁。
func bindSocket(path string) (*net.UnixListener, error) {
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("rpc: %s 已存在且不是 socket", path)
		}
		// 不同数据目录的实例可能共享显式 socket 路径（SPEC §16 F7、AM-009）。
		conn, err := net.DialTimeout("unix", path, 200*time.Millisecond)
		switch {
		case err == nil:
			_ = conn.Close()
			return nil, fmt.Errorf("%w：%s", ErrSocketInUse, path)
		case errors.Is(err, syscall.ECONNREFUSED):
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		case errors.Is(err, os.ErrNotExist):
			// 路径已消失，直接绑定。
		default:
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	ln.SetUnlinkOnClose(true)
	return ln, nil
}

// ensurePrivateDir 保证 dir 属于 uid、权限 0700、不是符号链接（SPEC §6.1、§14.1、§17.2）。不存在时以 0700 创建；
// 存在但权限不是 0700 时，fix 为 true 则收紧，否则返回错误。
func ensurePrivateDir(dir string, uid int, fix bool) error {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		if err = os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		f, err = os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	}
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != uid {
		return fmt.Errorf("rpc: socket 目录 %s 不属于本用户", dir)
	}
	if fi.Mode().Perm() != 0700 {
		if !fix {
			return fmt.Errorf("rpc: socket 目录 %s 权限为 %o，应为 0700", dir, fi.Mode().Perm())
		}
		return f.Chmod(0700)
	}
	return nil
}
