package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/platform"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// ---- P12：clients.* 走真实的 socket、鉴权、store 与 core（SPEC §6.3、§6.8、§19.1 P-05–P-08、P-11） ----

type p12Harness struct {
	t     *testing.T
	sock  string
	peers *fakePeers
	st    store.Store
	core  *core.Core
	clk   *core.FakeClock
}

const p12CLIPID = 5151 // 普通进程（非 App）

func newP12Harness(t *testing.T) *p12Harness {
	t.Helper()
	base := t.TempDir()
	sockDir := shortSockDir(t)
	cfg := config.Defaults()
	cfg.Paths = config.Paths{DataDir: filepath.Join(base, "data"), Socket: filepath.Join(sockDir, "run", "s.sock"),
		UIToken: filepath.Join(base, "data", config.UITokenFile)}
	cfg.RateBurst, cfg.RatePerClientRPS = 1000, 1000
	if err := os.MkdirAll(cfg.Paths.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.Paths.UIToken, []byte(uiToken), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, err := store.Open(ctx, store.Options{Path: filepath.Join(cfg.Paths.DataDir, "loopback.db"), BackupDir: filepath.Join(base, "backups")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	clk := core.NewFakeClock(time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC), nil)
	c := core.New(core.Deps{Store: st, Config: cfg, Clock: clk, Version: "test"})
	h := &p12Harness{t: t, sock: cfg.Paths.Socket, st: st, core: c, clk: clk,
		peers: &fakePeers{uid: platform.SelfUID(), pid: p12CLIPID, bundles: map[int32]string{appPID: config.UIBundleIDDefault}}}
	reg := NewRegistry()
	RegisterCommon(reg)
	RegisterClients(reg)
	opts := Options{Config: cfg, Core: c, Registry: reg, Peers: h.peers,
		ReadUIToken:   func() (string, error) { b, err := os.ReadFile(cfg.Paths.UIToken); return string(b), err },
		ServerVersion: "0.1.0-test", InstanceID: "inst_P12", StartedAt: time.Now()}
	srv, err := NewServerWith(opts, ServerExtras{})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := Listen(h.sock, false)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(context.Background(), ln) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		<-done
	})
	return h
}

func (h *p12Harness) dial() *client {
	h.t.Helper()
	return (&harness{t: h.t, sock: h.sock}).dial()
}

// asUI 把后续连接的对端设为 App（UI 身份需要 token 与 bundle 两个条件）；asCLI 设回普通进程。
func (h *p12Harness) asUI()  { h.peers.set(appPID, config.UIBundleIDDefault) }
func (h *p12Harness) asCLI() { h.peers.set(p12CLIPID, "") }

func (h *p12Harness) register(c *client, token, kind, name string, extra string) protocol.Response {
	h.t.Helper()
	params := `{"kind":"` + kind + `","name":"` + name + `"` + extra + `}`
	return c.call(token, protocol.MethodClientsRegister, params)
}

func p12DecodeResult[T any](t *testing.T, r protocol.Response) T {
	t.Helper()
	var out T
	if !r.OK {
		t.Fatalf("want ok, got %+v", r.Error)
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatalf("decode %s: %v", r.Result, err)
	}
	return out
}

func (h *p12Harness) cursor() int64 {
	var cur int64
	_ = h.st.Read(context.Background(), func(tx store.ReadTx) error { cur = tx.Cursor(); return nil })
	return cur
}

func (h *p12Harness) clientState(id string) protocol.ClientState {
	var s protocol.ClientState
	_ = h.st.Read(context.Background(), func(tx store.ReadTx) error {
		c, err := tx.Client(id)
		if err == nil {
			s = c.State
		}
		return err
	})
	return s
}

func (h *p12Harness) adminCall(method protocol.Method, clientID string) protocol.Response {
	h.t.Helper()
	h.asUI()
	defer h.asCLI()
	return h.dial().call(uiToken, method, `{"client_id":"`+clientID+`"}`)
}

func TestP05_RegisterOverSocket(t *testing.T) {
	h := newP12Harness(t)
	c := h.dial()
	// 字段校验先于业务：保留名、非法名字、非法 kind 都是 BAD_REQUEST，且不写库。
	before := h.cursor()
	for _, tc := range []struct{ kind, name, field string }{
		{"agent", "system", "name"}, {"agent", "Bad_Name", "name"}, {"robot", "codex", "kind"},
	} {
		r := h.register(c, "", tc.kind, tc.name, "")
		mustCode(t, r, protocol.CodeBadRequest)
		if r.Error.Details[protocol.DetailField] != tc.field {
			t.Fatalf("%s: details = %+v", tc.name, r.Error.Details)
		}
	}
	if h.cursor() != before {
		t.Fatal("validation errors advanced the cursor")
	}

	res := p12DecodeResult[protocol.ClientsRegisterResult](t, h.register(c, "", "agent", "codex", `,"display_name":"Codex","client_version":"1.2.3"`))
	if res.State != protocol.ClientPending || res.Token == "" || res.CredentialGen != 1 || res.Cursor == 0 {
		t.Fatalf("register = %+v", res)
	}
	// token 匹配：只读分支，不返回 token，cursor 不前进。
	cur := h.cursor()
	r := h.register(c, res.Token, "agent", "codex", "")
	again := p12DecodeResult[protocol.ClientsRegisterResult](t, r)
	if again.Token != "" || again.ClientID != res.ClientID || again.CredentialGen != 1 || again.Cursor != cur || h.cursor() != cur {
		t.Fatalf("idempotent register = %+v (cursor %d → %d)", again, cur, h.cursor())
	}
	if strings.Contains(string(r.Result), `"token"`) {
		t.Fatalf("token field present: %s", r.Result)
	}
	fallback := p12DecodeResult[protocol.ClientsRegisterResult](t, h.register(c, res.Token, "agent", "codex", `,"reissue_code":"000000"`))
	if fallback != again || h.cursor() != cur {
		t.Fatal("invalid code changed token-matching registration")
	}
	// 注册响应不进幂等缓存：带 request_id 重发不会重放第一次的结果（第二次按“名字已存在、没带 token”处理）。
	c2 := h.dial()
	r1 := h.register(c2, "", "source", "ci", `,"request_id":"same-id"`)
	first := p12DecodeResult[protocol.ClientsRegisterResult](t, r1)
	mustCode(t, h.register(c2, "", "source", "ci", `,"request_id":"same-id"`), protocol.CodeClientNameTaken)
	var n int
	_ = h.st.Read(context.Background(), func(tx store.ReadTx) error {
		for _, key := range []string{"", first.ClientID} {
			if rec, err := tx.Idempotency(key, "same-id"); err == nil && rec != nil {
				n++
			}
		}
		return nil
	})
	if n != 0 {
		t.Fatal("register result stored in idempotency cache")
	}
	// 无效 token 调用 hello、status、register 按匿名处理（AM-002 P00-09）。
	mustCode(t, c.call("bogus-token", protocol.MethodHello, helloParams), "")
	mustCode(t, h.register(c, "bogus-token", "agent", "codex", ""), protocol.CodeClientNameTaken)
}

func TestP06_PendingTokenAndWaitApproval(t *testing.T) {
	h := newP12Harness(t)
	c := h.dial()
	res := p12DecodeResult[protocol.ClientsRegisterResult](t, h.register(c, "", "agent", "codex", ""))
	// pending 的 token 调用业务方法 → CLIENT_PENDING_APPROVAL；UI 方法同样（pending 优先于 FORBIDDEN）。
	mustCode(t, c.call(res.Token, protocol.MethodTasksList, `{}`), protocol.CodeClientPendingApproval)
	mustCode(t, c.call(res.Token, protocol.MethodClientsApprove, `{"client_id":"`+res.ClientID+`"}`), protocol.CodeClientPendingApproval)
	// 匿名不能调用 wait_approval。
	mustCode(t, c.call("", protocol.MethodClientsWaitApproval, `{"timeout_s":1}`), protocol.CodeUnauthenticated)
	mustCode(t, c.call(res.Token, protocol.MethodClientsWaitApproval, `{"timeout_s":301}`), protocol.CodeBadRequest)

	// 阻塞等待：用户同意后立即返回。
	waiter := h.dial()
	got := make(chan protocol.Response, 1)
	go func() {
		got <- waiter.call(res.Token, protocol.MethodClientsWaitApproval, `{"timeout_s":4}`)
	}()
	time.Sleep(100 * time.Millisecond)
	start := time.Now()
	if r := h.adminCall(protocol.MethodClientsApprove, res.ClientID); !r.OK {
		t.Fatalf("approve: %+v", r.Error)
	}
	r := <-got
	if wr := p12DecodeResult[protocol.ClientsWaitApprovalResult](t, r); wr.State != protocol.ClientApproved {
		t.Fatalf("wait = %+v", wr)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("wait_approval returned late")
	}
	// 同意后 token 成为 agent 身份：wait_approval 立即返回 approved；UI 方法得到 FORBIDDEN。
	if wr := p12DecodeResult[protocol.ClientsWaitApprovalResult](t, c.call(res.Token, protocol.MethodClientsWaitApproval, `{"timeout_s":0}`)); wr.State != protocol.ClientApproved {
		t.Fatalf("approved wait = %+v", wr)
	}
	mustCode(t, c.call(res.Token, protocol.MethodClientsReissue, `{"client_id":"`+res.ClientID+`"}`), protocol.CodeForbidden)

	// 超过 TTL 后变为 expired：在途的等待返回 expired，token 作废，名字释放。
	p := p12DecodeResult[protocol.ClientsRegisterResult](t, h.register(c, "", "agent", "slowpoke", ""))
	go func() { got <- h.dial().call(p.Token, protocol.MethodClientsWaitApproval, `{"timeout_s":4}`) }()
	time.Sleep(100 * time.Millisecond)
	h.clk.Advance(24 * time.Hour)
	if _, err := h.core.Write(context.Background(), func(tx store.WriteTx) error {
		return h.core.Clients.ExpirePending(context.Background(), tx, h.clk.Now())
	}); err != nil {
		t.Fatal(err)
	}
	if wr := p12DecodeResult[protocol.ClientsWaitApprovalResult](t, <-got); wr.State != protocol.ClientExpired {
		t.Fatalf("wait after expiry = %+v", wr)
	}
	mustCode(t, c.call(p.Token, protocol.MethodClientsWaitApproval, `{"timeout_s":0}`), protocol.CodeUnauthenticated)
	if nr := p12DecodeResult[protocol.ClientsRegisterResult](t, h.register(c, p.Token, "agent", "slowpoke", "")); nr.ClientID == p.ClientID {
		t.Fatalf("name not released: %+v", nr)
	}
}

func TestP07_LimitsOverSocket(t *testing.T) {
	h := newP12Harness(t)
	c := h.dial()
	for i := 0; i < core.MaxPendingClients; i++ {
		p12DecodeResult[protocol.ClientsRegisterResult](t, h.register(c, "", "agent", "agent-"+string(rune('a'+i)), ""))
	}
	r := h.register(c, "", "agent", "eleventh", "")
	mustCode(t, r, protocol.CodeRateLimited)
	if !r.Error.Retryable || r.Error.Details[protocol.DetailRetryAfterMS] == nil {
		t.Fatalf("rate limited = %+v", r.Error)
	}

	h2 := newP12Harness(t)
	c2 := h2.dial()
	a := p12DecodeResult[protocol.ClientsRegisterResult](t, h2.register(c2, "", "agent", "codex", `,"display_name":"Codex"`))
	if r := h2.adminCall(protocol.MethodClientsApprove, a.ClientID); !r.OK {
		t.Fatal(r.Error)
	}
	r = h2.register(c2, "", "agent", "codex2", `,"display_name":"CODEX"`)
	mustCode(t, r, protocol.CodeBadRequest)
	if r.Error.Details[protocol.DetailField] != "display_name" {
		t.Fatalf("details = %+v", r.Error.Details)
	}
	for _, n := range core.ReservedClientNames {
		mustCode(t, h2.register(c2, "", "source", n, ""), protocol.CodeBadRequest)
	}
}

func TestP08_ReissueOverSocket(t *testing.T) {
	h := newP12Harness(t)
	h.core.Mutator = &idemMutator{c: h.core}
	c := h.dial()
	res := p12DecodeResult[protocol.ClientsRegisterResult](t, h.register(c, "", "agent", "codex", ""))
	if r := h.adminCall(protocol.MethodClientsApprove, res.ClientID); !r.OK {
		t.Fatal(r.Error)
	}
	code := p12DecodeResult[protocol.CodeResult](t, h.adminCall(protocol.MethodClientsReissue, res.ClientID))
	if len(code.Code) != 6 || code.Cursor == 0 {
		t.Fatalf("reissue = %+v", code)
	}
	// 一次性码不进幂等记录：同一个 request_id 重放得到新码，旧码作废（AM-002 的轮换做法）。
	h.asUI()
	ui := h.dial()
	p := `{"client_id":"` + res.ClientID + `","request_id":"rq-1"}`
	k1 := p12DecodeResult[protocol.CodeResult](t, ui.call(uiToken, protocol.MethodClientsReissue, p))
	k2 := p12DecodeResult[protocol.CodeResult](t, ui.call(uiToken, protocol.MethodClientsReissue, p))
	h.asCLI()
	if err := h.st.Read(context.Background(), func(tx store.ReadTx) error {
		if k2.Cursor != tx.Cursor() {
			t.Fatalf("reissue cursor %d, store cursor %d", k2.Cursor, tx.Cursor())
		}
		_, err := tx.Idempotency("ui", "rq-1")
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("expected empty cache: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if k1.Code == k2.Code || k1.Cursor <= code.Cursor || k2.Cursor <= k1.Cursor {
		t.Fatal("replay must rotate code and advance cursor")
	}
	mustCode(t, h.register(c, "", "agent", "codex", `,"reissue_code":"`+k1.Code+`"`), protocol.CodeClientNameTaken)
	nr := p12DecodeResult[protocol.ClientsRegisterResult](t, h.register(c, "", "agent", "codex", `,"reissue_code":"`+k2.Code+`"`))
	if nr.ClientID != res.ClientID || nr.CredentialGen != 2 || nr.Token == "" || nr.State != protocol.ClientApproved {
		t.Fatalf("register with code = %+v", nr)
	}
	// 重新发放后旧 token 作废：业务方法得到 UNAUTHENTICATED，新 token 可用。
	mustCode(t, c.call(res.Token, protocol.MethodClientsWaitApproval, `{"timeout_s":0}`), protocol.CodeUnauthenticated)
	mustCode(t, c.call(nr.Token, protocol.MethodClientsWaitApproval, `{"timeout_s":0}`), "")
	// 码只能用一次；非法码格式是 BAD_REQUEST。
	mustCode(t, h.register(c, "", "agent", "codex", `,"reissue_code":"`+k2.Code+`"`), protocol.CodeClientNameTaken)
	mustCode(t, h.register(c, "", "agent", "codex", `,"reissue_code":"12ab56"`), protocol.CodeBadRequest)
	// 10 分钟后失效。
	k3 := p12DecodeResult[protocol.CodeResult](t, h.adminCall(protocol.MethodClientsReissue, res.ClientID))
	h.clk.Advance(10*time.Minute + time.Second)
	mustCode(t, h.register(c, "", "agent", "codex", `,"reissue_code":"`+k3.Code+`"`), protocol.CodeClientNameTaken)
	// 不存在的客户端、缺少 client_id。
	mustCode(t, h.adminCall(protocol.MethodClientsReissue, "cli_NOPE"), protocol.CodeNotFound)
	mustCode(t, h.adminCall(protocol.MethodClientsReissue, ""), protocol.CodeBadRequest)
}

func TestP11_RemovedTokenUnauthenticated(t *testing.T) {
	h := newP12Harness(t)
	c := h.dial()
	res := p12DecodeResult[protocol.ClientsRegisterResult](t, h.register(c, "", "agent", "codex", ""))
	if r := h.adminCall(protocol.MethodClientsApprove, res.ClientID); !r.OK {
		t.Fatal(r.Error)
	}
	mustCode(t, c.call(res.Token, protocol.MethodClientsWaitApproval, `{"timeout_s":0}`), "")
	if r := h.adminCall(protocol.MethodClientsRemove, res.ClientID); !r.OK {
		t.Fatal(r.Error)
	}
	if h.clientState(res.ClientID) != protocol.ClientRemoved {
		t.Fatal("not removed")
	}
	// 受限方法 → UNAUTHENTICATED；hello、status 按匿名处理；register 按“token 不匹配”（名字已释放，新建）。
	mustCode(t, c.call(res.Token, protocol.MethodClientsWaitApproval, `{"timeout_s":0}`), protocol.CodeUnauthenticated)
	mustCode(t, c.call(res.Token, protocol.MethodTasksList, `{}`), protocol.CodeUnauthenticated)
	mustCode(t, c.call(res.Token, protocol.MethodHello, helloParams), "")
	st := p12DecodeResult[protocol.StatusResult](t, c.call(res.Token, protocol.MethodStatus, `{}`))
	if st.Agents != nil {
		t.Fatalf("removed token got authenticated status: %+v", st)
	}
	nr := p12DecodeResult[protocol.ClientsRegisterResult](t, h.register(c, res.Token, "agent", "codex", ""))
	if nr.ClientID == res.ClientID || nr.Token == "" {
		t.Fatalf("re-register = %+v", nr)
	}
	mustCode(t, h.adminCall(protocol.MethodClientsRemove, res.ClientID), protocol.CodeInvalidState)
}

// 被拒绝客户端的 token 与已移除的一样作废（AM-006 P02-3）；CLIENT_REJECTED 只由 register 对被拒绝的名字返回。
func TestP12_RejectedTokenOverSocket(t *testing.T) {
	h := newP12Harness(t)
	c := h.dial()
	res := p12DecodeResult[protocol.ClientsRegisterResult](t, h.register(c, "", "agent", "evil", ""))
	if r := h.adminCall(protocol.MethodClientsReject, res.ClientID); !r.OK {
		t.Fatal(r.Error)
	}
	mustCode(t, c.call(res.Token, protocol.MethodClientsWaitApproval, `{"timeout_s":0}`), protocol.CodeUnauthenticated)
	mustCode(t, c.call(res.Token, protocol.MethodTasksList, `{}`), protocol.CodeUnauthenticated)
	mustCode(t, c.call(res.Token, protocol.MethodHello, helloParams), "")
	mustCode(t, h.register(c, res.Token, "agent", "evil", ""), protocol.CodeClientRejected)
	mustCode(t, h.register(c, "", "agent", "evil", ""), protocol.CodeClientRejected)
	mustCode(t, h.adminCall(protocol.MethodClientsApprove, res.ClientID), protocol.CodeInvalidState)
	mustCode(t, h.adminCall(protocol.MethodClientsReject, res.ClientID), protocol.CodeInvalidState)

	// 拒绝已批准的客户端：token 立即作废，名字保持拒绝。
	a := p12DecodeResult[protocol.ClientsRegisterResult](t, h.register(c, "", "source", "ci", ""))
	if r := h.adminCall(protocol.MethodClientsApprove, a.ClientID); !r.OK {
		t.Fatal(r.Error)
	}
	mustCode(t, c.call(a.Token, protocol.MethodClientsWaitApproval, `{"timeout_s":0}`), "")
	if r := h.adminCall(protocol.MethodClientsReject, a.ClientID); !r.OK {
		t.Fatal(r.Error)
	}
	mustCode(t, c.call(a.Token, protocol.MethodClientsWaitApproval, `{"timeout_s":0}`), protocol.CodeUnauthenticated)
	mustCode(t, h.register(c, a.Token, "source", "ci", ""), protocol.CodeClientRejected)
}

// 权限矩阵（§6.8）：clients.approve/reject/remove/reissue 只允许 ui；agent、source 得 FORBIDDEN，匿名得 UNAUTHENTICATED。
func TestP12_AdminMethodsPermissions(t *testing.T) {
	h := newP12Harness(t)
	c := h.dial()
	ag := p12DecodeResult[protocol.ClientsRegisterResult](t, h.register(c, "", "agent", "codex", ""))
	if r := h.adminCall(protocol.MethodClientsApprove, ag.ClientID); !r.OK {
		t.Fatal(r.Error)
	}
	for _, m := range []protocol.Method{protocol.MethodClientsApprove, protocol.MethodClientsReject, protocol.MethodClientsRemove, protocol.MethodClientsReissue} {
		p := `{"client_id":"` + ag.ClientID + `"}`
		mustCode(t, c.call("", m, p), protocol.CodeUnauthenticated)
		mustCode(t, c.call(ag.Token, m, p), protocol.CodeForbidden)
		// UI token 但对端不是 App：按匿名处理。
		mustCode(t, c.call(uiToken, m, p), protocol.CodeUnauthenticated)
	}
	if h.clientState(ag.ClientID) != protocol.ClientApproved {
		t.Fatal("state changed by unauthorized calls")
	}
}
