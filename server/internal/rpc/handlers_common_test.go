package rpc

import (
	"encoding/json"
	"testing"

	"github.com/csh0101/loopback/server/internal/protocol"
)

// status 的匿名与已认证两种结果（SPEC §6.5.5、§15）。
func TestStatus_AnonymousAndAuthenticated(t *testing.T) {
	h := newHarness(t, harnessOpt{})
	c := h.dial()

	anon := c.call("", protocol.MethodStatus, nil)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(anon.Result, &fields); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"accepting", "socket", "data_dir", "counts", "agents", "sources"} {
		if _, ok := fields[k]; ok {
			t.Errorf("anonymous status has %q: %s", k, anon.Result)
		}
	}
	var st protocol.StatusResult
	if err := protocol.DecodeWire(anon.Result, &st); err != nil {
		t.Fatal(err)
	}
	if !st.Healthy || st.Mode != protocol.ModeNormal || st.DegradedReason != nil || st.ServerVersion != "0.1.0-test" || st.UptimeS < 5 {
		t.Fatalf("anonymous status: %s", anon.Result)
	}
	if string(fields["degraded_reason"]) != "null" {
		t.Fatalf("degraded_reason should be null: %s", anon.Result)
	}

	// pending 也只拿到匿名结果（§6.5.5 只列出 agent、source、ui）。
	var pend map[string]json.RawMessage
	if r := c.call(pendingToken, protocol.MethodStatus, nil); json.Unmarshal(r.Result, &pend) != nil || pend["counts"] != nil || pend["socket"] != nil {
		t.Fatalf("pending status: %s", r.Result)
	}

	// 已认证身份：另含 accepting、socket、data_dir、counts、agents、sources。agent 每次请求都 touch presence，因此在线。
	for _, tok := range []string{agentToken, sourceToken, uiToken} {
		r := c.call(tok, protocol.MethodStatus, nil)
		var full protocol.StatusResult
		if err := protocol.DecodeWire(r.Result, &full); err != nil {
			t.Fatal(err)
		}
		if full.Accepting == nil || !*full.Accepting || full.Socket == nil || *full.Socket != h.sock ||
			full.DataDir == nil || *full.DataDir != h.opts.Config.Paths.DataDir || full.Counts == nil ||
			*full.Counts != (protocol.Counts{Need: 1, Pending: 2, Running: 3, Later: 4}) {
			t.Fatalf("authenticated status: %s", r.Result)
		}
		if full.Agents == nil || len(*full.Agents) != 1 || (*full.Agents)[0].Name != "codex" || !(*full.Agents)[0].Online {
			t.Fatalf("agents: %s", r.Result)
		}
		if full.Sources == nil || len(*full.Sources) != 1 || (*full.Sources)[0].ID != "src_manual" {
			t.Fatalf("sources (removed must be hidden): %s", r.Result)
		}
	}
	if !h.presence.Online("cli_codex") || !h.presence.Online("cli_ci") {
		t.Fatalf("presence not touched")
	}

	// service.accepting=false 体现在 hello 与 status。
	h.store.mu.Lock()
	h.store.settings[protocol.SettingServiceAccepting] = false
	h.store.mu.Unlock()
	var hello protocol.HelloResult
	if err := protocol.DecodeWire(c.call("", protocol.MethodHello, helloParams).Result, &hello); err != nil {
		t.Fatal(err)
	}
	if hello.Service.Accepting {
		t.Fatalf("hello accepting should be false")
	}
}

func TestHelloWire_NullInstance(t *testing.T) {
	got := helloWire(json.RawMessage(`{"server_version":"1","instance_id":"","protocol":{"min":1,"max":1}}`))
	var m map[string]json.RawMessage
	if err := json.Unmarshal(got, &m); err != nil || string(m["instance_id"]) != "null" || string(m["server_version"]) != `"1"` {
		t.Fatalf("helloWire: %s", got)
	}
	in := json.RawMessage(`{"instance_id":"inst_1"}`)
	if string(helloWire(in)) != string(in) {
		t.Fatalf("helloWire changed a real instance id")
	}
}
