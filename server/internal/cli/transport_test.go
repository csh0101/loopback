package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"context"

	"github.com/csh0101/loopback/server/internal/protocol"
)

// shortTempDir 在 /tmp 下建临时目录：unix socket 路径上限 104 字节，t.TempDir 可能超限。
func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "lbc-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// handlerResult 是假服务端对一个请求的处理结果；closeNow 表示不回响应直接断开。
type handlerResult struct {
	result   any
	err      *protocol.Error
	closeNow bool
}

// fakeRequest 是假服务端收到的请求。
type fakeRequest struct {
	req    protocol.Request
	params map[string]json.RawMessage
}

// requestID 返回 params.request_id（§5.6）。
func (r fakeRequest) requestID() string {
	var id string
	if raw, ok := r.params["request_id"]; ok {
		_ = json.Unmarshal(raw, &id)
	}
	return id
}

// fakeServer 是测试用的 NDJSON 假服务端（SPEC §6.1、§6.2）。它按顺序回一个信封。
type fakeServer struct {
	t          *testing.T
	socketPath string
	instanceID string

	mu       sync.Mutex
	requests []fakeRequest
	hellos   []fakeRequest
	handler  func(protocol.Request) handlerResult
}

func newFakeServer(t *testing.T, instanceID string) *fakeServer {
	t.Helper()
	dir := shortTempDir(t)
	path := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := &fakeServer{
		t:          t,
		socketPath: path,
		instanceID: instanceID,
		handler: func(protocol.Request) handlerResult {
			return handlerResult{result: struct{}{}}
		},
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(conn)
		}
	}()
	return s
}

func (s *fakeServer) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 64*1024), cliMaxLineBytes)
	for scanner.Scan() {
		line := append([]byte(nil), scanner.Bytes()...)
		var req protocol.Request
		if err := json.Unmarshal(line, &req); err != nil {
			return
		}
		params := map[string]json.RawMessage{}
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &params)
		}
		if req.Method != protocol.MethodHello {
			s.record(fakeRequest{req: req, params: params})
		} else {
			s.mu.Lock()
			s.hellos = append(s.hellos, fakeRequest{req: req, params: params})
			s.mu.Unlock()
		}

		if req.Method == protocol.MethodHello {
			var instance any
			if s.instanceID != "" {
				instance = s.instanceID
			}
			resp, err := protocol.OKResponse(req.ID, map[string]any{
				"server_version": "test",
				"protocol":       protocol.ProtocolRange{Min: protocol.ProtocolMin, Max: protocol.ProtocolMax},
				"service":        protocol.HelloService{Accepting: true},
				"instance_id":    instance,
			})
			if err != nil {
				return
			}
			if !s.write(conn, resp) {
				return
			}
			continue
		}

		handled := s.handle(req)
		if handled.closeNow {
			return
		}
		var resp protocol.Response
		if handled.err != nil {
			resp = protocol.ErrorResponse(req.ID, handled.err)
		} else {
			var err error
			resp, err = protocol.OKResponse(req.ID, handled.result)
			if err != nil {
				return
			}
		}
		if !s.write(conn, resp) {
			return
		}
	}
}

func (s *fakeServer) write(conn net.Conn, resp protocol.Response) bool {
	line, err := json.Marshal(resp)
	if err != nil {
		return false
	}
	_, err = conn.Write(append(line, '\n'))
	return err == nil
}

func (s *fakeServer) handle(req protocol.Request) handlerResult {
	s.mu.Lock()
	handler := s.handler
	s.mu.Unlock()
	return handler(req)
}

func (s *fakeServer) setHandler(handler func(protocol.Request) handlerResult) {
	s.mu.Lock()
	s.handler = handler
	s.mu.Unlock()
}

func (s *fakeServer) record(r fakeRequest) {
	s.mu.Lock()
	s.requests = append(s.requests, r)
	s.mu.Unlock()
}

func (s *fakeServer) captured() []fakeRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]fakeRequest(nil), s.requests...)
}

func (s *fakeServer) capturedHellos() []fakeRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]fakeRequest(nil), s.hellos...)
}

func (s *fakeServer) reset() {
	s.mu.Lock()
	s.requests = nil
	s.mu.Unlock()
}

// fastRetries 把退避间隔改成 0，避免测试真的等待 3.5 秒（§7.1 的间隔由 RetryDelays 冻结）。
func fastRetries(t *testing.T) {
	t.Helper()
	old := retryDelays
	retryDelays = []time.Duration{0, 0, 0}
	t.Cleanup(func() { retryDelays = old })
}

// TestC03_RetryReusesRequestID 覆盖 §19.9 C-03：
// 没把请求发出去时重试 3 次并复用 request_id；发出后断开时用同一个 id 重发一次；收到业务错误不重试。
func TestC03_RetryReusesRequestID(t *testing.T) {
	fastRetries(t)
	srv := newFakeServer(t, "inst_test")

	// flakyConn 的前几次写入一个字节都写不出去，用来模拟“请求没发出去”。
	oldPeer := peerUID
	peerUID = func(net.Conn) (int, error) { return os.Getuid(), nil }
	t.Cleanup(func() { peerUID = oldPeer })

	var dials int
	var writeFails int
	dial := func(ctx context.Context, path string) (net.Conn, error) {
		dials++
		conn, err := defaultDial(ctx, path)
		if err != nil {
			return nil, err
		}
		if writeFails > 0 {
			writeFails--
			return &flakyConn{Conn: conn, fails: 1}, nil
		}
		return conn, nil
	}

	tr, err := NewTransport(TransportOptions{SocketPath: srv.socketPath, Dial: dial, Version: "test"})
	if err != nil {
		t.Fatalf("NewTransport: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	// 先断开握手用的连接，让下一次请求真的重新拨号。
	if err := tr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// (a) 没把请求发出去：重试 3 次，总共 4 次拨号，服务端只收到一次请求，request_id 原样保留。
	dials = 0
	writeFails = 3
	srv.reset()
	params := map[string]any{"task_id": "task_001", "lease": "lease-1", "steps": []string{"a"}}
	if err := tr.Call(context.Background(), protocol.MethodTasksPlan, params, nil, CallOptions{RequestID: "op-a-1"}); err != nil {
		t.Fatalf("Call: %v", err)
	}
	if dials != 4 {
		t.Fatalf("拨号次数 = %d，期望 4（首次 + 3 次重试）", dials)
	}
	got := srv.captured()
	if len(got) != 1 {
		t.Fatalf("服务端收到 %d 个请求，期望 1", len(got))
	}
	if id := got[0].requestID(); id != "op-a-1" {
		t.Fatalf("request_id = %q，期望 op-a-1", id)
	}

	// (b) 请求已发出但没收到响应：变更方法用同一个 request_id 重发一次，再失败按结果未知结束。
	srv.setHandler(func(req protocol.Request) handlerResult {
		if req.Method == protocol.MethodTasksPlan {
			return handlerResult{closeNow: true}
		}
		return handlerResult{result: struct{}{}}
	})
	srv.reset()
	err = tr.Call(context.Background(), protocol.MethodTasksPlan, params, nil, CallOptions{RequestID: "op-b-1"})
	if err == nil {
		t.Fatal("期望重发失败后报错")
	}
	exit, _, msg := classifyError(err)
	if exit != protocol.ExitUnavailable {
		t.Fatalf("退出码 = %d，期望 %d（结果未知）", exit, protocol.ExitUnavailable)
	}
	if !contains(msg, MsgOutcomeUnknown) {
		t.Fatalf("提示 = %q，期望包含 %q", msg, MsgOutcomeUnknown)
	}
	got = srv.captured()
	if len(got) != 2 {
		t.Fatalf("服务端收到 %d 个请求，期望 2（首发 + 重发一次）", len(got))
	}
	if got[0].requestID() != "op-b-1" || got[1].requestID() != "op-b-1" {
		t.Fatalf("重发必须复用同一个 request_id：%q、%q", got[0].requestID(), got[1].requestID())
	}

	// (c) 收到业务错误：不重试。
	srv.setHandler(func(req protocol.Request) handlerResult {
		if req.Method == protocol.MethodTasksPlan {
			return handlerResult{err: protocol.NewError(protocol.CodeVersionConflict, "")}
		}
		return handlerResult{result: struct{}{}}
	})
	srv.reset()
	err = tr.Call(context.Background(), protocol.MethodTasksPlan, params, nil, CallOptions{RequestID: "op-c-1"})
	var protoErr *protocol.Error
	if !errors.As(err, &protoErr) || protoErr.Code != protocol.CodeVersionConflict {
		t.Fatalf("错误 = %v，期望 VERSION_CONFLICT", err)
	}
	if n := len(srv.captured()); n != 1 {
		t.Fatalf("业务错误后收到 %d 个请求，期望 1（不重试）", n)
	}

	// (d) 一条命令里的多个 RPC 用互不相同的 request_id。
	srv.setHandler(func(protocol.Request) handlerResult { return handlerResult{result: struct{}{}} })
	srv.reset()
	opID := NewOpID()
	methods := []protocol.Method{protocol.MethodTasksPlan, protocol.MethodTasksProgress}
	for i, method := range methods {
		if err := tr.Call(context.Background(), method, map[string]any{"task_id": "task_001", "lease": "lease-1"}, nil,
			CallOptions{RequestID: OpRequestID(opID, i+1)}); err != nil {
			t.Fatalf("Call(%d): %v", i+1, err)
		}
	}
	got = srv.captured()
	if len(got) != 2 {
		t.Fatalf("服务端收到 %d 个请求，期望 2", len(got))
	}
	if got[0].requestID() == got[1].requestID() {
		t.Fatalf("同一条命令的两个 RPC 用了相同的 request_id：%q", got[0].requestID())
	}
}

// flakyConn 让前 fails 次写入返回 0 字节错误，模拟“请求没发出去”（§7.1）。
type flakyConn struct {
	net.Conn
	fails int
}

// Write 实现 net.Conn；前 fails 次一字节都不写。
func (c *flakyConn) Write(b []byte) (int, error) {
	if c.fails > 0 && !strings.Contains(string(b), `"method":"hello"`) {
		c.fails--
		return 0, syscall.EPIPE
	}
	return c.Conn.Write(b)
}

// TestC04_SandboxDialError 覆盖 §19.9 C-04：注入的拨号函数返回 EPERM、EACCES 时输出沙箱提示。
func TestC04_SandboxDialError(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}
	cases := []struct {
		name string
		err  error
	}{
		{"EPERM", &net.OpError{Op: "dial", Net: "unix", Err: syscall.EPERM}},
		{"EACCES", &net.OpError{Op: "dial", Net: "unix", Err: syscall.EACCES}},
	}
	registerTestCommand(t, []string{"testc04sandbox"}, func(ctx context.Context, c *Context, _ []string) error {
		tr, err := c.Connect(ctx)
		if err != nil {
			return err
		}
		return tr.Close()
	})
	stubPaths(t, "/tmp/does-not-matter.sock", t.TempDir())
	stubDiagSocket(t, filepath.Join(shortTempDir(t), "no-diag.sock"))

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fastRetries(t)
			dial := func(context.Context, string) (net.Conn, error) { return nil, tc.err }

			_, err := NewTransport(TransportOptions{SocketPath: "/tmp/does-not-matter.sock", Dial: dial})
			if err == nil {
				t.Fatal("期望拨号失败")
			}
			exit, _, msg := classifyError(err)
			if exit != protocol.ExitUnavailable {
				t.Fatalf("退出码 = %d，期望 %d", exit, protocol.ExitUnavailable)
			}
			if msg != MsgSandboxed {
				t.Fatalf("提示 = %q，期望沙箱提示 %q", msg, MsgSandboxed)
			}

			// 沙箱提示确实写到 stderr，退出码 2。
			exit, stdout, stderr := runCLIWithDial(t, []string{"testc04sandbox"}, nil, dial)
			if exit != protocol.ExitUnavailable {
				t.Fatalf("退出码 = %d，期望 %d", exit, protocol.ExitUnavailable)
			}
			if stdout != "" || !strings.Contains(stderr, MsgSandboxed) {
				t.Fatalf("stdout = %q、stderr = %q，期望只输出沙箱提示", stdout, stderr)
			}
		})
	}
}

// TestC04_PeerUIDMismatch 覆盖 §6.1：服务端 uid 不符时报告身份异常并以退出码 2 结束。
func TestC04_PeerUIDMismatch(t *testing.T) {
	fastRetries(t)
	srv := newFakeServer(t, "inst_test")

	old := peerUID
	peerUID = func(net.Conn) (int, error) { return os.Getuid() + 1, nil }
	t.Cleanup(func() { peerUID = old })

	_, err := NewTransport(TransportOptions{SocketPath: srv.socketPath, Version: "test"})
	if err == nil {
		t.Fatal("期望 uid 不符时失败")
	}
	exit, _, msg := classifyError(err)
	if exit != protocol.ExitUnavailable {
		t.Fatalf("退出码 = %d，期望 %d", exit, protocol.ExitUnavailable)
	}
	if !contains(msg, MsgServerIdentity) {
		t.Fatalf("提示 = %q，期望包含 %q", msg, MsgServerIdentity)
	}
}

// contains 是 strings.Contains 的简写，避免测试里到处导入 strings。
func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestReviewReplayPolicy(t *testing.T) {
	srv := newFakeServer(t, "inst")
	srv.setHandler(func(protocol.Request) handlerResult { return handlerResult{closeNow: true} })
	tr, err := NewTransport(TransportOptions{SocketPath: srv.socketPath})
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	for _, method := range []protocol.Method{protocol.MethodStatus, protocol.MethodTasksWait, protocol.MethodClientsRegister} {
		srv.reset()
		err := tr.Call(context.Background(), method, nil, nil, CallOptions{})
		if len(srv.captured()) != 1 || (method == protocol.MethodClientsRegister) != IsOutcomeUnknown(err) || (method != protocol.MethodClientsRegister) != IsDisconnected(err) {
			t.Fatalf("%s: %v requests=%d", method, err, len(srv.captured()))
		}
	}
	srv.reset()
	err = tr.Call(context.Background(), protocol.MethodArtifactsChunk, nil, nil, CallOptions{})
	if err == nil || len(srv.captured()) != 0 {
		t.Fatal("mutation sent without id")
	}
}

// Send a real prefix on the Unix stream, then report the disconnect to the caller.
type partialWrite struct{ net.Conn }

func (c partialWrite) Write(b []byte) (int, error) {
	if strings.Contains(string(b), `"method":"hello"`) {
		return c.Conn.Write(b)
	}
	n, err := c.Conn.Write(b[:len(b)/2])
	if err != nil {
		return n, err
	}
	return n, syscall.EPIPE
}

func TestPartialMutationWrite(t *testing.T) {
	srv := newFakeServer(t, "inst")
	old := peerUID
	peerUID = func(c net.Conn) (int, error) {
		if partial, ok := c.(partialWrite); ok {
			c = partial.Conn
		}
		return systemPeerUID(c)
	}
	t.Cleanup(func() { peerUID = old })
	dials := 0
	tr, err := NewTransport(TransportOptions{SocketPath: srv.socketPath, Dial: func(ctx context.Context, path string) (net.Conn, error) {
		conn, err := defaultDial(ctx, path)
		if err != nil {
			return nil, err
		}
		dials++
		return partialWrite{conn}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	err = tr.Call(context.Background(), protocol.MethodTasksPlan, nil, nil, CallOptions{RequestID: "op-1"})
	if !IsOutcomeUnknown(err) || dials != 2 {
		t.Fatal(err, dials)
	}
}

func TestReconnectChecksInstance(t *testing.T) {
	a := newFakeServer(t, "a")
	b := newFakeServer(t, "b")
	path := a.socketPath
	tr, err := NewTransport(TransportOptions{SocketPath: path, Token: "instance-a-token", Dial: func(ctx context.Context, _ string) (net.Conn, error) {
		return defaultDial(ctx, path)
	}})
	if err != nil {
		t.Fatal(err)
	}
	tr.Close()
	path = b.socketPath
	err = tr.Call(context.Background(), protocol.MethodStatus, nil, nil, CallOptions{})
	tr.Close()
	if err == nil || len(b.captured()) != 0 {
		t.Fatalf("changed instance accepted: %v, %v", err, b.captured())
	}
}

func TestAM041HelloDeclaresResearch(t *testing.T) {
	server := newFakeServer(t, "inst_1")
	tr, err := NewTransport(TransportOptions{SocketPath: server.socketPath, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := tr.InstanceID(ctx); err != nil {
		t.Fatal(err)
	}
	hellos := server.capturedHellos()
	if len(hellos) != 1 {
		t.Fatalf("hello requests = %d", len(hellos))
	}
	var params protocol.HelloParams
	if err := json.Unmarshal(hellos[0].req.Params, &params); err != nil {
		t.Fatal(err)
	}
	if len(params.Client.Features) != 1 || params.Client.Features[0] != protocol.FeatureResearch {
		t.Fatalf("hello features = %v", params.Client.Features)
	}
}

func TestCancelledHandshake(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	path := filepath.Join(shortTempDir(t), "s.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, err = bufio.NewReader(conn).ReadBytes('\n')
		if err == nil {
			cancel()
		}
		var b [1]byte
		_, _ = conn.Read(b[:])
	}()
	result := make(chan error, 1)
	go func() {
		tr, err := openTransport(ctx, TransportOptions{SocketPath: path}, DefaultTimeout, nil)
		if tr != nil {
			tr.Close()
		}
		result <- err
	}()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("cancelled hello succeeded")
		}
	case <-time.After(time.Second * 3):
		t.Fatal("cancel ignored during hello")
	}
}

func TestRegisterUsesIssuedToken(t *testing.T) {
	srv := newFakeServer(t, "a")
	tr, err := NewTransport(TransportOptions{SocketPath: srv.socketPath, Token: "old"})
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	if err := SetTransportToken(tr, "issued"); err != nil {
		t.Fatal(err)
	}
	if err := tr.Call(context.Background(), protocol.MethodClientsWaitApproval, nil, nil, CallOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := srv.captured()[0].req.Token; got != "issued" {
		t.Fatal(got)
	}
}
