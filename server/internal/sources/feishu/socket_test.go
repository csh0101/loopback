package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/platform"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/gorilla/websocket"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
)

func TestP16X01X05SocketReconnectAndReplay(t *testing.T) {
	const tail = "uncaptured-fake-sdk-event-tail"
	var frames atomic.Int32
	firstDone := make(chan struct{})
	// Each socket delivers a frame before backfill is finished. The second
	// connection redelivers a message also present in history.
	upgrade := websocket.Upgrader{}
	a, _, db := feishuTestFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"fixture-token","expire":7200}`)
		case "/open-apis/bot/v3/info":
			fmt.Fprint(w, `{"code":0,"bot":{"app_name":"MockBot"}}`)
		case "/open-apis/im/v1/chats/oc_test":
			fmt.Fprint(w, `{"code":0,"data":{"name":"工程组"}}`)
		case "/open-apis/contact/v3/users/ou_user":
			fmt.Fprint(w, `{"code":0,"data":{"user":{"name":"发件人"}}}`)
		case "/open-apis/im/v1/messages":
			message := map[string]any{"message_id": "om_backfill", "chat_id": "oc_test", "create_time": "1699999999000", "msg_type": "text",
				"body":   map[string]string{"content": `{"text":"紧急补齐"}`},
				"sender": map[string]string{"id": "ou_user", "sender_type": "user", "sender_name": "发件人"}}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"items": []any{message}}})
		case larkws.GenEndpointUri:
			endpoint := "ws://" + r.Host + "/socket?device_id=fake&service_id=1"
			_ = json.NewEncoder(w).Encode(larkws.EndpointResp{Data: &larkws.Endpoint{Url: endpoint}})
		case "/socket":
			conn, err := upgrade.Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			index := frames.Add(1)
			id, ts := "om_first", "1699999998000"
			if index > 1 {
				id, ts = "om_backfill", "1699999999000"
			}
			msg, _ := json.Marshal(map[string]string{"text": "紧急" + strings.Repeat("长", 290) + tail})
			event, _ := json.Marshal(map[string]any{
				"schema": "2.0", "header": map[string]string{"event_id": id, "event_type": "im.message.receive_v1"},
				"event": map[string]any{
					"sender":  map[string]any{"sender_type": "user", "sender_id": map[string]string{"open_id": "ou_user"}},
					"message": map[string]string{"message_id": id, "chat_id": "oc_test", "chat_type": "group", "message_type": "text", "create_time": ts, "content": string(msg)},
				}})
			frame := larkws.Frame{Method: int32(larkws.FrameTypeData), Service: 1, Headers: larkws.Headers{{Key: larkws.HeaderType, Value: "event"}, {Key: larkws.HeaderSum, Value: "1"}, {Key: larkws.HeaderMessageID, Value: id}}, Payload: event}
			payload, err := frame.Marshal()
			if err != nil {
				t.Error(err)
				return
			}
			if err = conn.WriteMessage(websocket.BinaryMessage, payload); err != nil {
				t.Error(err)
				return
			}
			for {
				_, raw, err := conn.ReadMessage()
				if err != nil {
					return
				}
				var response larkws.Frame
				if err := response.Unmarshal(raw); err != nil {
					t.Error(err)
					return
				}
				if response.Method != int32(larkws.FrameTypeData) {
					continue
				}
				var ack larkws.Response
				if err = json.Unmarshal(response.Payload, &ack); err != nil || ack.StatusCode != http.StatusOK {
					t.Errorf("bad event acknowledgment: %+v %v", ack, err)
				}
				if index == 1 {
					close(firstDone)
					return
				}
				break
			}
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}
		default:
			http.Error(w, "fixture denied", 404)
		}
	}, nil)
	var logs bytes.Buffer
	a.opts.Logger = platform.NewSDKLogger(slog.New(slog.NewTextHandler(&logs, nil)), "feishu")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-firstDone:
	case <-ctx.Done():
		t.Fatal("first SDK event not acknowledged")
	}
	feishuTestWaitStatus(t, a, protocol.SourceDisconnected)
	feishuTestWaitStatus(t, a, protocol.SourceOK)
	items := feishuTestItems(t, a)
	if len(items) != 2 || *items[0].Origin.Ref.MessageID != "om_first" || *items[1].Origin.Ref.MessageID != "om_backfill" {
		t.Fatalf("realtime/backfill result: %+v", items)
	}
	if got := a.Status().Message; !strings.Contains(got, "已补齐 1 条消息") {
		t.Fatalf("recovery message: %q", got)
	}
	if err := a.Stop(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), tail) || !strings.Contains(logs.String(), "feishu") {
		t.Fatal("SDK socket logging failed privacy check")
	}
	feishuTestNoMarkers(t, a, db, tail)
}
