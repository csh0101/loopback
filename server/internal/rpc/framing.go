package rpc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"unicode/utf8"

	"github.com/csh0101/loopback/server/internal/protocol"
)

// NDJSON 帧（SPEC §6.1）：每行一个 UTF-8 JSON 对象，以 \n 结尾；两个方向的单行都不得超过 rpc.max_line_bytes。

// DefaultMaxLineBytes 是 rpc.max_line_bytes 的默认值（SPEC §6.1、§14.1）。
const DefaultMaxLineBytes = 1 << 20

// MaxRequestIDBytes 是请求信封 id 的长度上限（SPEC §6.2）。回复会原样带回 id，过长的 id 会让回复本身超限。
const MaxRequestIDBytes = 128

// ErrFrameTooLarge 表示一行超过上限（SPEC §6.1：服务返回 PAYLOAD_TOO_LARGE 并断开；服务端 MUST NOT 发出超限的行）。
var ErrFrameTooLarge = errors.New("rpc: frame exceeds rpc.max_line_bytes")

// frameReader 按行读取，单行（不含结尾的 \n）超过 max 字节时返回 ErrFrameTooLarge，且不再缓存剩余部分。
type frameReader struct {
	r   *bufio.Reader
	max int
}

func newFrameReader(r io.Reader, max int) *frameReader {
	size := 64 << 10
	if max+1 < size {
		size = max + 1
	}
	return &frameReader{r: bufio.NewReaderSize(r, size), max: max}
}

// next 返回下一行（不含 \n）。连接在行中途结束时返回 io.ErrUnexpectedEOF。
func (f *frameReader) next() ([]byte, error) {
	var line []byte
	for {
		if _, err := f.r.Peek(1); err != nil {
			if errors.Is(err, io.EOF) && len(line) > 0 {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
		chunk, _ := f.r.Peek(f.r.Buffered())
		end := bytes.IndexByte(chunk, '\n')
		if end >= 0 {
			chunk = chunk[:end]
		}
		if len(chunk) > f.max-len(line) {
			return nil, ErrFrameTooLarge
		}
		line = append(line, chunk...)
		if end >= 0 {
			_, _ = f.r.Discard(end + 1)
			return line, nil
		}
		_, _ = f.r.Discard(len(chunk))
	}
}

// encodeFrame 把 v 编码为一行（含结尾的 \n）。编码结果（不含 \n）超过 max 时返回 ErrFrameTooLarge（SPEC §6.1）。
func encodeFrame(v any, max int) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(b) > max {
		return nil, ErrFrameTooLarge
	}
	return append(b, '\n'), nil
}

// envelope 是解析后的请求信封（SPEC §6.2）。
type envelope struct {
	ID     string
	Method protocol.Method
	Info   *protocol.MethodInfo
	Token  string
	Params json.RawMessage
}

// parseEnvelope 做 §5.10 第 1 级里 PAYLOAD_TOO_LARGE 之后的检查：
// BAD_REQUEST（不是 UTF-8、JSON 不合法、信封字段类型不对）→ UNSUPPORTED_VERSION → METHOD_NOT_FOUND。
// 返回的 envelope.ID 在能解析出来时总会填写，供错误回复使用。未知字段一律忽略（§6.2）。
func parseEnvelope(line []byte) (envelope, *protocol.Error) {
	var env envelope
	if !utf8.Valid(line) {
		return env, protocol.NewError(protocol.CodeBadRequest, "请求不是合法的 UTF-8")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(line, &fields); err != nil || fields == nil {
		return env, protocol.NewError(protocol.CodeBadRequest, "JSON 不合法")
	}
	str := func(key string, required bool) (string, *protocol.Error) {
		raw, ok := fields[key]
		if !ok || string(raw) == "null" {
			if required {
				return "", protocol.BadRequest(key, "信封缺少 "+key)
			}
			return "", nil
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", protocol.BadRequest(key, "信封字段 "+key+" 应为字符串")
		}
		return s, nil
	}
	// id 尽量先取出来，后面的错误也能带上它。
	if id, err := str("id", false); err == nil {
		env.ID = id
	}
	if _, perr := str("id", true); perr != nil {
		return env, perr
	}
	if len(env.ID) > MaxRequestIDBytes {
		id := env.ID
		env.ID = ""
		return env, protocol.BadRequest("id", fmt.Sprintf("信封字段 id 过长（%d 字节，上限 %d）", len(id), MaxRequestIDBytes))
	}
	vRaw, ok := fields["v"]
	if !ok {
		return env, protocol.BadRequest("v", "信封缺少 v")
	}
	v, err := strconv.ParseInt(string(vRaw), 10, 64)
	if err != nil {
		return env, protocol.BadRequest("v", "信封字段 v 应为整数")
	}
	method, perr := str("method", true)
	if perr != nil {
		return env, perr
	}
	if env.Token, perr = str("token", false); perr != nil {
		return env, perr
	}
	if v != protocol.Version {
		return env, protocol.NewError(protocol.CodeUnsupportedVersion, "")
	}
	env.Method = protocol.Method(method)
	env.Info = protocol.LookupMethod(env.Method)
	if env.Info == nil {
		return env, protocol.NewError(protocol.CodeMethodNotFound, "")
	}
	if raw, ok := fields["params"]; ok && string(raw) != "null" {
		env.Params = raw
	}
	return env, nil
}
