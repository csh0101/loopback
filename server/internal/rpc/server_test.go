package rpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/platform"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// ---- 测试替身：对端信息、客户端表（P01 尚未实现，按 store 接口做最小假实现） ----

type fakePeers struct {
	mu      sync.Mutex
	uid     uint32
	pid     int32
	bundles map[int32]string
}

func (f *fakePeers) Peer(*net.UnixConn) (platform.PeerInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return platform.PeerInfo{UID: f.uid, PID: f.pid}, nil
}

func (f *fakePeers) BundleID(pid int32) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bundles[pid], nil
}

func (f *fakePeers) set(pid int32, bundle string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pid = pid
	f.bundles[pid] = bundle
}

type fakeStore struct {
	mu       sync.Mutex
	clients  map[string]*store.Client // token hash → client
	settings protocol.Settings
	sources  []*store.Source
	counts   protocol.Counts
}

func (s *fakeStore) Read(ctx context.Context, fn func(tx store.ReadTx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fn(fakeTx{s: s})
}
func (s *fakeStore) Write(context.Context, func(store.WriteTx) error) (store.Commit, error) {
	return store.Commit{}, store.ErrNotImplemented
}
func (s *fakeStore) SetAfterCommit(func(store.Commit)) {}
func (s *fakeStore) Checkpoint(context.Context) error  { return nil }
func (s *fakeStore) Close() error                      { return nil }

// fakeTx 只实现鉴权与 status 用到的读方法；其余方法不会被调用（嵌入的 nil 接口）。
type fakeTx struct {
	store.ReadTx
	s *fakeStore
}

func (t fakeTx) Cursor() int64 { return 0 }
func (t fakeTx) ClientByTokenHash(h string) (*store.Client, error) {
	c, ok := t.s.clients[h]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := *c
	return &cp, nil
}
func (t fakeTx) Settings() (protocol.Settings, error) {
	out := protocol.Settings{}
	for k, v := range t.s.settings {
		out[k] = v
	}
	return out, nil
}
func (t fakeTx) CountGroups() (protocol.Counts, error) { return t.s.counts, nil }
func (t fakeTx) ListClients(q store.ClientQuery) ([]*store.Client, error) {
	var out []*store.Client
	for _, c := range t.s.clients {
		kindOK := len(q.Kinds) == 0
		for _, k := range q.Kinds {
			kindOK = kindOK || c.Kind == k
		}
		stateOK := len(q.States) == 0
		for _, st := range q.States {
			stateOK = stateOK || c.State == st
		}
		if kindOK && stateOK {
			cp := *c
			out = append(out, &cp)
		}
	}
	return out, nil
}
func (t fakeTx) ListSources() ([]*store.Source, error) { return t.s.sources, nil }

type fakePresence struct {
	mu      sync.Mutex
	touched map[string]int
}

func (p *fakePresence) Touch(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.touched[id]++
}
func (p *fakePresence) BeginWait(string) func() { return func() {} }
func (p *fakePresence) Online(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.touched[id] > 0
}

// ---- 测试服务 ----

const (
	uiToken      = "ui-token-0123456789abcdefghijklmnopqrstuvwxyz"
	agentToken   = "agent-token-0123456789abcdefghijklmnopqrstuv"
	sourceToken  = "source-token-0123456789abcdefghijklmnopqrstu"
	pendingToken = "pending-token-0123456789abcdefghijklmnopqrst"
	rejectToken  = "rejected-token-0123456789abcdefghijklmnopqrs"
	removedToken = "removed-token-0123456789abcdefghijklmnopqrst"
	appPID       = 4242
)

type harness struct {
	t        *testing.T
	sock     string
	peers    *fakePeers
	store    *fakeStore
	presence *fakePresence
	srv      Server
	opts     Options
	logPath  string
	done     chan error
}

type harnessOpt struct {
	cfg            func(*config.Static)
	reg            *Registry
	degraded       bool
	degradedReason string
	extras         ServerExtras
	logLevel       string
}

func shortSockDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "lbp02-") // socket 路径须短于 104 字节
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func newHarness(t *testing.T, o harnessOpt) *harness {
	t.Helper()
	base := t.TempDir()
	sockDir := shortSockDir(t)
	t.Setenv(config.EnvDataDir, filepath.Join(base, "data"))
	t.Setenv(config.EnvSocket, filepath.Join(sockDir, "run", "s.sock"))
	t.Setenv(config.EnvConfigDir, filepath.Join(base, "config"))
	cfg := config.Defaults()
	cfg.Paths = config.Paths{DataDir: os.Getenv(config.EnvDataDir), Socket: os.Getenv(config.EnvSocket),
		UIToken: filepath.Join(os.Getenv(config.EnvDataDir), config.UITokenFile)}
	if o.cfg != nil {
		o.cfg(&cfg)
	}
	if err := os.MkdirAll(cfg.Paths.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.Paths.UIToken, []byte(uiToken), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, sock: cfg.Paths.Socket,
		peers: &fakePeers{uid: platform.SelfUID(), pid: appPID, bundles: map[int32]string{appPID: config.UIBundleIDDefault}},
		store: &fakeStore{clients: map[string]*store.Client{}, settings: protocol.Settings{protocol.SettingServiceAccepting: true},
			counts:  protocol.Counts{Need: 1, Pending: 2, Running: 3, Later: 4},
			sources: []*store.Source{{ID: "src_manual", Status: protocol.SourceOK}, {ID: "src_cli_x", Status: protocol.SourceRemoved}}},
		presence: &fakePresence{touched: map[string]int{}},
	}
	add := func(tok string, kind protocol.ClientKind, state protocol.ClientState, name string) {
		h.store.clients[core.HashSecret(tok)] = &store.Client{ID: "cli_" + name, Kind: kind, Name: name, DisplayName: name,
			State: state, TokenHash: core.HashSecret(tok), CredentialGen: 1}
	}
	add(agentToken, protocol.ClientAgent, protocol.ClientApproved, "codex")
	add(sourceToken, protocol.ClientSource, protocol.ClientApproved, "ci")
	add(pendingToken, protocol.ClientAgent, protocol.ClientPending, "newbie")
	add(rejectToken, protocol.ClientAgent, protocol.ClientRejected, "evil")
	add(removedToken, protocol.ClientAgent, protocol.ClientRemoved, "gone")

	reg := o.reg
	if reg == nil {
		reg = NewRegistry()
		RegisterCommon(reg)
	}
	h.opts = Options{Config: cfg, Registry: reg, Peers: h.peers,
		ReadUIToken:   func() (string, error) { b, err := os.ReadFile(cfg.Paths.UIToken); return string(b), err },
		ServerVersion: "0.1.0-test", InstanceID: "inst_01TEST", StartedAt: time.Now().Add(-5 * time.Second)}
	if o.degraded || o.degradedReason != "" {
		h.opts.DegradedReason = "数据文件无法打开"
		if o.degradedReason != "" {
			h.opts.DegradedReason = o.degradedReason
		}
		h.opts.InstanceID = ""
	} else {
		h.opts.Core = core.New(core.Deps{Store: h.store, Config: cfg, Presence: h.presence, Version: "0.1.0-test"})
	}
	ex := o.extras
	if ex.Logger == nil {
		h.logPath = filepath.Join(platform.LogDir(cfg.Paths.DataDir), platform.LogFileName)
		level := o.logLevel
		if level == "" {
			level = "debug"
		}
		log, f, err := platform.OpenServiceLog(platform.LogOptions{Path: h.logPath, Level: level})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		ex.Logger = log
	}
	srv, err := NewServerWith(h.opts, ex)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := Listen(h.sock, false)
	if err != nil {
		t.Fatal(err)
	}
	h.srv = srv
	h.done = make(chan error, 1)
	go func() { h.done <- srv.Serve(context.Background(), ln) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			t.Errorf("shutdown: %v", err)
		}
		select {
		case err := <-h.done:
			if err != nil {
				t.Errorf("serve: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("serve did not return")
		}
	})
	return h
}

// ---- 测试客户端 ----

type client struct {
	t   *testing.T
	c   *net.UnixConn
	r   *bufio.Reader
	seq int
}

func (h *harness) dial() *client {
	h.t.Helper()
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: h.sock, Net: "unix"})
	if err != nil {
		h.t.Fatalf("dial: %v", err)
	}
	h.t.Cleanup(func() { c.Close() })
	return &client{t: h.t, c: c, r: bufio.NewReaderSize(c, 4<<20)}
}

func (c *client) send(line string) {
	c.t.Helper()
	_ = c.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.c.Write([]byte(line + "\n")); err != nil {
		c.t.Fatalf("write: %v", err)
	}
}

// readLine 读一行；连接关闭时返回 nil。
func (c *client) readLine() []byte {
	c.t.Helper()
	_ = c.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := c.r.ReadBytes('\n')
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			c.t.Fatalf("read timeout")
		}
		return nil
	}
	return line
}

func (c *client) readResp() protocol.Response {
	c.t.Helper()
	line := c.readLine()
	if line == nil {
		c.t.Fatalf("connection closed, want response")
	}
	var resp protocol.Response
	if err := protocol.DecodeWire(line, &resp); err != nil {
		c.t.Fatalf("bad envelope %s: %v", line, err)
	}
	if resp.V != protocol.Version {
		c.t.Fatalf("envelope v=%d", resp.V)
	}
	if !resp.OK && resp.Error.Retryable != resp.Error.Code.Retryable() {
		c.t.Fatalf("retryable mismatch: %+v", resp.Error)
	}
	return resp
}

func (c *client) expectClosed() {
	c.t.Helper()
	if line := c.readLine(); line != nil {
		c.t.Fatalf("want connection closed, got %s", line)
	}
}

func (c *client) call(token string, method protocol.Method, params any) protocol.Response {
	c.t.Helper()
	c.seq++
	id := fmt.Sprintf("c-%d", c.seq)
	var raw json.RawMessage
	switch p := params.(type) {
	case nil:
	case json.RawMessage:
		raw = p
	case string:
		raw = json.RawMessage(p)
	default:
		b, err := json.Marshal(p)
		if err != nil {
			c.t.Fatal(err)
		}
		raw = b
	}
	b, _ := json.Marshal(protocol.Request{V: protocol.Version, ID: id, Method: method, Token: token, Params: raw})
	c.send(string(b))
	resp := c.readResp()
	if resp.ID != id {
		c.t.Fatalf("%s: response id %q, want %q", method, resp.ID, id)
	}
	return resp
}

func errCode(r protocol.Response) protocol.ErrorCode {
	if r.OK {
		return ""
	}
	return r.Error.Code
}

func mustCode(t *testing.T, r protocol.Response, want protocol.ErrorCode) {
	t.Helper()
	if errCode(r) != want {
		t.Fatalf("want %q, got ok=%v err=%+v result=%s", want, r.OK, r.Error, r.Result)
	}
}

var helloParams = `{"client":{"kind":"cli","version":"0.1.0"}}`

// ---- P-01 帧上限 ----

func TestP01_PayloadTooLarge(t *testing.T) {
	reg := NewRegistry()
	RegisterCommon(reg)
	// 一个结果必然超限的方法，验证服务端 MUST NOT 发出超限的行。
	RegisterCall(reg, protocol.MethodLogTail, func(context.Context, *Env, *protocol.LogTailParams) (*protocol.LogTailResult, error) {
		return &protocol.LogTailResult{Lines: protocol.List[protocol.LogLine]{{Text: strings.Repeat("长", 2000)}}}, nil
	})
	h := newHarness(t, harnessOpt{reg: reg, cfg: func(c *config.Static) { c.RPCMaxLineBytes = 4096 }})

	// 恰好等于上限的行可以处理（用空白填充）。
	c := h.dial()
	req := `{"v":1,"id":"a","method":"hello","params":` + helloParams + `}`
	c.send(req + strings.Repeat(" ", 4096-len(req)))
	if r := c.readResp(); !r.OK {
		t.Fatalf("line at limit rejected: %+v", r.Error)
	}

	// 响应超限：改为 INTERNAL，行本身不超限。
	c.send(`{"v":1,"id":"big","method":"log.tail","token":"` + uiToken + `","params":{}}`)
	line := c.readLine()
	if len(line)-1 > 4096 {
		t.Fatalf("server sent %d bytes > limit", len(line)-1)
	}
	var resp protocol.Response
	if err := json.Unmarshal(line, &resp); err != nil || resp.OK || resp.Error.Code != protocol.CodeInternal || resp.ID != "big" {
		t.Fatalf("oversized result: %s", line)
	}

	// 超过上限一字节：PAYLOAD_TOO_LARGE 后断开。
	c.send(req + strings.Repeat(" ", 4097-len(req)))
	mustCode(t, c.readResp(), protocol.CodePayloadTooLarge)
	c.expectClosed()

	// 没有换行、持续写入的超长行同样被拒绝。
	c2 := h.dial()
	_ = c2.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	go c2.c.Write([]byte(strings.Repeat("x", 64<<10)))
	mustCode(t, c2.readResp(), protocol.CodePayloadTooLarge)
	c2.expectClosed()
}

// ---- P-02 非法请求与未知字段 ----

func TestP02_EnvelopeErrors(t *testing.T) {
	h := newHarness(t, harnessOpt{})
	c := h.dial()
	cases := []struct {
		name, line string
		code       protocol.ErrorCode
		id, field  string
	}{
		{"bad json", `{"v":1,"id":"x",`, protocol.CodeBadRequest, "", ""},
		{"not object", `[1,2]`, protocol.CodeBadRequest, "", ""},
		{"not utf8", "{\"v\":1,\"id\":\"\xff\",\"method\":\"hello\"}", protocol.CodeBadRequest, "", ""},
		{"missing v", `{"id":"m1","method":"hello"}`, protocol.CodeBadRequest, "m1", "v"},
		{"v not int", `{"v":"1","id":"m2","method":"hello"}`, protocol.CodeBadRequest, "m2", "v"},
		{"id not string", `{"v":1,"id":7,"method":"hello"}`, protocol.CodeBadRequest, "", "id"},
		{"missing method", `{"v":1,"id":"m3"}`, protocol.CodeBadRequest, "m3", "method"},
		{"token not string", `{"v":1,"id":"m4","method":"hello","token":5}`, protocol.CodeBadRequest, "m4", "token"},
		{"v=2", `{"v":2,"id":"m5","method":"hello"}`, protocol.CodeUnsupportedVersion, "m5", ""},
		{"unknown method", `{"v":1,"id":"m6","method":"tasks.nope"}`, protocol.CodeMethodNotFound, "m6", ""},
		{"params not object", `{"v":1,"id":"m7","method":"hello","params":[1]}`, protocol.CodeBadRequest, "m7", "params"},
		{"bad client.kind", `{"v":1,"id":"m8","method":"hello","params":{"client":{"kind":"bot","version":"1"}}}`, protocol.CodeBadRequest, "m8", "client.kind"},
	}
	for _, tc := range cases {
		c.send(tc.line)
		r := c.readResp()
		if errCode(r) != tc.code || r.ID != tc.id {
			t.Errorf("%s: got id=%q %+v, want id=%q %s", tc.name, r.ID, r.Error, tc.id, tc.code)
			continue
		}
		if tc.field != "" && r.Error.Details[protocol.DetailField] != tc.field {
			t.Errorf("%s: details.field=%v, want %s", tc.name, r.Error.Details[protocol.DetailField], tc.field)
		}
	}
	// 未知字段（信封与参数）被忽略；连接在上述错误之后仍可用。
	c.send(`{"v":1,"id":"u","method":"hello","future":{"x":1},"params":{"client":{"kind":"app","version":"1","extra":true},"more":1}}`)
	if r := c.readResp(); !r.OK || r.ID != "u" {
		t.Fatalf("unknown fields not ignored: %+v", r.Error)
	}
	// params 缺省视为 {}：status 可以不带 params。
	if r := c.call("", protocol.MethodStatus, nil); !r.OK {
		t.Fatalf("status without params: %+v", r.Error)
	}
}

// ---- P-03 错误优先级（§5.10 第 1–5 级） ----

func TestP03_ErrorPrecedence(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	reg := NewRegistry()
	RegisterCommon(reg)
	for _, m := range []protocol.Method{protocol.MethodTasksList, protocol.MethodItemsGet} {
		info := protocol.LookupMethod(m)
		reg.Register(m, Handler{Call: func(context.Context, *Env, any) (any, error) { return info.NewResult(), nil }})
	}
	h := newHarness(t, harnessOpt{reg: reg, cfg: func(c *config.Static) {
		c.RPCMaxLineBytes = 2048
		c.RateBurst = 3
		c.RatePerClientRPS = 1
	}, extras: ServerExtras{Now: func() time.Time { return now }}})

	type step struct {
		name string
		line string
		want protocol.ErrorCode
	}
	req := func(v any, method, token, params string) string {
		return fmt.Sprintf(`{"v":%v,"id":"p","method":%q,"token":%q,"params":%s}`, v, method, token, params)
	}
	badParams := `{"scope":"everything"}`
	c := h.dial()
	// 第 1 级：超限的非法 JSON → PAYLOAD_TOO_LARGE（随后断开）。
	c.send("{" + strings.Repeat("x", 3000))
	mustCode(t, c.readResp(), protocol.CodePayloadTooLarge)
	c.expectClosed()

	c = h.dial()
	table := []step{
		{"bad json beats version", `{"v":2,"id":5,"method":"nope"}`, protocol.CodeBadRequest},
		{"version beats unknown method", req(2, "nope", "", "{}"), protocol.CodeUnsupportedVersion},
		{"version beats bad token", req(2, "tasks.list", "garbage", badParams), protocol.CodeUnsupportedVersion},
		{"unknown method beats identity", req(1, "nope", "garbage", "{}"), protocol.CodeMethodNotFound},
		{"identity beats permission (anonymous)", req(1, "items.get", "", badParams), protocol.CodeUnauthenticated},
		{"identity beats params (invalid token)", req(1, "tasks.list", "garbage", badParams), protocol.CodeUnauthenticated},
		{"identity beats params (removed)", req(1, "tasks.list", removedToken, badParams), protocol.CodeUnauthenticated},
		{"pending beats params", req(1, "tasks.list", pendingToken, badParams), protocol.CodeClientPendingApproval},
		{"rejected token beats permission", req(1, "items.get", rejectToken, badParams), protocol.CodeUnauthenticated},
		{"permission beats params", req(1, "items.get", agentToken, `{"item_id":5}`), protocol.CodeForbidden},
		{"params alone", req(1, "tasks.list", agentToken, badParams), protocol.CodeBadRequest},
	}
	for _, s := range table {
		c.send(s.line)
		if got := errCode(c.readResp()); got != s.want {
			t.Errorf("%s: got %q, want %q", s.name, got, s.want)
		}
	}
	// 时钟不动，令牌不会恢复：把 agent 的桶耗尽，然后验证 第 3 级 > 第 4 级 > 第 5 级。
	for i := 0; i < 5; i++ {
		c.send(req(1, "tasks.list", agentToken, `{}`))
		c.readResp()
	}
	c.send(req(1, "items.get", agentToken, badParams))
	mustCode(t, c.readResp(), protocol.CodeForbidden) // 权限 > 限速
	c.send(req(1, "tasks.list", agentToken, badParams))
	r := c.readResp()
	mustCode(t, r, protocol.CodeRateLimited) // 限速 > 参数
	if ms := fmt.Sprint(r.Error.Details[protocol.DetailRetryAfterMS]); ms != "1000" {
		t.Fatalf("retry_after_ms missing: %+v", r.Error.Details)
	}
	// 限速是按客户端的：source 不受 agent 影响。
	c.send(req(1, "items.get", sourceToken, `{}`))
	mustCode(t, c.readResp(), protocol.CodeForbidden)
}

// ---- P-04 权限矩阵 ----

// matrixAllowed 是 SPEC §6.3 权限矩阵（与 protocol.Methods 的 Roles 独立书写，用来交叉核对）。
func matrixAllowed(m protocol.Method) []protocol.Role {
	all := []protocol.Role{protocol.RoleAnonymous, protocol.RoleUI, protocol.RoleAgent, protocol.RoleSource, protocol.RolePending}
	switch {
	case m == protocol.MethodHello || m == protocol.MethodStatus || m == protocol.MethodClientsRegister:
		return all
	case m == protocol.MethodClientsWaitApproval:
		return []protocol.Role{protocol.RolePending, protocol.RoleAgent, protocol.RoleSource}
	case strings.HasPrefix(string(m), "tasks.") || strings.HasPrefix(string(m), "artifacts.") || m == protocol.MethodAgentsHeartbeat:
		return []protocol.Role{protocol.RoleAgent}
	case m == protocol.MethodItemsPush || m == protocol.MethodSourcesReport:
		return []protocol.Role{protocol.RoleSource}
	default:
		return []protocol.Role{protocol.RoleUI}
	}
}

func TestP04_PermissionMatrix(t *testing.T) {
	reg := NewRegistry()
	RegisterCommon(reg)
	for _, mi := range protocol.Methods {
		if _, ok := reg.Lookup(mi.Name); ok {
			continue
		}
		info := mi
		if info.Name == protocol.MethodSubscribe {
			reg.Register(info.Name, Handler{Stream: func(ctx context.Context, _ *Env, _ any, _ EventSink) error { return nil }})
			continue
		}
		reg.Register(info.Name, Handler{Call: func(context.Context, *Env, any) (any, error) { return info.NewResult(), nil }})
	}
	h := newHarness(t, harnessOpt{reg: reg, cfg: func(c *config.Static) { c.RatePerClientRPS, c.RateBurst = 1000000, 1000000 }})

	identities := []struct {
		role  protocol.Role
		name  string
		token string
	}{
		{protocol.RoleAnonymous, "anonymous", ""},
		{protocol.RoleUI, "ui", uiToken},
		{protocol.RoleAgent, "agent", agentToken},
		{protocol.RoleSource, "source", sourceToken},
		{protocol.RolePending, "pending", pendingToken},
	}
	denied := map[protocol.Role]protocol.ErrorCode{
		protocol.RoleAnonymous: protocol.CodeUnauthenticated,
		protocol.RolePending:   protocol.CodeClientPendingApproval,
		protocol.RoleUI:        protocol.CodeForbidden,
		protocol.RoleAgent:     protocol.CodeForbidden,
		protocol.RoleSource:    protocol.CodeForbidden,
	}
	c := h.dial()
	for _, mi := range protocol.Methods {
		golden, err := os.ReadFile(filepath.Join("..", "..", "testdata", "protocol", "methods", string(mi.Name)+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var g struct {
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(golden, &g); err != nil {
			t.Fatal(err)
		}
		allowed := map[protocol.Role]bool{}
		for _, r := range matrixAllowed(mi.Name) {
			allowed[r] = true
		}
		for _, id := range identities {
			if (mi.Roles&id.role != 0) != allowed[id.role] {
				t.Errorf("%s × %s: protocol.Methods disagrees with §6.3", mi.Name, id.name)
			}
			if mi.Name == protocol.MethodSubscribe && allowed[id.role] {
				sc := h.dial()
				r := sc.call(id.token, mi.Name, g.Params)
				if !r.OK {
					t.Errorf("subscribe × %s: %+v", id.name, r.Error)
				}
				sc.expectClosed()
				continue
			}
			r := c.call(id.token, mi.Name, g.Params)
			if allowed[id.role] {
				if !r.OK {
					t.Errorf("%s × %s: want ok, got %+v", mi.Name, id.name, r.Error)
				}
			} else if errCode(r) != denied[id.role] {
				t.Errorf("%s × %s: want %s, got ok=%v %+v", mi.Name, id.name, denied[id.role], r.OK, r.Error)
			}
		}
	}
}

// ---- P-09 socket 权限与双向 uid 校验 ----

func TestP09_SocketPermissionsAndPeerUID(t *testing.T) {
	h := newHarness(t, harnessOpt{})
	fi, err := os.Lstat(h.sock)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode %v", fi.Mode())
	}
	di, err := os.Stat(filepath.Dir(h.sock))
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("socket dir mode %v", di.Mode().Perm())
	}

	// 对端 uid 与自身不同：服务端立即断开，不处理任何请求。
	h.peers.mu.Lock()
	h.peers.uid = platform.SelfUID() + 1
	h.peers.mu.Unlock()
	c := h.dial()
	c.c.Write([]byte(`{"v":1,"id":"x","method":"hello","params":` + helloParams + "}\n"))
	c.expectClosed()

	h.peers.mu.Lock()
	h.peers.uid = platform.SelfUID()
	h.peers.mu.Unlock()
	if r := h.dial().call("", protocol.MethodHello, helloParams); !r.OK {
		t.Fatalf("hello after restoring uid: %+v", r.Error)
	}

	// 客户端侧：服务端 uid 不符时断开，并报告「回环服务身份异常」。
	raw, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: h.sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	err = platform.VerifyServer(raw, &fakePeers{uid: platform.SelfUID() + 7, bundles: map[int32]string{}}, platform.SelfUID())
	if !errors.Is(err, platform.ErrServerIdentity) || err.Error() != "回环服务身份异常" {
		t.Fatalf("VerifyServer: %v", err)
	}
	if _, werr := raw.Write([]byte("x\n")); werr == nil {
		t.Fatalf("client connection still open after identity mismatch")
	}
	// 真实的 getpeereid / LOCAL_PEERPID：两端都是本进程。
	raw2, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: h.sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer raw2.Close()
	if err := platform.VerifyServer(raw2, platform.SystemPeerVerifier{}, platform.SelfUID()); err != nil {
		t.Fatalf("VerifyServer with real peer: %v", err)
	}
	info, err := platform.SystemPeerVerifier{}.Peer(raw2)
	if err != nil || info.UID != platform.SelfUID() || info.PID != int32(os.Getpid()) {
		t.Fatalf("system peer = %+v, %v", info, err)
	}
}

func TestP09_ListenReplacesStaleSocketOnly(t *testing.T) {
	dir := shortSockDir(t)
	path := filepath.Join(dir, "x", "s.sock")
	ln, err := Listen(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := Listen(path, false); !errors.Is(err, ErrSocketInUse) {
		if other != nil {
			other.Close()
		}
		ln.Close()
		t.Fatalf("Listen over active socket = %v, want ErrSocketInUse", err)
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		ln.Close()
		t.Fatalf("original socket unavailable: %v", err)
	}
	conn.Close()
	// 模拟残留：关闭但不删除 socket 文件。
	ln.SetUnlinkOnClose(false)
	ln.Close()
	ln, err = Listen(path, false)
	if err != nil {
		t.Fatalf("relisten over stale socket: %v", err)
	}
	ln.Close()
	// 同名的普通文件不会被删除。
	plain := filepath.Join(dir, "x", "plain")
	if err := os.WriteFile(plain, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(plain, false); err == nil {
		t.Fatalf("Listen replaced a regular file")
	}
	// 目录权限过宽时收紧为 0700。
	wide := filepath.Join(dir, "wide")
	if err := os.Mkdir(wide, 0o755); err != nil {
		t.Fatal(err)
	}
	ln, err = Listen(filepath.Join(wide, "s.sock"), false)
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	if fi, _ := os.Stat(wide); fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", fi.Mode().Perm())
	}
}

// ---- P-15 版本协商 ----

func TestP15_HelloVersion(t *testing.T) {
	h := newHarness(t, harnessOpt{})
	c := h.dial()
	c.send(`{"v":2,"id":"h","method":"hello","params":` + helloParams + `}`)
	r := c.readResp()
	mustCode(t, r, protocol.CodeUnsupportedVersion)
	if r.ID != "h" || r.Error.Retryable {
		t.Fatalf("unsupported version reply: %+v", r)
	}
	// 客户端按 code 分支：message 换掉之后分支结果不变。
	r.Error.Message = "随便什么文案"
	if branch := protocol.ExitCodeFor(r.Error.Code); branch != protocol.ExitOther {
		t.Fatalf("exit code %d", branch)
	}
	// v=1 的 hello 给出协议范围，客户端据此协商。
	ok := c.call("", protocol.MethodHello, helloParams)
	var res protocol.HelloResult
	if err := protocol.DecodeWire(ok.Result, &res); err != nil {
		t.Fatal(err)
	}
	if res.Protocol.Min != protocol.ProtocolMin || res.Protocol.Max != protocol.ProtocolMax || res.ServerVersion != "0.1.0-test" ||
		res.InstanceID == nil || *res.InstanceID != "inst_01TEST" || res.Service.Mode != protocol.ModeNormal || !res.Service.Accepting {
		t.Fatalf("hello = %+v", res)
	}
}

// ---- 连接管理（§6.1、§17.8） ----

func TestConn_SequentialPipelining(t *testing.T) {
	h := newHarness(t, harnessOpt{})
	c := h.dial()
	var batch strings.Builder
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&batch, `{"v":1,"id":"p%d","method":"hello","params":%s}`+"\n", i, helloParams)
	}
	if _, err := c.c.Write([]byte(batch.String())); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if r := c.readResp(); r.ID != fmt.Sprintf("p%d", i) || !r.OK {
			t.Fatalf("reply %d: id=%s ok=%v", i, r.ID, r.OK)
		}
	}
}

func TestConn_IdleTimeoutAndBlocking(t *testing.T) {
	reg := NewRegistry()
	RegisterCommon(reg)
	cancelled := make(chan struct{}, 1)
	RegisterCall(reg, protocol.MethodTasksWait, func(ctx context.Context, _ *Env, p *protocol.TasksWaitParams) (*protocol.TasksWaitResult, error) {
		select {
		case <-time.After(time.Duration(*p.TimeoutS) * 100 * time.Millisecond):
			return &protocol.TasksWaitResult{Reason: protocol.WaitTimeout}, nil
		case <-ctx.Done():
			cancelled <- struct{}{}
			return nil, ctx.Err()
		}
	})
	h := newHarness(t, harnessOpt{reg: reg, extras: ServerExtras{IdleTimeout: 150 * time.Millisecond}})

	// 空闲连接被关闭。
	idle := h.dial()
	time.Sleep(400 * time.Millisecond)
	idle.expectClosed()

	// 等待中的连接不算空闲：等待 400ms（> 空闲超时）后照常拿到结果。
	c := h.dial()
	r := c.call(agentToken, protocol.MethodTasksWait, `{"task_id":"task_001","lease":"l","timeout_s":4}`)
	if !r.OK {
		t.Fatalf("wait: %+v", r.Error)
	}

	// 对端在等待期间断开：阻塞方法的 ctx 被取消。
	c2 := h.dial()
	c2.send(`{"v":1,"id":"w","method":"tasks.wait","token":"` + agentToken + `","params":{"task_id":"task_001","lease":"l","timeout_s":50}}`)
	time.Sleep(50 * time.Millisecond)
	c2.c.Close()
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatalf("blocking handler not cancelled after peer closed")
	}
}

func TestConn_PerClientLimit(t *testing.T) {
	h := newHarness(t, harnessOpt{cfg: func(c *config.Static) { c.RatePerClientRPS, c.RateBurst = 100000, 100000 }})
	var conns []*client
	for i := 0; i < MaxConnsPerClient; i++ {
		c := h.dial()
		if r := c.call(agentToken, protocol.MethodStatus, nil); !r.OK {
			t.Fatalf("conn %d: %+v", i, r.Error)
		}
		conns = append(conns, c)
	}
	extra := h.dial()
	r := extra.call(agentToken, protocol.MethodStatus, nil)
	mustCode(t, r, protocol.CodeRateLimited)
	extra.expectClosed()
	// 别的客户端不受影响；关掉一个连接后名额释放。
	if r := h.dial().call(sourceToken, protocol.MethodStatus, nil); !r.OK {
		t.Fatalf("other client: %+v", r.Error)
	}
	conns[0].c.Close()
	deadline := time.Now().Add(3 * time.Second)
	for {
		r := h.dial().call(agentToken, protocol.MethodStatus, nil)
		if r.OK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("slot not released: %+v", r.Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestConn_Subscribe(t *testing.T) {
	reg := NewRegistry()
	RegisterCommon(reg)
	release := make(chan struct{})
	overflowed := make(chan error, 1)
	RegisterStream(reg, protocol.MethodSubscribe, func(ctx context.Context, _ *Env, _ *protocol.SubscribeParams, sink EventSink) error {
		for i := int64(1); i <= 3; i++ {
			ev, _ := protocol.NewEvent(protocol.EventName("snapshot.end"), i, map[string]int64{"rev": i})
			if err := sink.Send(ev); err != nil {
				return err
			}
		}
		<-release
		// 缓冲只有 4：一口气塞 100 个必然溢出。
		for i := int64(4); i < 104; i++ {
			ev, _ := protocol.NewEvent(protocol.EventName("snapshot.end"), i, map[string]int64{"rev": i})
			if err := sink.Send(ev); err != nil {
				overflowed <- err
				return err
			}
		}
		overflowed <- nil
		<-ctx.Done()
		return nil
	})
	h := newHarness(t, harnessOpt{reg: reg, cfg: func(c *config.Static) { c.RPCSubscriberBuffer = 4 }})
	c := h.dial()
	r := c.call(uiToken, protocol.MethodSubscribe, `{}`)
	if !r.OK || string(r.Result) != "{}" {
		t.Fatalf("subscribe ack: %+v %s", r.Error, r.Result)
	}
	for i := int64(1); i <= 3; i++ {
		var ev protocol.Event
		if err := json.Unmarshal(c.readLine(), &ev); err != nil || ev.Seq != i || ev.V != protocol.Version {
			t.Fatalf("event %d: %+v %v", i, ev, err)
		}
	}
	// 停止读取的订阅者：溢出后断开。
	close(release)
	if err := <-overflowed; !errors.Is(err, ErrSubscriberOverflow) {
		t.Fatalf("want overflow, got %v", err)
	}
	for {
		if c.readLine() == nil {
			break
		}
	}
}

// ---- 降级模式 ----

func TestDegraded_OnlyHelloAndStatus(t *testing.T) {
	h := newHarness(t, harnessOpt{degraded: true})
	c := h.dial()
	r := c.call("", protocol.MethodHello, helloParams)
	if !r.OK {
		t.Fatal(r.Error)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(r.Result, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["instance_id"]) != "null" || !strings.Contains(string(fields["service"]), `"mode":"degraded"`) ||
		!strings.Contains(string(fields["service"]), `"accepting":false`) {
		t.Fatalf("degraded hello: %s", r.Result)
	}
	var st protocol.StatusResult
	r = c.call(uiToken, protocol.MethodStatus, nil)
	if err := protocol.DecodeWire(r.Result, &st); err != nil {
		t.Fatal(err)
	}
	if st.Healthy || st.Mode != protocol.ModeDegraded || st.DegradedReason == nil || *st.DegradedReason != "数据文件无法打开" || st.Counts != nil {
		t.Fatalf("degraded status: %s", r.Result)
	}
	mustCode(t, c.call(agentToken, protocol.MethodTasksList, `{}`), protocol.CodeStorageUnavailable)
	mustCode(t, c.call("", protocol.MethodClientsRegister, `{"kind":"agent","name":"x"}`), protocol.CodeStorageUnavailable)
}

// ---- L-01 服务日志不含敏感字段（经真实 socket） ----

func TestL01_ServerLogRedaction(t *testing.T) {
	const (
		lease  = "lease-Zq81LmPx0vN3sR6tY9wB2cE5fH7jK4aD1gU0xx"
		answer = "回答：用方案 B，今晚上线"
		text   = "回复正文：收到，马上处理"
	)
	reg := NewRegistry()
	RegisterCommon(reg)
	RegisterCall(reg, protocol.MethodItemsAnswer, func(context.Context, *Env, *protocol.ItemsAnswerParams) (*protocol.MutationResult, error) {
		return nil, fmt.Errorf(`db: insert failed answer=%q lease=%s`, answer, lease)
	})
	RegisterCall(reg, protocol.MethodTasksSubmit, func(context.Context, *Env, *protocol.TasksSubmitParams) (*protocol.TaskResult, error) {
		return nil, protocol.NewError(protocol.CodeTaskNotHeld, "").WithDetail(protocol.DetailReason, "unknown_lease")
	})
	h := newHarness(t, harnessOpt{reg: reg})
	c := h.dial()
	mustCode(t, c.call(uiToken, protocol.MethodItemsAnswer, map[string]any{"item_id": "task_004", "text": answer, "expected_version": 3, "request_id": "rq-1"}),
		protocol.CodeInternal)
	mustCode(t, c.call(agentToken, protocol.MethodTasksSubmit, map[string]any{"task_id": "task_004", "lease": lease, "summary": text, "request_id": "rq-2"}),
		protocol.CodeTaskNotHeld)
	mustCode(t, c.call(pendingToken, protocol.MethodItemsReplySource, map[string]any{"item_id": "task_004", "text": text, "request_id": "rq-3"}),
		protocol.CodeClientPendingApproval)
	c.call(agentToken, protocol.MethodHello, helloParams)
	c.send(`{"v":1,"id":"bad","method":"items.answer","token":"` + uiToken + `","params":{"item_id":"task_004","text":"` + answer + `"`)
	c.readResp()
	if err := h.srv.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(h.logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{uiToken, agentToken, pendingToken, lease, answer, text} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("service log contains %q:\n%s", secret, raw)
		}
	}
	// 规定的字段都在（§15）。
	for _, want := range []string{`"method":"tasks.submit"`, `"client":"codex"`, `"request_id":"rq-2"`, `"item_id":"task_004"`,
		`"code":"TASK_NOT_HELD"`, `"duration_ms":`, `"level":"error"`, `"msg":"request"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("log lacks %s:\n%s", want, raw)
		}
	}
}

// ---- 评审修复的回归测试 ----

// 请求 id 过长：BAD_REQUEST；连错误信封都放不下时写固定大小的错误信封并断开（§6.1 不发超限的行）。
func TestP01_ReplyNeverOversized(t *testing.T) {
	reg := NewRegistry()
	RegisterCommon(reg)
	RegisterCall(reg, protocol.MethodLogTail, func(context.Context, *Env, *protocol.LogTailParams) (*protocol.LogTailResult, error) {
		return nil, protocol.NewError(protocol.CodeInvalidState, strings.Repeat("长", 200))
	})
	// 196：带 100 字节 id 的请求放得下（191），带同样 id 的 INTERNAL 错误信封放不下（197）。
	h := newHarness(t, harnessOpt{reg: reg, cfg: func(c *config.Static) { c.RPCMaxLineBytes = 196 }})
	c := h.dial()
	c.send(`{"v":1,"id":"` + strings.Repeat("i", MaxRequestIDBytes+1) + `","method":"hello"}`)
	r := c.readResp()
	if errCode(r) != protocol.CodeBadRequest || r.Error.Details[protocol.DetailField] != "id" {
		t.Fatalf("long id: %+v", r.Error)
	}
	id := strings.Repeat("i", 100)
	c.send(`{"v":1,"id":"` + id + `","method":"log.tail","token":"` + uiToken + `"}`)
	line := c.readLine()
	if line == nil || len(line)-1 > 196 {
		t.Fatalf("reply %d bytes: %s", len(line), line)
	}
	var resp protocol.Response
	if err := json.Unmarshal(line, &resp); err != nil || resp.OK || resp.Error.Code != protocol.CodeInternal {
		t.Fatalf("fallback reply: %s", line)
	}
	c.expectClosed()
}

// 阻塞方法进行中客户端发来超长行：阻塞方法被结束，随后回 PAYLOAD_TOO_LARGE 并断开（不泄漏连接）。
func TestP01_OversizedLineDuringBlockingCall(t *testing.T) {
	reg := NewRegistry()
	RegisterCommon(reg)
	RegisterCall(reg, protocol.MethodTasksWait, func(ctx context.Context, _ *Env, _ *protocol.TasksWaitParams) (*protocol.TasksWaitResult, error) {
		<-ctx.Done()
		return &protocol.TasksWaitResult{Reason: protocol.WaitTimeout}, nil
	})
	streamDone := make(chan struct{})
	RegisterStream(reg, protocol.MethodSubscribe, func(ctx context.Context, _ *Env, _ *protocol.SubscribeParams, _ EventSink) error {
		<-ctx.Done()
		close(streamDone)
		return nil
	})
	h := newHarness(t, harnessOpt{reg: reg, cfg: func(c *config.Static) { c.RPCMaxLineBytes = 1024 }})

	c := h.dial()
	c.send(`{"v":1,"id":"w","method":"tasks.wait","token":"` + agentToken + `","params":{"timeout_s":300}}`)
	time.Sleep(50 * time.Millisecond)
	c.send(strings.Repeat("x", 4096))
	if r := c.readResp(); r.ID != "w" || !r.OK {
		t.Fatalf("wait reply: %+v", r)
	}
	mustCode(t, c.readResp(), protocol.CodePayloadTooLarge)
	c.expectClosed()

	s := h.dial()
	if r := s.call(uiToken, protocol.MethodSubscribe, `{}`); !r.OK {
		t.Fatal(r.Error)
	}
	s.send(strings.Repeat("x", 4096))
	select {
	case <-streamDone:
	case <-time.After(3 * time.Second):
		t.Fatalf("subscribe not ended by oversized line")
	}
	mustCode(t, s.readResp(), protocol.CodePayloadTooLarge)
	s.expectClosed()
}

// §17.8：连接建立时就按对端进程计数，不发请求的空连接也占名额。
func TestConn_PerPeerLimitAtAccept(t *testing.T) {
	h := newHarness(t, harnessOpt{})
	var conns []*client
	for i := 0; i < MaxConnsPerClient; i++ {
		conns = append(conns, h.dial())
	}
	time.Sleep(50 * time.Millisecond)
	h.dial().expectClosed()
	// 认证之后改按客户端计数，进程的名额随之释放。
	if r := conns[0].call(agentToken, protocol.MethodStatus, nil); !r.OK {
		t.Fatal(r.Error)
	}
	if r := h.dial().call("", protocol.MethodHello, helloParams); !r.OK {
		t.Fatalf("slot not released after auth: %+v", r.Error)
	}
}

// ---- AM-003 诊断通道 ----

type fakeLocks struct {
	mu   sync.Mutex
	held map[string]bool
}

type fakeLock struct {
	l    *fakeLocks
	path string
}

func (f fakeLock) Release() error {
	f.l.mu.Lock()
	defer f.l.mu.Unlock()
	delete(f.l.held, f.path)
	return nil
}

func (l *fakeLocks) try(path string) (platform.Lock, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held[path] {
		return nil, false, nil
	}
	l.held[path] = true
	return fakeLock{l, path}, true, nil
}

func useFakeLocks(t *testing.T) *fakeLocks {
	l := &fakeLocks{held: map[string]bool{}}
	old := diagTryLock
	diagTryLock = l.try
	t.Cleanup(func() { diagTryLock = old })
	return l
}

func TestAM003_DiagChannel(t *testing.T) {
	locks := useFakeLocks(t)
	uid := os.Getuid()
	dir := filepath.Join(shortSockDir(t), "diag")
	b, err := BindDiag(dir, uid)
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("diag dir mode %v", fi.Mode().Perm())
	}
	if fi, err := os.Lstat(b.Path()); err != nil || fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0o600 ||
		b.Path() != filepath.Join(dir, "d.sock") {
		t.Fatalf("diag socket %v %v", fi, err)
	}
	if !locks.held[filepath.Join(dir, "loopbackd.lock")] {
		t.Fatalf("diag lock not held")
	}
	// 第二个实例拿不到锁，也不会删掉正在用的 socket。
	if _, err := BindDiag(dir, uid); !errors.Is(err, ErrDiagBusy) {
		t.Fatalf("second BindDiag = %v, want ErrDiagBusy", err)
	}
	if _, err := os.Lstat(b.Path()); err != nil {
		t.Fatalf("socket removed by loser: %v", err)
	}

	cfg := config.Defaults()
	opts := DiagServerOptions(cfg, "0.1.0-test", "数据目录不属于本用户", "/Users/x/Library/Application Support/Loopback")
	opts.Peers = &fakePeers{uid: platform.SelfUID(), pid: 1, bundles: map[int32]string{}}
	srv, err := NewServerWith(opts, ServerExtras{})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(context.Background(), b.Listener()) }()
	h := &harness{t: t, sock: b.Path()}
	c := h.dial()
	r := c.call("", protocol.MethodHello, helloParams)
	if !r.OK || !strings.Contains(string(r.Result), `"instance_id":null`) || !strings.Contains(string(r.Result), `"mode":"degraded"`) {
		t.Fatalf("diag hello: %+v %s", r.Error, r.Result)
	}
	var st protocol.StatusResult
	if err := protocol.DecodeWire(c.call(agentToken, protocol.MethodStatus, nil).Result, &st); err != nil {
		t.Fatal(err)
	}
	if st.Mode != protocol.ModeDegraded || st.Healthy || st.DegradedReason == nil ||
		*st.DegradedReason != "数据目录不属于本用户（/Users/x/Library/Application Support/Loopback）" || st.Counts != nil {
		t.Fatalf("diag status: %+v", st)
	}
	for _, m := range []protocol.Method{protocol.MethodTasksList, protocol.MethodClientsRegister, protocol.MethodSubscribe, protocol.MethodItemsGet} {
		mustCode(t, c.call(uiToken, m, `{}`), protocol.CodeStorageUnavailable)
	}
	if err := srv.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if locks.held[filepath.Join(dir, "loopbackd.lock")] {
		t.Fatalf("lock not released")
	}
}

func TestAM003_DiagDirUnsafe(t *testing.T) {
	useFakeLocks(t)
	uid := os.Getuid()
	base := shortSockDir(t)
	wide := filepath.Join(base, "wide")
	if err := os.Mkdir(wide, 0o755); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	notDir := filepath.Join(base, "file")
	if err := os.WriteFile(notDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{"0755": wide, "symlink": link, "file": notDir} {
		if _, err := BindDiag(dir, uid); !errors.Is(err, ErrDiagUnsafe) {
			t.Errorf("%s: want ErrDiagUnsafe, got %v", name, err)
		}
	}
	// 别人的目录。
	if _, err := BindDiag(real, uid+1); !errors.Is(err, ErrDiagUnsafe) {
		t.Errorf("foreign uid: %v", err)
	}
	if fi, _ := os.Stat(wide); fi.Mode().Perm() != 0o755 {
		t.Errorf("unsafe dir was modified: %v", fi.Mode().Perm())
	}
	if DiagDir(501) != "/tmp/loopback-501-diag" || NewDiagPaths(501).Socket != "/tmp/loopback-501-diag/d.sock" ||
		NewDiagPaths(501).Lock != "/tmp/loopback-501-diag/loopbackd.lock" || DiagExitCode != 78 {
		t.Errorf("diag paths")
	}
}

// 回退目录只校验不修正；正常 socket 的目录由服务收紧（§14.1、AM-003）。
func TestAM003_ListenFallbackDirIsCheckedNotFixed(t *testing.T) {
	base := shortSockDir(t)
	wide := filepath.Join(base, "wide")
	if err := os.Mkdir(wide, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(filepath.Join(wide, "s.sock"), true); err == nil {
		t.Fatalf("fallback dir with 0755 accepted")
	}
	if fi, _ := os.Stat(wide); fi.Mode().Perm() != 0o755 {
		t.Fatalf("fallback dir modified")
	}
	if _, err := os.Lstat(filepath.Join(wide, "s.sock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket created in unsafe fallback dir")
	}
}

func TestConn_UIReserve(t *testing.T) {
	h := newHarness(t, harnessOpt{})
	s := h.srv.(*server)
	s.mu.Lock()
	s.maxConns = 4
	s.mu.Unlock()
	h.peers.set(311, "")
	for i := 0; i < 3; i++ {
		if !h.dial().call("", protocol.MethodStatus, nil).OK {
			t.Fatal("normal admission")
		}
	}
	h.dial().expectClosed()
	h.peers.set(appPID, config.UIBundleIDDefault)
	if !h.dial().call(uiToken, protocol.MethodStatus, nil).OK {
		t.Fatal("UI admission")
	}
}

func TestP01_TinyWriteBudget(t *testing.T) {
	h := newHarness(t, harnessOpt{cfg: func(c *config.Static) { c.RPCMaxLineBytes = 8 }})
	c := h.dial()
	c.send("123456789")
	if b, err := c.r.ReadByte(); err == nil {
		t.Fatalf("unexpected response byte %x", b)
	}
}

func TestConn_PartialFrameDeadlineDuringWait(t *testing.T) {
	reg := NewRegistry()
	started := make(chan struct{})
	RegisterCall(reg, protocol.MethodTasksWait, func(ctx context.Context, _ *Env, _ *protocol.TasksWaitParams) (*protocol.TasksWaitResult, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	h := newHarness(t, harnessOpt{reg: reg, extras: ServerExtras{IdleTimeout: 150 * time.Millisecond}})
	c := h.dial()
	c.send(`{"v":1,"id":"wait","method":"tasks.wait","token":"` + agentToken + `","params":{"timeout_s":30}}`)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not start")
	}
	if _, err := c.c.Write([]byte("{")); err != nil {
		t.Fatal(err)
	}
	_ = c.readResp()
	c.expectClosed()
}
