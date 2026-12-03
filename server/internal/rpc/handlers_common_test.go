package rpc

import (
	"context"
	"encoding/json"
	"strings"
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

func TestAM005_HelloNullInstance(t *testing.T) {
	ctx := context.Background()
	res, err := handleHello(ctx, &Env{Server: &Options{}}, &protocol.HelloParams{})
	if err != nil || res.InstanceID != nil {
		t.Fatalf("empty instance must be null: %+v, %v", res, err)
	}
	raw, err := json.Marshal(res)
	if err != nil || !strings.Contains(string(raw), `"instance_id":null`) {
		t.Fatalf("wire must carry null instance_id: %s, %v", raw, err)
	}
	res, err = handleHello(ctx, &Env{Server: &Options{InstanceID: "inst_1"}}, &protocol.HelloParams{})
	if err != nil || res.InstanceID == nil || *res.InstanceID != "inst_1" {
		t.Fatalf("instance id lost: %+v, %v", res, err)
	}
}
