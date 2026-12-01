package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/csh0101/loopback/server/internal/platform"
	"github.com/csh0101/loopback/server/internal/sources"
	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	"github.com/larksuite/oapi-sdk-go/v3/ws"
)

type feishuEvent struct {
	sources.InboundMessage
	mentions []string
	threadID string
}

var feishuSocketAuth = errors.New("飞书长连接鉴权失败")
var feishuPlaceholders = regexp.MustCompile(`@_user_[0-9]+`)

func (s *feishuSession) feishuSocket(ctx context.Context, ready func(), handle func(context.Context, feishuEvent) error) error {
	logger := s.adapter.opts.Logger
	if logger == nil {
		logger = platform.NewSDKLogger(nil, "feishu")
	}
	events := s.adapter.feishuDispatcher(logger, handle)
	client := ws.NewClient(s.appID, s.secret, ws.WithEventHandler(events), ws.WithLogger(logger), ws.WithAutoReconnect(false),
		ws.WithDomain(s.adapter.feishuDomain()), ws.WithHttpClient(s.adapter.feishuHTTP()), ws.WithOnReady(ready))
	err := client.Start(ctx)
	var provider *ws.ClientError
	if errors.As(err, &provider) {
		switch provider.Code {
		case 401, 403, 10003, 10014, 99991661, 99991663, 99991664, 99991668, 99991672:
			return feishuSocketAuth
		}
	}
	if err != nil {
		return errors.New("飞书长连接已断开")
	}
	return nil
}

// feishuDispatcher 每个适配器只构造一次 SDK 的事件分发器，并把当前连接的处理函数换上去：
// 重连不再反复注册处理器，SDK 构造时 unavoidable 的那行 stdout 日志也只出现一次。
func (a *Adapter) feishuDispatcher(logger *platform.SDKLogger, handle func(context.Context, feishuEvent) error) *dispatcher.EventDispatcher {
	a.dispatcherOnce.Do(func() {
		events := dispatcher.NewEventDispatcher("", "")
		events.InitConfig(larkevent.WithLogger(logger))
		events.OnP2MessageReceiveV1(func(ctx context.Context, e *larkim.P2MessageReceiveV1) error {
			h := a.dispatcherHandle.Load()
			if h == nil || e == nil || e.Event == nil || e.Event.Message == nil || e.Event.Sender == nil {
				return nil
			}
			return (*h)(ctx, feishuLiveMessage(e.Event))
		})
		events.OnP2MessageReactionCreatedV1(func(ctx context.Context, e *larkim.P2MessageReactionCreatedV1) error {
			h := a.dispatcherHandle.Load()
			if h == nil || e == nil || e.Event == nil || e.Event.UserId == nil || e.Event.ReactionType == nil || feishuValue(e.Event.OperatorType) != "user" {
				return nil
			}
			r := e.Event
			return (*h)(ctx, feishuEvent{InboundMessage: sources.InboundMessage{
				RefKey: feishuValue(r.MessageId), EventActorID: feishuValue(r.UserId.OpenId),
				Trigger: sources.TriggerReaction, EmojiType: feishuValue(r.ReactionType.EmojiType), At: feishuTime(feishuValue(r.ActionTime)),
			}})
		})
		a.dispatcher = events
	})
	a.dispatcherHandle.Store(&handle)
	return a.dispatcher
}

func feishuValue[T ~string](p *T) T {
	if p == nil {
		return ""
	}
	return *p
}

func feishuTime(s string) time.Time {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(n).UTC()
}

func feishuLiveMessage(e *larkim.P2MessageReceiveV1Data) feishuEvent {
	m, sender := e.Message, e.Sender
	event := feishuEvent{threadID: feishuValue(m.ThreadId), InboundMessage: sources.InboundMessage{
		RefKey: feishuValue(m.MessageId), ChatID: feishuValue(m.ChatId), ChatType: sources.ChatType(feishuValue(m.ChatType)),
		SenderType: feishuSenderType(feishuValue(sender.SenderType)), Trigger: sources.TriggerMessage, RootID: feishuValue(m.RootId),
		IsThreadReply: feishuValue(m.RootId) != "" || feishuValue(m.ParentId) != "",
		At:            feishuTime(feishuValue(m.CreateTime)), Text: feishuPlainText(feishuValue(m.MessageType), feishuValue(m.Content)),
	}}
	if sender.SenderId != nil {
		event.MessageSenderID = feishuValue(sender.SenderId.OpenId)
		event.EventActorID = event.MessageSenderID
	}
	for _, mention := range m.Mentions {
		if mention != nil && mention.Id != nil {
			event.mentions = append(event.mentions, feishuValue(mention.Id.OpenId))
		}
	}
	return event
}

// feishuSenderType 把飞书的发送者类型规范化：实时事件用 "bot"，历史接口用 "app"，两者都是机器人；
// 其余保持原值（配对只接受 "user"）。
func feishuSenderType(kind string) sources.SenderType {
	switch kind {
	case "bot", "app":
		return sources.SenderBot
	}
	return sources.SenderType(kind)
}

func feishuHistoryMessage(m *larkim.Message, chatType sources.ChatType) feishuEvent {
	event := feishuEvent{threadID: feishuValue(m.ThreadId), InboundMessage: sources.InboundMessage{
		RefKey: feishuValue(m.MessageId), ChatID: feishuValue(m.ChatId), ChatType: chatType, Trigger: sources.TriggerMessage,
		RootID: feishuValue(m.RootId), IsThreadReply: feishuValue(m.RootId) != "" || feishuValue(m.ParentId) != "",
		At: feishuTime(feishuValue(m.CreateTime)),
	}}
	if m.Body != nil {
		event.Text = feishuPlainText(feishuValue(m.MsgType), feishuValue(m.Body.Content))
	}
	if m.Sender != nil {
		event.MessageSenderID = feishuValue(m.Sender.Id)
		if botID := feishuValue(m.Sender.OpenBotId); botID != "" {
			event.MessageSenderID = botID
		}
		event.EventActorID = event.MessageSenderID
		event.MessageSenderLabel = feishuValue(m.Sender.SenderName)
		event.SenderType = feishuSenderType(feishuValue(m.Sender.SenderType))
	}
	for _, mention := range m.Mentions {
		if mention != nil && (feishuValue(mention.IdType) == "open_id" || strings.HasPrefix(feishuValue(mention.Id), "ou_")) {
			event.mentions = append(event.mentions, feishuValue(mention.Id))
		}
	}
	return event
}

type feishuPost struct {
	Title   string `json:"title"`
	Content [][]struct {
		Tag  string `json:"tag"`
		Text string `json:"text"`
	} `json:"content"`
}

func feishuPlainText(kind, raw string) string {
	if kind == "image" {
		return "[图片]"
	}
	if kind == "merge_forward" {
		return "[合并转发]"
	}
	if kind == "post" {
		var post feishuPost
		if json.Unmarshal([]byte(raw), &post) != nil {
			return ""
		}
		if post.Content == nil {
			var locales map[string]feishuPost
			if json.Unmarshal([]byte(raw), &locales) != nil {
				return ""
			}
			for _, locale := range []string{"zh_cn", "en_us", "ja_jp"} {
				if candidate, ok := locales[locale]; ok {
					post = candidate
					break
				}
			}
		}
		lines := make([]string, 0, len(post.Content)+1)
		if post.Title != "" {
			lines = append(lines, post.Title)
		}
		for _, elements := range post.Content {
			var line strings.Builder
			for _, element := range elements {
				switch element.Tag {
				case "text", "a", "code_block":
					line.WriteString(element.Text)
				case "img":
					line.WriteString("[图片]")
				}
			}
			lines = append(lines, line.String())
		}
		return strings.Join(lines, "\n")
	}
	var content struct {
		Text     string `json:"text"`
		FileName string `json:"file_name"`
	}
	if json.Unmarshal([]byte(raw), &content) != nil {
		return ""
	}
	if kind == "file" {
		name := path.Base(strings.ReplaceAll(content.FileName, "\\", "/"))
		if name == "." || name == "/" {
			return "[文件]"
		}
		return "[文件] " + name
	}
	return content.Text
}

type feishuMessagePage struct {
	Data struct {
		Items     []*larkim.Message `json:"items"`
		More      bool              `json:"has_more"`
		PageToken string            `json:"page_token"`
	} `json:"data"`
}

func (s *feishuSession) feishuOriginal(ctx context.Context, id string) (*larkim.Message, error) {
	var result feishuMessagePage
	err := s.feishuDo(ctx, http.MethodGet, "/open-apis/im/v1/messages/"+url.PathEscape(id), nil, &result)
	if err != nil {
		return nil, err
	}
	for _, message := range result.Data.Items {
		if message != nil && feishuValue(message.MessageId) == id && (message.Deleted == nil || !*message.Deleted) {
			return message, nil
		}
	}
	return nil, feishuInvalidResponse
}

func (s *feishuSession) feishuChatName(ctx context.Context, id string) string {
	var result struct {
		Data struct {
			Name string `json:"name"`
		} `json:"data"`
	}
	err := s.feishuDo(ctx, http.MethodGet, "/open-apis/im/v1/chats/"+url.PathEscape(id), nil, &result)
	if err != nil {
		return ""
	}
	return result.Data.Name
}

func (s *feishuSession) feishuSenderName(ctx context.Context, id string, typ sources.SenderType) string {
	if id == "" {
		return "飞书用户"
	}
	if typ == sources.SenderBot {
		return "飞书机器人"
	}
	var result struct {
		Data struct {
			User struct {
				Name string `json:"name"`
			} `json:"user"`
		} `json:"data"`
	}
	err := s.feishuDo(ctx, http.MethodGet, "/open-apis/contact/v3/users/"+url.PathEscape(id)+"?user_id_type=open_id", nil, &result)
	if err == nil && result.Data.User.Name != "" {
		return result.Data.User.Name
	}
	return id
}
