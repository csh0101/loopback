package commands

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/cli"
	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
)

// reply 是假服务端对一个请求的处理结果。
type reply struct {
	result any
	err    *protocol.Error
	// down 表示不回响应，立即停掉服务（关闭监听和全部连接、删除 socket）；
	// restartAfter > 0 时过这么久在同一路径重新启动，模拟服务重启（C-10）。
	down         bool
	restartAfter time.Duration
}

// record 是假服务端收到的一个非 hello 请求。
type record struct {
	req    protocol.Request
	params map[string]json.RawMessage
}

// requestID 返回 params.request_id（§5.6）。
func (r record) requestID() string {
	var s string
	if raw, ok := r.params["request_id"]; ok {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

// fakeServer 是测试用的 NDJSON 服务端（SPEC §6.1、§6.2），可以停掉并在同一路径重新启动。
type fakeServer struct {
	t        *testing.T
	path     string
	instance string

	workers sync.WaitGroup
	done    chan struct{}
	mu      sync.Mutex
	closed  bool // 测试已结束：不再重启
	ln      net.Listener
	conns   map[net.Conn]struct{}
	reqs    []record
	handler func(r record) reply
}

// shortDir 在 /tmp 下建临时目录：Unix socket 路径上限 104 字节，t.TempDir 可能超限。
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "lbp15-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func newServer(t *testing.T, handler func(r record) reply) *fakeServer {
	t.Helper()
	s := &fakeServer{done: make(chan struct{}), t: t, path: filepath.Join(shortDir(t), "s.sock"), instance: "inst-1", conns: map[net.Conn]struct{}{}, handler: handler}
	s.start()
	t.Cleanup(func() {
		s.mu.Lock()
		s.closed = true
		close(s.done)
		s.mu.Unlock()
		s.stop()
		s.workers.Wait()
	})
	return s
}

func (s *fakeServer) start() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ln != nil {
		return
	}
	ln, err := net.Listen("unix", s.path)
	if err != nil {
		s.t.Errorf("listen: %v", err)
		return
	}
	s.ln = ln
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			if s.closed || s.ln != ln {
				s.mu.Unlock()
				conn.Close()
				return
			}
			s.workers.Add(1)
			s.conns[conn] = struct{}{}
			s.mu.Unlock()
			go s.serve(conn)
		}
	}()
}

// stop 关闭监听和全部连接并删除 socket（服务退出，§16 F5）。
func (s *fakeServer) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln != nil {
		_ = s.ln.Close()
		s.ln = nil
	}
	for c := range s.conns {
		_ = c.Close()
	}
	s.conns = map[net.Conn]struct{}{}
	_ = os.Remove(s.path)
}

func (s *fakeServer) setHandler(h func(r record) reply) {
	s.mu.Lock()
	s.handler = h
	s.mu.Unlock()
}

func (s *fakeServer) requests() []record {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]record(nil), s.reqs...)
}

// methods 返回收到的、方法为 m 的请求。
func (s *fakeServer) methods(m protocol.Method) []record {
	var out []record
	for _, r := range s.requests() {
		if r.req.Method == m {
			out = append(out, r)
		}
	}
	return out
}

func (s *fakeServer) serve(conn net.Conn) {
	defer s.workers.Done()
	defer func() {
		_ = conn.Close()
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
	}()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), maxLineBytes+1)
	for sc.Scan() {
		var req protocol.Request
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			return
		}
		params := map[string]json.RawMessage{}
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &params)
		}
		var resp protocol.Response
		if req.Method == protocol.MethodHello {
			s.mu.Lock()
			var inst *string
			if s.instance != "" {
				v := s.instance
				inst = &v
			}
			s.mu.Unlock()
			resp, _ = protocol.OKResponse(req.ID, protocol.HelloResult{
				ServerVersion: "test",
				Protocol:      protocol.ProtocolRange{Min: protocol.ProtocolMin, Max: protocol.ProtocolMax},
				Service:       protocol.HelloService{Accepting: true, Mode: protocol.ModeNormal},
				InstanceID:    inst, // 空串表示降级模式，instance_id 为 null（AM-005）
			})
		} else {
			rec := record{req: req, params: params}
			s.mu.Lock()
			s.reqs = append(s.reqs, rec)
			h := s.handler
			s.mu.Unlock()
			rp := reply{result: struct{}{}}
			if h != nil {
				rp = h(rec)
			}
			if rp.down {
				s.stop()
				if rp.restartAfter > 0 {
					select {
					case <-time.After(rp.restartAfter):
						s.start()
					case <-s.done:
					}
				}
				return
			}
			if rp.err != nil {
				resp = protocol.ErrorResponse(req.ID, rp.err)
			} else {
				var err error
				if resp, err = protocol.OKResponse(req.ID, rp.result); err != nil {
					s.t.Errorf("encode: %v", err)
					return
				}
			}
		}
		line, _ := json.Marshal(resp)
		if _, err := conn.Write(append(line, '\n')); err != nil {
			return
		}
	}
}

// env 是一次运行的环境变量；路径全部指向临时目录（PACKAGES meta.rules）。
type env map[string]string

func (s *fakeServer) env(t *testing.T) env {
	return env{
		config.EnvSocket:    s.path,
		config.EnvDataDir:   t.TempDir(),
		config.EnvConfigDir: t.TempDir(),
		config.EnvAgent:     "cindy",
		config.EnvToken:     "tok-cindy",
	}
}

// run 用可控的输入输出跑一次 loopbackctl。
func run(t *testing.T, e env, args ...string) (protocol.ExitCode, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := cli.Main(context.Background(), cli.Options{
		Args: args,
		Dial: func(ctx context.Context, path string) (net.Conn, error) {
			if path != e[config.EnvSocket] {
				return nil, os.ErrNotExist
			}
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		},
		Stdin:   strings.NewReader(""),
		Stdout:  &stdout,
		Stderr:  &stderr,
		Env:     config.Env{Getenv: func(k string) string { return e[k] }, Home: t.TempDir(), UID: os.Getuid()},
		Version: "test",
	})
	return code, stdout.String(), stderr.String()
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// lastLines 返回最后 n 行（不含末尾空行）。
func lastLines(s string, n int) []string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) < n {
		return lines
	}
	return lines[len(lines)-n:]
}

// sampleTask 是测试用的事项视图。
func sampleTask(id string, round int) protocol.TaskView {
	return protocol.TaskView{
		ID: id, State: protocol.State("in_progress"), Round: round, Title: "修复登录", Summary: "摘要",
		Origin:    protocol.TaskOrigin{SourceType: "manual", ChannelLabel: "快速记录", Trust: protocol.Trust("owner")},
		CreatedAt: protocol.NewTime(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)),
	}
}

// param 解出请求参数里的一个字段。也会在假服务端的 goroutine 里调用，所以只用 Errorf、返回零值，不用 Fatalf。
func param[T any](t *testing.T, r record, key string) T {
	t.Helper()
	var v T
	raw, ok := r.params[key]
	if !ok {
		t.Errorf("%s 缺少参数 %s：%v", r.req.Method, key, r.params)
		return v
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Errorf("%s.%s: %v", r.req.Method, key, err)
	}
	return v
}

// fastReconnect 缩短重连间隔。
func fastReconnect(t *testing.T) {
	old := ReconnectDelay
	ReconnectDelay = 50 * time.Millisecond
	t.Cleanup(func() { ReconnectDelay = old })
}
