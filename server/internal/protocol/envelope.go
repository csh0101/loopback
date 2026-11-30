package protocol

import "encoding/json"

// Version 是当前协议版本（SPEC §6.9）。
const Version = 1

// ProtocolMin、ProtocolMax 是服务端支持的协议版本范围（SPEC §6.5.5 hello、§6.9）。
const (
	ProtocolMin = 1
	ProtocolMax = 1
)

// Request 是请求信封（SPEC §6.2）。Params 按方法解析（见 Methods）。缺省 params 视为 {}。
type Request struct {
	V      int             `json:"v"`
	ID     string          `json:"id"`
	Method Method          `json:"method"`
	Token  string          `json:"token,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Response 是成功或失败信封（SPEC §6.2）。OK=true 时带 Result，否则带 Error。
type Response struct {
	V      int             `json:"v"`
	ID     string          `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// Event 是事件信封（SPEC §6.2、§6.6）。Data 按 Event 名解析（见 EventData）。
type Event struct {
	V     int             `json:"v"`
	Event EventName       `json:"event"`
	Seq   int64           `json:"seq"`
	Data  json.RawMessage `json:"data"`
}

// OKResponse 构造成功信封（SPEC §6.2）。
func OKResponse(id string, result any) (Response, error) {
	b, err := json.Marshal(result)
	if err != nil {
		return Response{}, err
	}
	return Response{V: Version, ID: id, OK: true, Result: b}, nil
}

// ErrorResponse 构造失败信封（SPEC §6.2）。
func ErrorResponse(id string, e *Error) Response {
	return Response{V: Version, ID: id, OK: false, Error: e}
}

// NewEvent 构造事件信封（SPEC §6.2、§6.6）。
func NewEvent(name EventName, seq int64, data any) (Event, error) {
	b, err := json.Marshal(data)
	if err != nil {
		return Event{}, err
	}
	return Event{V: Version, Event: name, Seq: seq, Data: b}, nil
}
