package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
)

// wire 是 NDJSON 连接的底层：Unix socket，或经 UI 中继进程的一对管道（I2）。
type i2Wire interface {
	io.ReadWriteCloser
	SetDeadline(time.Time) error
}

// conn 是测试用的 NDJSON 客户端：每个请求一行，按顺序读回一行（§6.1、§6.2）。
type conn struct {
	t   *testing.T
	c   i2Wire
	r   *bufio.Reader
	seq int
	// token 是 call 未显式给出 token 时使用的身份（I2 的 UI 连接预先设为 ui.token）。
	token string
}

func dial(t *testing.T, path string) *conn {
	t.Helper()
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return &conn{t: t, c: c, r: bufio.NewReader(c)}
}

// raw 写一行并读回一行响应。
func (c *conn) raw(line []byte) protocol.Response {
	c.t.Helper()
	_ = c.c.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := c.c.Write(append(line, '\n')); err != nil {
		c.t.Fatalf("write: %v", err)
	}
	out, err := c.r.ReadBytes('\n')
	if err != nil {
		c.t.Fatalf("read: %v", err)
	}
	var resp protocol.Response
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&resp); err != nil {
		c.t.Fatalf("bad envelope %s: %v", out, err)
	}
	if resp.V != protocol.Version {
		c.t.Fatalf("envelope v=%d", resp.V)
	}
	return resp
}

// request 构造一行请求。
func (c *conn) request(token string, method protocol.Method, params any) (string, []byte) {
	c.t.Helper()
	c.seq++
	id := fmt.Sprintf("t-%d", c.seq)
	b, err := json.Marshal(protocol.Request{V: protocol.Version, ID: id, Method: method, Token: token, Params: mustJSON(c.t, params)})
	if err != nil {
		c.t.Fatal(err)
	}
	return id, b
}

// call 发请求；成功时把 result 严格解析进 out（方法的冻结结果类型），失败时返回 *protocol.Error。
func (c *conn) call(token string, method protocol.Method, params any, out any) *protocol.Error {
	c.t.Helper()
	if token == "" {
		token = c.token
	}
	id, b := c.request(token, method, params)
	resp := c.raw(b)
	if resp.ID != id {
		c.t.Fatalf("%s: response id %q, want %q", method, resp.ID, id)
	}
	if !resp.OK {
		if resp.Error == nil || resp.Error.Retryable != resp.Error.Code.Retryable() {
			c.t.Fatalf("%s: malformed error %+v", method, resp.Error)
		}
		return resp.Error
	}
	info := protocol.LookupMethod(method)
	typed := info.NewResult()
	if err := protocol.DecodeWire(resp.Result, typed); err != nil {
		c.t.Fatalf("%s: result does not match frozen type: %v (%s)", method, err, resp.Result)
	}
	if out != nil {
		if reflect.TypeOf(out) != reflect.TypeOf(typed) {
			c.t.Fatalf("%s: out is %T, frozen result type is %T", method, out, typed)
		}
		reflect.ValueOf(out).Elem().Set(reflect.ValueOf(typed).Elem())
	}
	return nil
}

func (c *conn) mustOK(token string, method protocol.Method, params any, out any) {
	c.t.Helper()
	if e := c.call(token, method, params, out); e != nil {
		c.t.Fatalf("%s: unexpected error %s: %s %v", method, e.Code, e.Message, e.Details)
	}
}

func (c *conn) mustErr(token string, method protocol.Method, params any, code protocol.ErrorCode) *protocol.Error {
	c.t.Helper()
	e := c.call(token, method, params, nil)
	if e == nil || e.Code != code {
		c.t.Fatalf("%s: want %s, got %+v", method, code, e)
	}
	return e
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
