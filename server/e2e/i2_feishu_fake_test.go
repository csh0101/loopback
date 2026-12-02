package e2e

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
)

// i2FakeFeishu 是端到端测试用的本地假飞书：tenant token、机器人信息、企业信息、长连接端点与 WebSocket、历史消息、群名、
// 用户名、回复接口。真实 loopbackd 经 LOOPBACK_FEISHU_BASE_URL（只在同时设置 LOOPBACK_DIAG_DIR 时生效）指向它，
// 整条适配器路径（鉴权、长连接、补齐、实时事件、配对、回复）都在本机走通，不连接真实飞书。
// WebSocket 握手按 RFC 6455 手写，避免把 gorilla/websocket 变成直接依赖。
type i2FakeFeishu struct {
	t        *testing.T
	srv      *httptest.Server
	AppID    string
	Secret   string
	Token    string
	BotName  string
	ChatName string
	UserName string

	// frame 是每次长连接建立后推给 SDK 的 im.message.receive_v1 帧（同一条消息重复推送，验证去重）。
	eventID   string
	chatID    string
	eventText string
	frame     []byte

	// denyHistory 置位后历史接口返回 230027「access denied for this bot operation」（AM-038：
	// 应用没有「获取群组中所有消息」权限时的真实应答），用于验证补齐被拒不断开长连接。
	denyHistory atomic.Bool

	mu            sync.Mutex
	replies       []i2FakeReply
	sockets       int
	badRequests   []string
	tokenRequests int
	historyCalls  int
}

// i2FakeReply 是假飞书收到的一次回复请求。
type i2FakeReply struct {
	UUID        string
	MessageID   string
	ContentType string
	Content     string
	InThread    bool
}

// EnvFeishuBaseURL 与 cmd/loopbackd 的常量同名；e2e 不能导入 main 包，这里写字面值。
const EnvFeishuBaseURL = "LOOPBACK_FEISHU_BASE_URL"

func i2StartFakeFeishu(t *testing.T) *i2FakeFeishu {
	t.Helper()
	f := &i2FakeFeishu{t: t, AppID: "cli_i2_fake", Secret: "i2-fake-app-secret-never-persist-" + strconv.FormatInt(time.Now().UnixNano(), 10),
		Token: "t-i2-fake-tenant-token", BotName: "LoopbackI2", ChatName: "I2 群", UserName: "飞书同事",
		eventID: "om_i2_feishu_event", chatID: "oc_i2_group", eventText: "紧急 I2FEISHUEVENT 请验收"}
	frame, err := i2FeishuEventFrame(f.eventID, f.chatID, f.eventText, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	f.frame = frame
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

// URL 返回假飞书的 OpenAPI 根地址。
func (f *i2FakeFeishu) URL() string { return f.srv.URL }

// serve 处理适配器会调用的全部接口。
func (f *i2FakeFeishu) serve(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/open-apis/auth/v3/tenant_access_token/internal":
		var req struct {
			AppID     string `json:"app_id"`
			AppSecret string `json:"app_secret"`
		}
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil || req.AppID != f.AppID || req.AppSecret != f.Secret {
			f.bad("tenant_access_token: app_id/app_secret 不匹配")
			fmt.Fprint(w, `{"code":10014,"msg":"app secret invalid"}`)
			return
		}
		f.mu.Lock()
		f.tokenRequests++
		f.mu.Unlock()
		fmt.Fprint(w, `{"code":0,"tenant_access_token":"`+f.Token+`","expire":7200}`)
	case "/open-apis/bot/v3/info":
		if !f.authorized(w, r) {
			return
		}
		fmt.Fprintf(w, `{"code":0,"bot":{"app_name":%q,"open_id":"ou_i2_bot"}}`, f.BotName)
	case "/open-apis/tenant/v2/tenant/query":
		// AM-037：卡片的「所属企业」来自这里（真实应用需要 tenant:tenant:readonly）。
		if !f.authorized(w, r) {
			return
		}
		fmt.Fprint(w, `{"code":0,"tenant":{"name":"I2 企业","display_id":"i2"}}`)
	case larkws.GenEndpointUri:
		var req larkws.BootstrapRequest
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil || req.AppID != f.AppID || req.AppSecret != f.Secret {
			f.bad("ws endpoint: app_id/app_secret 不匹配")
			fmt.Fprint(w, `{"code":403,"msg":"forbidden"}`)
			return
		}
		_ = json.NewEncoder(w).Encode(larkws.EndpointResp{Data: &larkws.Endpoint{
			Url: "ws://" + r.Host + "/socket?device_id=i2&service_id=1", ClientConfig: &larkws.ClientConfig{PingInterval: 30}}})
	case "/socket":
		f.socket(w, r)
	case "/open-apis/im/v1/messages":
		if !f.authorized(w, r) {
			return
		}
		q := r.URL.Query()
		if q.Get("container_id_type") != "chat" && q.Get("container_id_type") != "thread" {
			f.bad("history: container_id_type=%q", q.Get("container_id_type"))
		}
		f.mu.Lock()
		f.historyCalls++
		f.mu.Unlock()
		if f.denyHistory.Load() {
			// 官方文档里 230027（Lack of necessary permissions）的 HTTP 状态码是 400，应答体带 code。
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"code":230027,"msg":"access denied for this bot operation"}`)
			return
		}
		fmt.Fprint(w, `{"code":0,"data":{"items":[],"has_more":false}}`)
	case "/open-apis/im/v1/chats/" + f.chatID:
		if !f.authorized(w, r) {
			return
		}
		fmt.Fprintf(w, `{"code":0,"data":{"name":%q}}`, f.ChatName)
	case "/open-apis/contact/v3/users/ou_i2_user":
		if !f.authorized(w, r) {
			return
		}
		fmt.Fprintf(w, `{"code":0,"data":{"user":{"name":%q}}}`, f.UserName)
	case "/open-apis/im/v1/messages/" + f.eventID + "/reply":
		f.reply(w, r)
	default:
		f.bad("unexpected %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected", http.StatusNotFound)
	}
}

func (f *i2FakeFeishu) authorized(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Authorization") != "Bearer "+f.Token {
		f.bad("%s: 缺少或错误的 Bearer token", r.URL.Path)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

func (f *i2FakeFeishu) reply(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(w, r) {
		return
	}
	var req struct {
		MsgType  string `json:"msg_type"`
		Content  string `json:"content"`
		UUID     string `json:"uuid"`
		InThread bool   `json:"reply_in_thread"`
	}
	if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil || req.UUID == "" {
		f.bad("reply: 请求不合法")
		http.Error(w, "bad reply", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.replies = append(f.replies, i2FakeReply{UUID: req.UUID, MessageID: strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/open-apis/im/v1/messages/"), "/reply"),
		ContentType: req.MsgType, Content: req.Content, InThread: req.InThread})
	n := len(f.replies)
	f.mu.Unlock()
	// 幂等：同一个 uuid 在飞书侧只会产生一条消息；这里按已收到的次数给出同一个 message_id。
	fmt.Fprintf(w, `{"code":0,"data":{"message_id":"om_i2_sent_%d"}}`, n)
}

// socket 完成 WebSocket 握手，推一帧事件，然后回 pong 并丢弃其余帧直到对端关闭。
func (f *i2FakeFeishu) socket(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		f.bad("socket: 不是 WebSocket 升级请求")
		http.Error(w, "expected websocket", http.StatusBadRequest)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		f.bad("socket: 无法劫持连接")
		http.Error(w, "hijack", http.StatusInternalServerError)
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		f.t.Errorf("hijack: %v", err)
		return
	}
	defer conn.Close()
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	if _, err = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", accept); err != nil {
		f.t.Errorf("handshake write: %v", err)
		return
	}
	if err = rw.Flush(); err != nil {
		f.t.Errorf("handshake flush: %v", err)
		return
	}
	f.mu.Lock()
	f.sockets++
	f.mu.Unlock()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Minute))
	if err = i2WSWrite(conn, 0x2, f.frame); err != nil {
		f.t.Errorf("event frame: %v", err)
		return
	}
	for {
		opcode, payload, err := i2WSRead(conn)
		if err != nil {
			if err != io.EOF && !errors.Is(err, net.ErrClosed) {
				f.t.Logf("socket read: %v", err)
			}
			return
		}
		switch opcode {
		case 0x8: // close
			_ = i2WSWrite(conn, 0x8, payload)
			return
		case 0x9: // ping → pong
			if err = i2WSWrite(conn, 0xA, payload); err != nil {
				return
			}
		}
	}
}

func (f *i2FakeFeishu) bad(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.badRequests = append(f.badRequests, fmt.Sprintf(format, args...))
}

// Problems 返回假飞书收到的不合规请求；为空说明适配器的每次调用都带了正确的凭据与参数。
func (f *i2FakeFeishu) Problems() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.badRequests...)
}

func (f *i2FakeFeishu) Replies() []i2FakeReply {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]i2FakeReply(nil), f.replies...)
}

func (f *i2FakeFeishu) Counts() (sockets, tokenRequests, historyCalls int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sockets, f.tokenRequests, f.historyCalls
}

// i2WSWrite 写一个不分片、不掩码的服务器帧。
func i2WSWrite(conn net.Conn, opcode byte, payload []byte) error {
	header := []byte{0x80 | opcode}
	n := len(payload)
	switch {
	case n < 126:
		header = append(header, byte(n))
	case n < 1<<16:
		header = append(header, 126, byte(n>>8), byte(n))
	default:
		header = append(header, 127)
		header = binary.BigEndian.AppendUint64(header, uint64(n))
	}
	_, err := conn.Write(append(header, payload...))
	return err
}

// i2WSRead 读一个带掩码的客户端帧（SDK 的帧都很小，不处理分片）。
func i2WSRead(conn net.Conn) (opcode byte, payload []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(conn, h[:]); err != nil {
		return 0, nil, err
	}
	opcode, masked, n := h[0]&0x0f, h[1]&0x80 != 0, uint64(h[1]&0x7f)
	var ext [8]byte
	switch n {
	case 126:
		if _, err = io.ReadFull(conn, ext[:2]); err != nil {
			return 0, nil, err
		}
		n = uint64(binary.BigEndian.Uint16(ext[:2]))
	case 127:
		if _, err = io.ReadFull(conn, ext[:]); err != nil {
			return 0, nil, err
		}
		n = binary.BigEndian.Uint64(ext[:])
	}
	if n > 1<<20 {
		return 0, nil, fmt.Errorf("frame too large: %d", n)
	}
	var mask [4]byte
	if masked {
		if _, err = io.ReadFull(conn, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(conn, payload); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return opcode, payload, nil
}

// i2FeishuEventFrame 编码一条 im.message.receive_v1 事件（群消息、用户发送、命中关键词）为 SDK 的数据帧。
func i2FeishuEventFrame(eventID, chatID, text string, at time.Time) ([]byte, error) {
	content, _ := json.Marshal(map[string]string{"text": text})
	event, _ := json.Marshal(map[string]any{
		"schema": "2.0",
		"header": map[string]string{"event_id": eventID, "event_type": "im.message.receive_v1", "create_time": strconv.FormatInt(at.UnixMilli(), 10),
			"app_id": "cli_i2_fake", "tenant_key": "i2_tenant"},
		"event": map[string]any{
			"sender":  map[string]any{"sender_type": "user", "sender_id": map[string]string{"open_id": "ou_i2_user"}},
			"message": map[string]string{"message_id": eventID, "chat_id": chatID, "chat_type": "group", "message_type": "text", "create_time": strconv.FormatInt(at.UnixMilli(), 10), "content": string(content)},
		},
	})
	frame := larkws.Frame{Method: int32(larkws.FrameTypeData), Service: 1, Headers: larkws.Headers{
		{Key: larkws.HeaderType, Value: "event"}, {Key: larkws.HeaderSum, Value: "1"}, {Key: larkws.HeaderMessageID, Value: eventID}}, Payload: event}
	return frame.Marshal()
}
