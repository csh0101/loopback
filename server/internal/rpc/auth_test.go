package rpc

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
)

// ---- P-13 UI 身份双重校验 ----

func TestP13_UIIdentityNeedsTokenAndBundle(t *testing.T) {
	reg := NewRegistry()
	RegisterCommon(reg)
	info := protocol.LookupMethod(protocol.MethodSettingsGet)
	reg.Register(info.Name, Handler{Call: func(_ context.Context, env *Env, _ any) (any, error) {
		if env.Principal.Role != protocol.RoleUI {
			t.Errorf("settings.get reached with role %v", env.Principal.Role)
		}
		return info.NewResult(), nil
	}})
	h := newHarness(t, harnessOpt{reg: reg})

	// token 正确、对端是 dev.loopback.app：UI。
	if r := h.dial().call(uiToken, protocol.MethodSettingsGet, `{}`); !r.OK {
		t.Fatalf("real app: %+v", r.Error)
	}
	cases := []struct {
		name, bundle, token string
	}{
		{"token ok, other bundle", "com.example.fake", uiToken},
		{"token ok, not in .app", "", uiToken},
		{"token ok, bundle id prefix", "dev.loopback.app.helper", uiToken},
		{"wrong token, real app", config.UIBundleIDDefault, uiToken + "x"},
		{"token prefix, real app", config.UIBundleIDDefault, uiToken[:len(uiToken)-1]},
	}
	for i, tc := range cases {
		h.peers.set(int32(5000+i), tc.bundle)
		c := h.dial()
		// 受限方法：按匿名处理 → UNAUTHENTICATED。
		mustCode(t, c.call(tc.token, protocol.MethodSettingsGet, `{}`), protocol.CodeUnauthenticated)
		// 匿名可用的方法照常可用，且得到匿名结果。
		r := c.call(tc.token, protocol.MethodStatus, nil)
		var st protocol.StatusResult
		if err := protocol.DecodeWire(r.Result, &st); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if st.Counts != nil || st.Socket != nil {
			t.Errorf("%s: status leaked authenticated fields: %s", tc.name, r.Result)
		}
	}
	h.peers.set(appPID, config.UIBundleIDDefault)
	existing := h.dial()
	if !existing.call(uiToken, protocol.MethodSettingsGet, `{}`).OK {
		t.Fatal("initial UI identity")
	}
	h.peers.set(appPID, "")
	mustCode(t, existing.call(uiToken, protocol.MethodSettingsGet, `{}`), protocol.CodeUnauthenticated)
	// 配置的 ui.bundle_id 生效。
	h2 := newHarness(t, harnessOpt{reg: reg, cfg: func(c *config.Static) { c.UIBundleID = "dev.loopback.app.beta" }})
	h2.peers.set(appPID, config.UIBundleIDDefault)
	mustCode(t, h2.dial().call(uiToken, protocol.MethodSettingsGet, `{}`), protocol.CodeUnauthenticated)
	h2.peers.set(appPID+1, "dev.loopback.app.beta")
	if r := h2.dial().call(uiToken, protocol.MethodSettingsGet, `{}`); !r.OK {
		t.Fatalf("custom bundle id: %+v", r.Error)
	}
}

// ---- AM-002 P00-09：无效 token ----

func TestAM002_InvalidTokenHandling(t *testing.T) {
	reg := NewRegistry()
	RegisterCommon(reg)
	var seen []protocol.Role
	var seenToken []string
	RegisterCall(reg, protocol.MethodClientsRegister, func(_ context.Context, env *Env, _ *protocol.ClientsRegisterParams) (*protocol.ClientsRegisterResult, error) {
		seen = append(seen, env.Principal.Role)
		seenToken = append(seenToken, env.Token)
		return &protocol.ClientsRegisterResult{ClientID: "cli_x", State: protocol.ClientPending, CredentialGen: 1}, nil
	})
	h := newHarness(t, harnessOpt{reg: reg})
	c := h.dial()
	for _, tok := range []string{"garbage", removedToken, rejectToken} {
		// hello、status：按匿名处理。
		if r := c.call(tok, protocol.MethodHello, helloParams); !r.OK {
			t.Errorf("hello with %q: %+v", tok[:5], r.Error)
		}
		if r := c.call(tok, protocol.MethodStatus, nil); !r.OK || strings.Contains(string(r.Result), "counts") {
			t.Errorf("status with %q: %+v %s", tok[:5], r.Error, r.Result)
		}
		// clients.register：交给注册逻辑按“token 不匹配”处理（匿名身份，保留原 token 供比对）。
		if r := c.call(tok, protocol.MethodClientsRegister, `{"kind":"agent","name":"x"}`); !r.OK {
			t.Errorf("register with %q: %+v", tok[:5], r.Error)
		}
	}
	for i, role := range seen {
		if role != protocol.RoleAnonymous || seenToken[i] == "" {
			t.Errorf("register #%d saw role %v token %q", i, role, seenToken[i])
		}
	}
	// 其他方法：UNAUTHENTICATED（被拒绝的客户端也按 token 作废处理，§16 F20）。
	mustCode(t, c.call("garbage", protocol.MethodTasksList, `{}`), protocol.CodeUnauthenticated)
	mustCode(t, c.call(removedToken, protocol.MethodTasksList, `{}`), protocol.CodeUnauthenticated)
	mustCode(t, c.call(rejectToken, protocol.MethodTasksList, `{}`), protocol.CodeUnauthenticated)
	mustCode(t, c.call("garbage", protocol.MethodClientsWaitApproval, `{}`), protocol.CodeUnauthenticated)
}

// ---- CR-1 常量时间比较 ----

// TestCR1_ConstantTimeCompare 静态检查 auth.go：token、哈希的比较都经 core.SecretEqual（subtle.ConstantTimeCompare），
// 没有对它们使用 == / != 或 strings 比较；并核对 core.SecretEqual 的实现。
func TestCR1_ConstantTimeCompare(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "auth.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	secretish := func(e ast.Expr) bool {
		var name string
		switch x := e.(type) {
		case *ast.Ident:
			name = x.Name
		case *ast.SelectorExpr:
			name = x.Sel.Name
		case *ast.CallExpr:
			if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
				name = sel.Sel.Name
			}
		}
		n := strings.ToLower(name)
		return n == "ui" || strings.Contains(n, "token") || strings.Contains(n, "hash") || strings.Contains(n, "secret") ||
			strings.Contains(n, "lease")
	}
	equalCalls := 0
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.BinaryExpr:
			if (x.Op == token.EQL || x.Op == token.NEQ) && (secretish(x.X) || secretish(x.Y)) {
				// 与空串、nil 比较（是否带 token、是否配置了读取函数）不是秘密比较。
				if lit, ok := x.Y.(*ast.BasicLit); ok && lit.Value == `""` {
					return true
				}
				if id, ok := x.Y.(*ast.Ident); ok && id.Name == "nil" {
					return true
				}
				t.Errorf("%s: non-constant-time comparison of a secret", fset.Position(x.Pos()))
			}
		case *ast.CallExpr:
			if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
				if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "strings" &&
					(sel.Sel.Name == "EqualFold" || sel.Sel.Name == "Compare") {
					t.Errorf("%s: strings.%s on a secret", fset.Position(x.Pos()), sel.Sel.Name)
				}
				if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "core" && sel.Sel.Name == "SecretEqual" {
					equalCalls++
				}
			}
		}
		return true
	})
	if equalCalls < 2 {
		t.Fatalf("auth.go: expected UI token and client token hash to use core.SecretEqual, found %d", equalCalls)
	}
	// core.SecretEqual 的函数体必须调用 subtle.ConstantTimeCompare。
	cf, err := parser.ParseFile(fset, "../core/api.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range cf.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != "SecretEqual" || fd.Recv != nil {
			continue
		}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "ConstantTimeCompare" {
					if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "subtle" {
						found = true
					}
				}
			}
			return true
		})
	}
	if !found {
		t.Fatalf("core.SecretEqual does not call subtle.ConstantTimeCompare")
	}
	// 行为：只差一个字节、前缀、空串都不相等。
	for _, pair := range [][2]string{{"abc", "abd"}, {"abc", "ab"}, {"abc", ""}} {
		if core.SecretEqual(pair[0], pair[1]) {
			t.Errorf("SecretEqual(%q, %q) = true", pair[0], pair[1])
		}
	}
	if !core.SecretEqual("abc", "abc") {
		t.Errorf("SecretEqual equal strings")
	}
}
