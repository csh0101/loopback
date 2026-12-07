package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// ---- P12 测试：注册、审批、重新发放凭据、过期（SPEC §6.3、§9.6、§19.1 P-05–P-08、P-11） ----
// 复用 P03 的测试环境（真实 store + FakeClock + 记录型 Notifier）；alpha、beta、gamma 是已批准的智能体，src 是已批准的命令行来源。

func (e *p3Env) p12Register(token string, kind protocol.ClientKind, name string, opts ...func(*protocol.ClientsRegisterParams)) (*protocol.ClientsRegisterResult, error) {
	in := &protocol.ClientsRegisterParams{Kind: kind, Name: name}
	for _, o := range opts {
		o(in)
	}
	var res *protocol.ClientsRegisterResult
	err := e.try(func(tx store.WriteTx) error {
		var err error
		res, err = e.c.Clients.Register(e.ctx, tx, token, in)
		return err
	})
	return res, err
}

func (e *p3Env) p12MustRegister(token string, kind protocol.ClientKind, name string, opts ...func(*protocol.ClientsRegisterParams)) *protocol.ClientsRegisterResult {
	e.t.Helper()
	res, err := e.p12Register(token, kind, name, opts...)
	if err != nil {
		e.t.Fatalf("register %s: %v", name, err)
	}
	return res
}

func p12WithDisplay(s string) func(*protocol.ClientsRegisterParams) {
	return func(p *protocol.ClientsRegisterParams) { p.DisplayName = &s }
}

func p12WithCode(s string) func(*protocol.ClientsRegisterParams) {
	return func(p *protocol.ClientsRegisterParams) { p.ReissueCode = &s }
}

func (e *p3Env) p12Client(id string) *store.Client {
	e.t.Helper()
	var c *store.Client
	e.read(func(tx store.ReadTx) error { var err error; c, err = tx.Client(id); return err })
	return c
}

func (e *p3Env) p12Admin(f func(context.Context, store.WriteTx, Principal, string) error, id string) error {
	return e.try(func(tx store.WriteTx) error { return f(e.ctx, tx, e.ui(), id) })
}

func (e *p3Env) p12Reissue(id string) (*protocol.CodeResult, error) {
	var res *protocol.CodeResult
	err := e.try(func(tx store.WriteTx) error {
		var err error
		res, err = e.c.Clients.Reissue(e.ctx, tx, e.ui(), id)
		return err
	})
	return res, err
}

func (e *p3Env) p12Expire() {
	e.t.Helper()
	e.write(func(tx store.WriteTx) error { return e.c.Clients.ExpirePending(e.ctx, tx, e.clk.Now()) })
}

// p12Alert 返回 CLIENT_APPROVAL 提醒（含已解决的），没有时返回 nil。
func (e *p3Env) p12Alert(clientID string) *store.Item {
	e.t.Helper()
	var out *store.Item
	e.read(func(tx store.ReadTx) error {
		items, err := tx.ListItems(store.ItemQuery{Kinds: []protocol.Kind{protocol.KindAlert}})
		for _, it := range items {
			if it.Alert != nil && it.Alert.Code == protocol.AlertClientApproval && it.Alert.SubjectID == clientID {
				out = it
			}
		}
		return err
	})
	return out
}

func (e *p3Env) p12ApprovalIntents(clientID string) int {
	n := 0
	for _, i := range e.notes.got {
		if i.Category == protocol.NotifyApproval && i.CollapseKey == "approval:"+clientID {
			n++
		}
	}
	return n
}

func p12DetailOf(err error, key string) any {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return pe.Details[key]
	}
	return nil
}

func TestP05_RegisterFiveCases(t *testing.T) {
	e := newP3(t)

	// 情况 5：新名字 → pending，返回 token 与 credential_gen=1；数据库只存哈希。
	res := e.p12MustRegister("", protocol.ClientAgent, "codex")
	if res.State != protocol.ClientPending || res.Token == "" || res.CredentialGen != 1 || !strings.HasPrefix(res.ClientID, "cli_") {
		t.Fatalf("new registration = %+v", res)
	}
	cl := e.p12Client(res.ClientID)
	if cl.TokenHash != HashSecret(res.Token) || cl.TokenHash == res.Token || cl.DisplayName != "codex" || cl.Letter != "C" {
		t.Fatalf("stored client = %+v", cl)
	}
	if a := e.p12Alert(res.ClientID); a == nil || a.State != protocol.StateAlertOpen || a.Title != "codex 请求接入" ||
		!strings.HasPrefix(a.Summary, "智能体 · codex · 首次出现 ") || a.Origin.ChannelLabel != "系统提醒" ||
		a.Origin.SourceType != protocol.SourceTypeAgent {
		t.Fatalf("approval alert = %+v", a)
	}

	// 情况 3：token 匹配 → 当前状态，不返回 token。
	again := e.p12MustRegister(res.Token, protocol.ClientAgent, "codex")
	if again.ClientID != res.ClientID || again.State != protocol.ClientPending || again.Token != "" || again.CredentialGen != 1 {
		t.Fatalf("token-matching re-register = %+v", again)
	}

	// 情况 4：没带 token、token 不匹配、带了无效 token → CLIENT_NAME_TAKEN，details.hint 提示重新发放凭据。
	for _, tok := range []string{"", "not-a-real-token", "h-alpha"} {
		_, err := e.p12Register(tok, protocol.ClientAgent, "codex")
		wantCode(t, err, protocol.CodeClientNameTaken)
		if h, _ := p12DetailOf(err, protocol.DetailHint).(string); !strings.Contains(h, "重新发放凭据") {
			t.Fatalf("hint = %q", h)
		}
	}
	// kind 不同也算名字被占用。
	_, err := e.p12Register(res.Token, protocol.ClientSource, "codex")
	wantCode(t, err, protocol.CodeClientNameTaken)

	// 无效 token 对新名字按新注册处理（AM-002 P00-09）。
	other := e.p12MustRegister("garbage-token", protocol.ClientSource, "deploy-bot", p12WithDisplay("部署脚本"))
	if other.State != protocol.ClientPending || other.Token == "" {
		t.Fatalf("invalid token + new name = %+v", other)
	}
	if a := e.p12Alert(other.ClientID); a == nil || a.Origin.SourceType != protocol.SourceTypeCLI ||
		!strings.HasPrefix(a.Summary, "命令行来源 · deploy-bot") {
		t.Fatalf("cli approval alert = %+v", a)
	}

	// 情况 1：重新发放凭据。
	code, err := e.p12Reissue(res.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	re := e.p12MustRegister("", protocol.ClientAgent, "codex", p12WithCode(code.Code))
	if re.ClientID != res.ClientID || re.Token == "" || re.Token == res.Token || re.CredentialGen != 2 || re.State != protocol.ClientPending {
		t.Fatalf("reissue = %+v", re)
	}

	// 情况 2：名字被拒绝。
	if err := e.p12Admin(e.c.Clients.Reject, res.ClientID); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{"", re.Token} {
		_, err = e.p12Register(tok, protocol.ClientAgent, "codex")
		wantCode(t, err, protocol.CodeClientRejected)
	}

	// 原记录为 removed：名字释放，新建记录（client_id 永不复用）。
	if err := e.p12Admin(e.c.Clients.Remove, other.ClientID); err != nil {
		t.Fatal(err)
	}
	fresh := e.p12MustRegister(other.Token, protocol.ClientSource, "deploy-bot")
	if fresh.ClientID == other.ClientID || fresh.Token == "" || fresh.State != protocol.ClientPending {
		t.Fatalf("re-register after removal = %+v", fresh)
	}

	// 数据库文件里没有任何明文 token（P-05：只存哈希）。
	e.st.Close()
	dir := filepath.Dir(p12DBPath(t, e))
	for _, tok := range []string{res.Token, re.Token, other.Token, fresh.Token} {
		p12AssertNotInFiles(t, dir, tok)
	}
}

// p12DBPath 找到测试数据库文件。
func p12DBPath(t *testing.T, e *p3Env) string {
	t.Helper()
	var found string
	// newP3 的数据库在 t.TempDir() 下；通过 store 选项无法取回路径，所以在测试临时目录的根下查找。
	root := filepath.Dir(t.TempDir())
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && info != nil && !info.IsDir() && info.Name() == "loopback.db" {
			found = p
		}
		return nil
	})
	if found == "" {
		t.Fatal("database file not found")
	}
	return found
}

func p12AssertNotInFiles(t *testing.T, dir, secret string) {
	t.Helper()
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		b, rerr := os.ReadFile(p)
		if rerr == nil && strings.Contains(string(b), secret) {
			t.Fatalf("secret found in %s", p)
		}
		return nil
	})
}

func TestP05_FieldValidation(t *testing.T) {
	cases := []struct {
		in    protocol.ClientsRegisterParams
		field string
	}{
		{protocol.ClientsRegisterParams{Kind: "robot", Name: "x"}, "kind"},
		{protocol.ClientsRegisterParams{Kind: protocol.ClientAgent, Name: ""}, "name"},
		{protocol.ClientsRegisterParams{Kind: protocol.ClientAgent, Name: "Codex"}, "name"},
		{protocol.ClientsRegisterParams{Kind: protocol.ClientAgent, Name: "-codex"}, "name"},
		{protocol.ClientsRegisterParams{Kind: protocol.ClientAgent, Name: strings.Repeat("a", 33)}, "name"},
		{protocol.ClientsRegisterParams{Kind: protocol.ClientAgent, Name: "a_b"}, "name"},
		{protocol.ClientsRegisterParams{Kind: protocol.ClientAgent, Name: "ok", DisplayName: sp("   ")}, "display_name"},
		{protocol.ClientsRegisterParams{Kind: protocol.ClientAgent, Name: "ok", DisplayName: sp(strings.Repeat("长", 33))}, "display_name"},
		{protocol.ClientsRegisterParams{Kind: protocol.ClientAgent, Name: "ok", Letter: sp("ABC")}, "letter"},
		{protocol.ClientsRegisterParams{Kind: protocol.ClientAgent, Name: "ok", Letter: sp("")}, "letter"},
		{protocol.ClientsRegisterParams{Kind: protocol.ClientAgent, Name: "ok", ReissueCode: sp("12345")}, "reissue_code"},
		{protocol.ClientsRegisterParams{Kind: protocol.ClientAgent, Name: "ok", ReissueCode: sp("12345a")}, "reissue_code"},
	}
	for _, c := range cases {
		err := ValidateClientsRegister(&c.in)
		wantCode(t, err, protocol.CodeBadRequest)
		if f, _ := p12DetailOf(err, protocol.DetailField).(string); f != c.field {
			t.Errorf("%+v: field = %q, want %q", c.in, f, c.field)
		}
	}
	ok := protocol.ClientsRegisterParams{Kind: protocol.ClientSource, Name: "a-1", DisplayName: sp(" 部署  脚本 "), Letter: sp("部"),
		ReissueCode: sp("012345")}
	if err := ValidateClientsRegister(&ok); err != nil {
		t.Fatalf("valid params rejected: %v", err)
	}
	for _, v := range []int{-1, 301} {
		wantCode(t, ValidateWaitApproval(&protocol.ClientsWaitApprovalParams{TimeoutS: v}), protocol.CodeBadRequest)
	}
	wantCode(t, ValidateClientID(&protocol.ClientIDParams{}), protocol.CodeBadRequest)
}

func TestP06_WaitApprovalAndExpiry(t *testing.T) {
	e := newP3(t)
	res := e.p12MustRegister("", protocol.ClientAgent, "codex", p12WithDisplay("Codex CLI"))
	pending := Principal{Role: protocol.RolePending, Client: e.p12Client(res.ClientID)}

	// 用户同意后，wait_approval 立即返回。
	done := make(chan *protocol.ClientsWaitApprovalResult, 1)
	go func() {
		r, err := e.c.Clients.WaitApproval(e.ctx, pending, &protocol.ClientsWaitApprovalParams{TimeoutS: 30})
		if err != nil {
			t.Error(err)
		}
		done <- r
	}()
	time.Sleep(50 * time.Millisecond) // 让等待者先登记（即使晚登记也会先读到 approved）
	start := time.Now()
	if err := e.p12Admin(e.c.Clients.Approve, res.ClientID); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r == nil || r.State != protocol.ClientApproved {
			t.Fatalf("wait result = %+v", r)
		}
		if time.Since(start) > 2*time.Second {
			t.Fatalf("wait returned late")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("wait_approval did not return after approve")
	}
	// 同意时提醒自动解决（T22「已同意接入」）。
	a := e.p12Alert(res.ClientID)
	if a == nil || a.State != protocol.StateResolved {
		t.Fatalf("alert after approve = %+v", a)
	}
	if tl := e.lastTL(a.Seq); tl.Type != protocol.TLAlertResolved || tl.Text != "已同意接入" {
		t.Fatalf("resolve timeline = %+v", tl)
	}
	if c := e.p12Client(res.ClientID); c.State != protocol.ClientApproved || c.ApprovedAt == nil {
		t.Fatalf("client after approve = %+v", c)
	}
	// 已批准的调用方立即得到 approved；超时返回当前状态。
	r, err := e.c.Clients.WaitApproval(e.ctx, Principal{Role: protocol.RoleAgent, Client: e.p12Client(res.ClientID)},
		&protocol.ClientsWaitApprovalParams{TimeoutS: 0})
	if err != nil || r.State != protocol.ClientApproved {
		t.Fatalf("approved wait = %+v %v", r, err)
	}
	wantCode(t, e.p12Admin(e.c.Clients.Approve, res.ClientID), protocol.CodeInvalidState)

	// 超过 TTL 后变为 expired，名字被释放，提醒解决。
	late := e.p12MustRegister("", protocol.ClientAgent, "slowpoke")
	waiter := Principal{Role: protocol.RolePending, Client: e.p12Client(late.ClientID)}
	r, err = e.c.Clients.WaitApproval(e.ctx, waiter, &protocol.ClientsWaitApprovalParams{TimeoutS: 1})
	if err != nil || r.State != protocol.ClientPending {
		t.Fatalf("timeout wait = %+v %v", r, err)
	}
	expired := make(chan protocol.ClientState, 1)
	go func() {
		r, err := e.c.Clients.WaitApproval(e.ctx, waiter, &protocol.ClientsWaitApprovalParams{TimeoutS: 30})
		if err != nil {
			t.Error(err)
			expired <- ""
			return
		}
		expired <- r.State
	}()
	e.clk.Advance(23*time.Hour + 59*time.Minute)
	e.p12Expire()
	if c := e.p12Client(late.ClientID); c.State != protocol.ClientPending {
		t.Fatalf("expired too early: %s", c.State)
	}
	e.clk.Advance(time.Minute)
	e.p12Expire()
	select {
	case s := <-expired:
		if s != protocol.ClientExpired {
			t.Fatalf("wait after expiry = %q", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("wait did not return after expiry")
	}
	if c := e.p12Client(late.ClientID); c.State != protocol.ClientExpired {
		t.Fatalf("state = %s", c.State)
	}
	if a := e.p12Alert(late.ClientID); a == nil || a.State != protocol.StateResolved {
		t.Fatalf("alert after expiry = %+v", a)
	} else if tl := e.lastTL(a.Seq); tl.Type != protocol.TLAlertResolved || tl.Text != "接入请求已过期" {
		t.Fatalf("resolve timeline = %+v", tl)
	}
	again := e.p12MustRegister(late.Token, protocol.ClientAgent, "slowpoke")
	if again.ClientID == late.ClientID || again.Token == "" || again.State != protocol.ClientPending {
		t.Fatalf("re-register after expiry = %+v", again)
	}
}

// Register 新建前先把超过 TTL 的 pending 改为 expired，即使计时器还没跑（名字立即释放）。
func TestP06_RegisterExpiresOverdueFirst(t *testing.T) {
	e := newP3(t)
	old := e.p12MustRegister("", protocol.ClientAgent, "codex")
	e.clk.Advance(25 * time.Hour)
	nw := e.p12MustRegister(old.Token, protocol.ClientAgent, "codex")
	if nw.ClientID == old.ClientID || nw.Token == "" {
		t.Fatalf("overdue pending not released: %+v", nw)
	}
	if c := e.p12Client(old.ClientID); c.State != protocol.ClientExpired {
		t.Fatalf("old state = %s", c.State)
	}
	// 只读分支不认超时的 pending。
	e.clk.Advance(25 * time.Hour)
	var hit bool
	e.read(func(tx store.ReadTx) error {
		_, ok, err := e.c.Clients.(RegisterPeeker).PeekRegister(e.ctx, tx, nw.Token,
			&protocol.ClientsRegisterParams{Kind: protocol.ClientAgent, Name: "codex"})
		hit = ok
		return err
	})
	if hit {
		t.Fatal("peek accepted an overdue pending registration")
	}
}

func TestP07_PendingLimitDisplayNameReserved(t *testing.T) {
	e := newP3(t)
	var first *protocol.ClientsRegisterResult
	for i := 0; i < MaxPendingClients; i++ {
		r := e.p12MustRegister("", protocol.ClientAgent, "agent-"+string(rune('a'+i)))
		if i == 0 {
			first = r
		}
		e.clk.Advance(time.Minute)
	}
	_, err := e.p12Register("", protocol.ClientAgent, "eleventh")
	wantCode(t, err, protocol.CodeRateLimited)
	if ms, _ := p12DetailOf(err, protocol.DetailRetryAfterMS).(int64); ms <= 0 {
		t.Fatalf("retry_after_ms = %v", p12DetailOf(err, protocol.DetailRetryAfterMS))
	}
	// token 匹配的重复注册、重新发放凭据不受上限影响。
	if r := e.p12MustRegister(first.Token, protocol.ClientAgent, "agent-a"); r.ClientID != first.ClientID {
		t.Fatalf("idempotent register = %+v", r)
	}
	// 同意一个之后有空位。
	if err := e.p12Admin(e.c.Clients.Approve, first.ClientID); err != nil {
		t.Fatal(err)
	}
	e.p12MustRegister("", protocol.ClientAgent, "eleventh")

	e2 := newP3(t)
	// display_name 与已批准客户端重复（不区分大小写）→ BAD_REQUEST(field=display_name)。
	for _, d := range []string{"Alpha", "ALPHA", " alpha "} {
		_, err := e2.p12Register("", protocol.ClientAgent, "alpha2", p12WithDisplay(d))
		wantCode(t, err, protocol.CodeBadRequest)
		if f, _ := p12DetailOf(err, protocol.DetailField).(string); f != "display_name" {
			t.Fatalf("field = %q", f)
		}
	}
	// 缺省 display_name 等于 name，同样参与比较。
	_, err = e2.p12Register("", protocol.ClientAgent, "beta", p12WithDisplay("Beta"))
	wantCode(t, err, protocol.CodeClientNameTaken) // 名字本身已被占用，先于显示名
	// 保留名被拒绝。
	for _, n := range ReservedClientNames {
		_, err := e2.p12Register("", protocol.ClientAgent, n)
		wantCode(t, err, protocol.CodeBadRequest)
		if f, _ := p12DetailOf(err, protocol.DetailField).(string); f != "name" {
			t.Fatalf("%s: field = %q", n, f)
		}
	}
	// 显示名与已接入的客户端相似时，提醒里加提示（§9.6）。
	r := e2.p12MustRegister("", protocol.ClientAgent, "alpha-2", p12WithDisplay("Alpha!"))
	if a := e2.p12Alert(r.ClientID); a == nil || !strings.Contains(a.Summary, "名字与已接入的 Alpha 相似") {
		t.Fatalf("similar hint missing: %+v", a)
	}
	r = e2.p12MustRegister("", protocol.ClientAgent, "unrelated", p12WithDisplay("Zed"))
	if a := e2.p12Alert(r.ClientID); a == nil || strings.Contains(a.Summary, "相似") {
		t.Fatalf("unexpected similar hint: %+v", a)
	}
}

func TestAM041FoloReservedClientName(t *testing.T) {
	e := newP3(t)
	found := false
	for _, name := range ReservedClientNames {
		if name == "folo" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("folo 必须在 ReservedClientNames 中")
	}
	for _, kind := range []protocol.ClientKind{protocol.ClientAgent, protocol.ClientSource} {
		_, err := e.p12Register("", kind, "folo")
		wantCode(t, err, protocol.CodeBadRequest)
		if f, _ := p12DetailOf(err, protocol.DetailField).(string); f != "name" {
			t.Fatalf("%s: field = %q", kind, f)
		}
	}
}

func TestP07_SimilarNames(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"Codex", "codex", true},
		{"Claude Code", "claude-code", true},
		{"Codex", "Codx", true},
		{"Cursor Agent", "Cursor Agnet", true},
		{"ab", "ac", false},
		{"Codex", "Gemini", false},
		{"!!!", "???", false},
	} {
		if got := clientsSimilarNames(c.a, c.b); got != c.want {
			t.Errorf("similar(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestP08_ReissueCredentials(t *testing.T) {
	e := newP3(t)
	res := e.p12MustRegister("", protocol.ClientAgent, "codex")
	if err := e.p12Admin(e.c.Clients.Approve, res.ClientID); err != nil {
		t.Fatal(err)
	}
	code, err := e.p12Reissue(res.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	if len(code.Code) != 6 || strings.Trim(code.Code, "0123456789") != "" || !code.ExpiresAt.Equal(e.clk.Now().Add(10*time.Minute)) {
		t.Fatalf("code = %+v", code)
	}
	if c := e.p12Client(res.ClientID); c.ReissueCodeHash == nil || *c.ReissueCodeHash != HashSecret(code.Code) {
		t.Fatalf("code not stored as hash: %+v", c)
	}
	// 生成码不影响旧 token。
	if again := e.p12MustRegister(res.Token, protocol.ClientAgent, "codex"); again.ClientID != res.ClientID {
		t.Fatalf("old token rejected before code use: %+v", again)
	}
	re := e.p12MustRegister("", protocol.ClientAgent, "codex", p12WithCode(code.Code))
	if re.ClientID != res.ClientID || re.State != protocol.ClientApproved || re.CredentialGen != 2 || re.Token == "" {
		t.Fatalf("reissue = %+v", re)
	}
	// 旧 token 作废：查不到记录（鉴权按无效 token 处理），注册按“token 不匹配”处理。
	e.read(func(tx store.ReadTx) error {
		if _, err := tx.ClientByTokenHash(HashSecret(res.Token)); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("old token still resolves: %v", err)
		}
		c, err := tx.ClientByTokenHash(HashSecret(re.Token))
		if err != nil || c.ID != res.ClientID {
			t.Fatalf("new token: %+v %v", c, err)
		}
		return nil
	})
	_, err = e.p12Register(res.Token, protocol.ClientAgent, "codex")
	wantCode(t, err, protocol.CodeClientNameTaken)
	// 码只能用一次。
	_, err = e.p12Register("", protocol.ClientAgent, "codex", p12WithCode(code.Code))
	wantCode(t, err, protocol.CodeClientNameTaken)
	if r, _ := p12DetailOf(err, protocol.DetailReason).(string); r != "reissue_code_invalid" {
		t.Fatalf("reason = %q", r)
	}

	// 10 分钟后失效。
	code2, err := e.p12Reissue(res.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(10 * time.Minute)
	_, err = e.p12Register("", protocol.ClientAgent, "codex", p12WithCode(code2.Code))
	wantCode(t, err, protocol.CodeClientNameTaken)

	// 新码作废旧码；5 次错误尝试后码作废。
	c3, _ := e.p12Reissue(res.ClientID)
	c4, _ := e.p12Reissue(res.ClientID)
	if c3.Code != c4.Code {
		_, err = e.p12Register("", protocol.ClientAgent, "codex", p12WithCode(c3.Code))
		wantCode(t, err, protocol.CodeClientNameTaken)
	}
	wrong := "000000"
	if c4.Code == wrong {
		wrong = "000001"
	}
	for i := 0; i < ReissueCodeMaxFails-1; i++ { // 上面用旧码已经错了至多一次
		_, _ = e.p12Register("", protocol.ClientAgent, "codex", p12WithCode(wrong))
	}
	if c3.Code == c4.Code {
		_, _ = e.p12Register("", protocol.ClientAgent, "codex", p12WithCode(wrong))
	}
	_, err = e.p12Register("", protocol.ClientAgent, "codex", p12WithCode(c4.Code))
	wantCode(t, err, protocol.CodeClientNameTaken)
	// 重新生成后恢复可用。
	c5, _ := e.p12Reissue(res.ClientID)
	if r := e.p12MustRegister("", protocol.ClientAgent, "codex", p12WithCode(c5.Code)); r.CredentialGen != 3 {
		t.Fatalf("after burn + reissue: %+v", r)
	}

	// 只有 pending、approved 能重新发放；不存在返回 NOT_FOUND；非 ui 返回 FORBIDDEN。
	_, err = e.p12Reissue("cli_NOPE")
	wantCode(t, err, protocol.CodeNotFound)
	if err := e.p12Admin(e.c.Clients.Reject, res.ClientID); err != nil {
		t.Fatal(err)
	}
	_, err = e.p12Reissue(res.ClientID)
	wantCode(t, err, protocol.CodeInvalidState)
	err = e.try(func(tx store.WriteTx) error {
		_, err := e.c.Clients.Reissue(e.ctx, tx, e.agent("alpha"), e.ids["alpha"])
		return err
	})
	wantCode(t, err, protocol.CodeForbidden)
}

func TestP11_RemoveClient(t *testing.T) {
	e := newP3(t)
	// alpha 持有一件事项、beta 被指派一件；alpha 有路由。
	seq := e.create(protocol.AssignToPool, "")
	e.claim(seq, "alpha")
	assigned := e.create(protocol.AssignToAgent, "alpha")
	srcID := protocol.SourceIDCLIPrefix + e.ids["src"]
	e.write(func(tx store.WriteTx) error {
		return tx.AddRoute(protocol.Route{SourceID: srcID, ClientID: e.ids["alpha"]})
	})
	if err := e.p12Admin(e.c.Clients.Remove, e.ids["alpha"]); err != nil {
		t.Fatal(err)
	}
	c := e.p12Client(e.ids["alpha"])
	if c.State != protocol.ClientRemoved {
		t.Fatalf("state = %s", c.State)
	}
	// token 作废（rpc 层见 TestP11_RemovedTokenUnauthenticated）；名字可以重新注册。
	it := e.item(seq)
	if it.State != protocol.StatePending || it.HolderClientID != nil || e.lastTL(seq).Type != protocol.TLTaskHolderRemoved {
		t.Fatalf("held item after remove = %+v", it)
	}
	if it := e.item(assigned); it.AssigneeClientID != nil {
		t.Fatalf("assignee not cleared")
	}
	e.read(func(tx store.ReadTx) error {
		routes, err := tx.Routes()
		if len(routes) != 0 {
			t.Fatalf("routes = %+v", routes)
		}
		return err
	})
	r := e.p12MustRegister("h-alpha", protocol.ClientAgent, "alpha", p12WithDisplay("Alpha2"))
	if r.ClientID == e.ids["alpha"] || r.State != protocol.ClientPending {
		t.Fatalf("re-register = %+v", r)
	}
	wantCode(t, e.p12Admin(e.c.Clients.Remove, e.ids["alpha"]), protocol.CodeInvalidState)
	wantCode(t, e.p12Admin(e.c.Clients.Remove, "cli_NOPE"), protocol.CodeNotFound)

	// 命令行来源被移除：来源标为 removed，路由删除，来源提醒解决。
	e.write(func(tx store.WriteTx) error {
		if err := tx.AddRoute(protocol.Route{SourceID: srcID, ClientID: e.ids["beta"]}); err != nil {
			return err
		}
		_, err := e.c.Transitions.RaiseAlert(e.ctx, tx, AlertSpec{Code: protocol.AlertSourceAuth, SubjectID: srcID, Title: "脚本需要重新授权"})
		return err
	})
	if err := e.p12Admin(e.c.Clients.Remove, e.ids["src"]); err != nil {
		t.Fatal(err)
	}
	e.read(func(tx store.ReadTx) error {
		s, err := tx.Source(srcID)
		if err != nil || s.Status != protocol.SourceRemoved {
			t.Fatalf("source = %+v %v", s, err)
		}
		routes, _ := tx.Routes()
		if len(routes) != 0 {
			t.Fatalf("routes = %+v", routes)
		}
		items, _ := tx.ListItems(store.ItemQuery{Kinds: []protocol.Kind{protocol.KindAlert}, States: []protocol.State{protocol.StateAlertOpen}})
		for _, it := range items {
			if it.Alert.SubjectID == srcID {
				t.Fatalf("source alert still open: %+v", it.Alert)
			}
		}
		return nil
	})

	// 移除 pending 的客户端：提醒解决。
	p := e.p12MustRegister("", protocol.ClientAgent, "newbie")
	if err := e.p12Admin(e.c.Clients.Remove, p.ClientID); err != nil {
		t.Fatal(err)
	}
	if a := e.p12Alert(p.ClientID); a == nil || a.State != protocol.StateResolved {
		t.Fatalf("alert = %+v", a)
	} else if tl := e.lastTL(a.Seq); tl.Type != protocol.TLAlertResolved || tl.Text != "接入记录已移除" {
		t.Fatalf("resolve timeline = %+v", tl)
	}
	// 非 ui 不能移除。
	wantCode(t, e.try(func(tx store.WriteTx) error { return e.c.Clients.Remove(e.ctx, tx, e.agent("beta"), e.ids["gamma"]) }),
		protocol.CodeForbidden)
}

// 拒绝已批准的客户端：效果等同移除，名字保持拒绝状态；移除被拒绝的记录后名字释放。
func TestP12_RejectApprovedKeepsNameRejected(t *testing.T) {
	e := newP3(t)
	seq := e.create(protocol.AssignToPool, "")
	e.claim(seq, "beta")
	if err := e.p12Admin(e.c.Clients.Reject, e.ids["beta"]); err != nil {
		t.Fatal(err)
	}
	if c := e.p12Client(e.ids["beta"]); c.State != protocol.ClientRejected {
		t.Fatalf("state = %s", c.State)
	}
	if it := e.item(seq); it.State != protocol.StatePending || it.HolderClientID != nil {
		t.Fatalf("item = %+v", it)
	}
	_, err := e.p12Register("", protocol.ClientAgent, "beta")
	wantCode(t, err, protocol.CodeClientRejected)
	wantCode(t, e.p12Admin(e.c.Clients.Reject, e.ids["beta"]), protocol.CodeInvalidState)
	wantCode(t, e.p12Admin(e.c.Clients.Approve, e.ids["beta"]), protocol.CodeInvalidState)
	if err := e.p12Admin(e.c.Clients.Remove, e.ids["beta"]); err != nil {
		t.Fatal(err)
	}
	if r := e.p12MustRegister("", protocol.ClientAgent, "beta", p12WithDisplay("Beta 2")); r.State != protocol.ClientPending {
		t.Fatalf("after removing rejected record: %+v", r)
	}

	// 拒绝 pending：提醒以「已拒绝接入」解决。
	p := e.p12MustRegister("", protocol.ClientSource, "spam")
	if err := e.p12Admin(e.c.Clients.Reject, p.ClientID); err != nil {
		t.Fatal(err)
	}
	a := e.p12Alert(p.ClientID)
	if a == nil || a.State != protocol.StateResolved || e.lastTL(a.Seq).Text != "已拒绝接入" {
		t.Fatalf("alert = %+v", a)
	}
}

// 同意命令行来源时建立 src_cli_<client_id>。
func TestP12_ApproveSourceCreatesSource(t *testing.T) {
	e := newP3(t)
	r := e.p12MustRegister("", protocol.ClientSource, "ci", p12WithDisplay("CI 流水线"))
	if err := e.p12Admin(e.c.Clients.Approve, r.ClientID); err != nil {
		t.Fatal(err)
	}
	e.read(func(tx store.ReadTx) error {
		s, err := tx.Source(protocol.SourceIDCLIPrefix + r.ClientID)
		if err != nil || s.Type != protocol.SourceTypeCLI || s.Status != protocol.SourceOK || s.DisplayName != "CI 流水线" || s.Letter != "C" {
			t.Fatalf("source = %+v %v", s, err)
		}
		return nil
	})
	wantCode(t, e.p12Admin(e.c.Clients.Approve, "cli_NOPE"), protocol.CodeNotFound)
}

// approval 通知意图只由 RaiseAlert 在首次产生时登记一次（AM-008 P03-7），P12 不重复登记。
func TestP12_ApprovalIntentNotDuplicated(t *testing.T) {
	e := newP3(t)
	r := e.p12MustRegister("", protocol.ClientAgent, "codex")
	if n := e.p12ApprovalIntents(r.ClientID); n != 1 {
		t.Fatalf("approval intents after register = %d", n)
	}
	e.p12MustRegister(r.Token, protocol.ClientAgent, "codex")
	_, _ = e.p12Register("", protocol.ClientAgent, "codex")
	code, _ := e.p12Reissue(r.ClientID)
	e.p12MustRegister("", protocol.ClientAgent, "codex", p12WithCode(code.Code))
	if err := e.p12Admin(e.c.Clients.Approve, r.ClientID); err != nil {
		t.Fatal(err)
	}
	if n := e.p12ApprovalIntents(r.ClientID); n != 1 {
		t.Fatalf("approval intents = %d, want 1", n)
	}
	total := 0
	for _, i := range e.notes.got {
		if i.Category == protocol.NotifyApproval {
			total++
		}
	}
	if total != 1 {
		t.Fatalf("total approval intents = %d (%v)", total, e.notes.keys())
	}
}

// 被拒绝的客户端：token 作废（鉴权查到 rejected 记录按无效处理），重新注册得到 CLIENT_REJECTED。
func TestP12_RejectedToken(t *testing.T) {
	e := newP3(t)
	r := e.p12MustRegister("", protocol.ClientAgent, "codex")
	if err := e.p12Admin(e.c.Clients.Reject, r.ClientID); err != nil {
		t.Fatal(err)
	}
	if c := e.p12Client(r.ClientID); c.State != protocol.ClientRejected || c.ReissueCodeHash != nil {
		t.Fatalf("client = %+v", c)
	}
	_, err := e.p12Register(r.Token, protocol.ClientAgent, "codex")
	wantCode(t, err, protocol.CodeClientRejected)
	// 被拒绝的 token 去注册别的名字，按新注册处理。
	if o := e.p12MustRegister(r.Token, protocol.ClientAgent, "codex-two", p12WithDisplay("Codex Two")); o.Token == "" {
		t.Fatalf("other = %+v", o)
	}
	// 已拒绝的客户端调用 wait_approval（在途的等待）得到 rejected。
	got, err := e.c.Clients.WaitApproval(e.ctx, Principal{Role: protocol.RolePending, Client: e.p12Client(r.ClientID)},
		&protocol.ClientsWaitApprovalParams{TimeoutS: 0})
	if err != nil || got.State != protocol.ClientRejected {
		t.Fatalf("wait = %+v %v", got, err)
	}
}

// 并发的 WaitApproval 都会被唤醒；OnCommit 不阻塞。
func TestP06_ManyWaiters(t *testing.T) {
	e := newP3(t)
	r := e.p12MustRegister("", protocol.ClientAgent, "codex")
	p := Principal{Role: protocol.RolePending, Client: e.p12Client(r.ClientID)}
	var wg sync.WaitGroup
	states := make(chan protocol.ClientState, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := e.c.Clients.WaitApproval(e.ctx, p, &protocol.ClientsWaitApprovalParams{TimeoutS: 20})
			if err != nil {
				t.Error(err)
				return
			}
			states <- got.State
		}()
	}
	time.Sleep(50 * time.Millisecond)
	if err := e.p12Admin(e.c.Clients.Approve, r.ClientID); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	close(states)
	for s := range states {
		if s != protocol.ClientApproved {
			t.Fatalf("state = %s", s)
		}
	}
	// ctx 取消时返回。
	r2 := e.p12MustRegister("", protocol.ClientAgent, "other")
	ctx, cancel := context.WithCancel(e.ctx)
	time.AfterFunc(50*time.Millisecond, cancel)
	got, err := e.c.Clients.WaitApproval(ctx, Principal{Role: protocol.RolePending, Client: e.p12Client(r2.ClientID)},
		&protocol.ClientsWaitApprovalParams{TimeoutS: 20})
	if err != nil || got.State != protocol.ClientPending {
		t.Fatalf("cancelled wait = %+v %v（应返回当前状态，不报内部错误）", got, err)
	}
}

// 两个相近的名字同时等待同意时，后来者的提醒也带相似提示；超过 TTL 但计时器还没跑的 pending 不能被同意。
func TestP12_SimilarPendingAndOverdueApprove(t *testing.T) {
	e := newP3(t)
	first := e.p12MustRegister("", protocol.ClientAgent, "claude-code", p12WithDisplay("Claude Code"))
	second := e.p12MustRegister("", protocol.ClientAgent, "claude-code2", p12WithDisplay("claude code"))
	if a := e.p12Alert(second.ClientID); a == nil || !strings.Contains(a.Summary, "名字与等待接入的 Claude Code 相似") {
		t.Fatalf("pending similar hint missing: %+v", a)
	}
	if a := e.p12Alert(first.ClientID); a == nil || strings.Contains(a.Summary, "相似") {
		t.Fatalf("first alert = %+v", a)
	}
	e.clk.Advance(24 * time.Hour)
	err := e.p12Admin(e.c.Clients.Approve, first.ClientID)
	wantCode(t, err, protocol.CodeInvalidState)
	if s, _ := p12DetailOf(err, protocol.DetailState).(string); s != string(protocol.ClientExpired) {
		t.Fatalf("state detail = %q", s)
	}
	wantCode(t, e.p12Admin(e.c.Clients.Reject, first.ClientID), protocol.CodeInvalidState)
	_, err = e.p12Reissue(first.ClientID)
	wantCode(t, err, protocol.CodeInvalidState)
}

// 第 5 次尝试（前 4 次错误）用对码仍然有效；第 5 次也错之后，正确的码作废。
func TestP08_ReissueAttemptBoundary(t *testing.T) {
	e := newP3(t)
	r := e.p12MustRegister("", protocol.ClientAgent, "codex")
	code, err := e.p12Reissue(r.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	wrong := "000000"
	if code.Code == wrong {
		wrong = "000001"
	}
	for i := 0; i < ReissueCodeMaxFails-1; i++ {
		_, err := e.p12Register("", protocol.ClientAgent, "codex", p12WithCode(wrong))
		wantCode(t, err, protocol.CodeClientNameTaken)
	}
	if got := e.p12MustRegister("", protocol.ClientAgent, "codex", p12WithCode(code.Code)); got.CredentialGen != 2 {
		t.Fatalf("5th attempt = %+v", got)
	}
	code, _ = e.p12Reissue(r.ClientID)
	for i := 0; i < ReissueCodeMaxFails; i++ {
		_, _ = e.p12Register("", protocol.ClientAgent, "codex", p12WithCode(wrong))
	}
	_, err = e.p12Register("", protocol.ClientAgent, "codex", p12WithCode(code.Code))
	wantCode(t, err, protocol.CodeClientNameTaken)
}

func TestClientsApproveDuplicateDisplay(t *testing.T) {
	e := newP3(t)
	a := e.p12MustRegister("", protocol.ClientAgent, "agent-a", p12WithDisplay("Shared"))
	b := e.p12MustRegister("", protocol.ClientSource, "source-b", p12WithDisplay("SHARED"))
	if err := e.p12Admin(e.c.Clients.Approve, a.ClientID); err != nil {
		t.Fatal(err)
	}
	err := e.p12Admin(e.c.Clients.Approve, b.ClientID)
	wantCode(t, err, protocol.CodeBadRequest)
	if p12DetailOf(err, protocol.DetailField) != "display_name" || e.p12Client(b.ClientID).State != protocol.ClientPending {
		t.Fatalf("second approval: %v", err)
	}
}

func TestClientsConcurrentRegister(t *testing.T) {
	e := newP3(t)
	start := make(chan struct{})
	results := make(chan error, 12)
	for i := 0; i < cap(results); i++ {
		go func() {
			<-start
			_, err := e.p12Register("", protocol.ClientAgent, "shared")
			results <- err
		}()
	}
	close(start)
	created := 0
	for i := 0; i < cap(results); i++ {
		if err := <-results; err == nil {
			created++
		} else {
			wantCode(t, err, protocol.CodeClientNameTaken)
		}
	}
	if created != 1 {
		t.Fatalf("created %d", created)
	}
}

func TestClientsCodeCollision(t *testing.T) {
	old := HashSecret("000001")
	code, err := clientsSixDigitCode(strings.NewReader("\x00\x00\x00\x01\x00\x00\x00\x02"), &old)
	if err != nil || code != "000002" {
		t.Fatalf("code collision was not retried: %v", err)
	}
}

func TestClientsWaitApprovalRotatedToken(t *testing.T) {
	e := newP3(t)
	res := e.p12MustRegister("", protocol.ClientAgent, "waiter")
	p := Principal{Role: protocol.RolePending, Client: e.p12Client(res.ClientID)}
	code, err := e.p12Reissue(res.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.c.Clients.WaitApproval(e.ctx, p, &protocol.ClientsWaitApprovalParams{TimeoutS: 30})
		done <- err
	}()
	e.p12MustRegister("", protocol.ClientAgent, "waiter", p12WithCode(code.Code))
	select {
	case err := <-done:
		wantCode(t, err, protocol.CodeUnauthenticated)
	case <-time.After(5 * time.Second):
		t.Fatal("wait did not end after credential rotation")
	}
	k := e.c.Clients.(*clientsImpl)
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.waiters) != 0 {
		t.Fatal("finished wait is still registered")
	}
}

func TestClientsRejectedNameWithHistoricalTie(t *testing.T) {
	e := newP3(t)
	e.write(func(tx store.WriteTx) error {
		return tx.InsertClient(&store.Client{ID: "cli_ZZZZ", Kind: protocol.ClientAgent, Name: "same", DisplayName: "Same", Letter: "S",
			State: protocol.ClientRemoved, CreatedAt: e.clk.Now(), TokenHash: "old-hash", CredentialGen: 1})
	})
	res := e.p12MustRegister("", protocol.ClientAgent, "same")
	if err := e.p12Admin(e.c.Clients.Reject, res.ClientID); err != nil {
		t.Fatal(err)
	}
	_, err := e.p12Register("", protocol.ClientAgent, "same")
	wantCode(t, err, protocol.CodeClientRejected)
}

func TestClientsIDEntropyFailure(t *testing.T) {
	e := newP3(t)
	e.c.Rand = strings.NewReader(strings.Repeat("x", TokenBytes))
	if _, err := e.p12Register("", protocol.ClientAgent, "entropy"); err == nil {
		t.Fatal("register succeeded without ID entropy")
	}
}
