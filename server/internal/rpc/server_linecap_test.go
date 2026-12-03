package rpc

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
)

// TestI1_OutboundLineCap：rpc.max_line_bytes 大于 1 MiB 时只放宽接收；服务端发出的行仍不超过 1 MiB，
// 超出时改为 INTERNAL「响应过大」（SPEC §6.1、AM-006 P06-4）。
func TestI1_OutboundLineCap(t *testing.T) {
	const limit = 4 << 20
	size := 0
	reg := NewRegistry()
	RegisterCommon(reg)
	RegisterCall(reg, protocol.MethodLogTail, func(context.Context, *Env, *protocol.LogTailParams) (*protocol.LogTailResult, error) {
		return &protocol.LogTailResult{Lines: protocol.List[protocol.LogLine]{{Text: strings.Repeat("x", size)}}}, nil
	})
	h := newHarness(t, harnessOpt{reg: reg, cfg: func(c *config.Static) { c.RPCMaxLineBytes = limit }})
	c := h.dial()

	// 接收上限仍是 rpc.max_line_bytes：2 MiB 的请求行（空白填充）照常处理。
	req := `{"v":1,"id":"a","method":"hello","params":` + helloParams + `}`
	c.send(req + strings.Repeat(" ", 2<<20))
	if r := c.readResp(); !r.OK {
		t.Fatalf("2 MiB request rejected: %+v", r.Error)
	}

	call := func(id string, n int) []byte {
		t.Helper()
		size = n
		c.send(`{"v":1,"id":"` + id + `","method":"log.tail","token":"` + uiToken + `","params":{}}`)
		line := c.readLine()
		if len(line)-1 > DefaultMaxLineBytes {
			t.Fatalf("%s: server sent %d bytes > 1 MiB", id, len(line)-1)
		}
		return line
	}
	// 低于 1 MiB 的结果正常发出。
	var ok protocol.Response
	if line := call("small", 900<<10); json.Unmarshal(line, &ok) != nil || !ok.OK || ok.ID != "small" {
		t.Fatalf("small result: %.200s", line)
	}
	// 超过 1 MiB（但低于 rpc.max_line_bytes）的结果改为 INTERNAL。
	var big protocol.Response
	if line := call("big", 1500<<10); json.Unmarshal(line, &big) != nil || big.OK || big.Error.Code != protocol.CodeInternal || big.ID != "big" {
		t.Fatalf("oversized result: %.200s", line)
	}
}
