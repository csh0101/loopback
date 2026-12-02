package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/sources"
	"github.com/csh0101/loopback/server/internal/store"
)

const feishuDefaultURL = "https://open.feishu.cn"

var feishuInvalidResponse = errors.New("飞书返回了无效响应")
var feishuBotUnavailable = errors.New("应用未启用机器人能力")

type feishuAPIError struct {
	code   int
	status int
}

func (e *feishuAPIError) Error() string { return "飞书拒绝了请求" }

func feishuAuthError(err error) bool {
	var provider *feishuAPIError
	if !errors.As(err, &provider) {
		return false
	}
	return feishuTokenDenied(provider) || provider.status == http.StatusForbidden
}

func feishuTokenDenied(provider *feishuAPIError) bool {
	switch provider.code {
	case 10003, 10014, 99991661, 99991663, 99991664, 99991668, 99991672:
		return true
	}
	return provider.status == http.StatusUnauthorized
}

type feishuSession struct {
	adapter   *Adapter
	appID     string
	secret    string
	botOpenID string
	mu        sync.Mutex
	token     string
	expires   time.Time
}

func (a *Adapter) feishuDomain() string {
	if a.opts.BaseURL != "" {
		return strings.TrimRight(a.opts.BaseURL, "/")
	}
	return feishuDefaultURL
}

func (a *Adapter) feishuHTTP() *http.Client {
	client := http.Client{}
	if a.opts.HTTP != nil {
		client = *a.opts.HTTP
	}
	if client.Timeout == 0 {
		client.Timeout = 15 * time.Second
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client
}

func (a *Adapter) feishuRequest(ctx context.Context, method, path, token string, body any, out any) error {
	var payload io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return feishuInvalidResponse
		}
		payload = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.feishuDomain()+path, payload)
	if err != nil {
		return feishuInvalidResponse
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	// A POST must never be replayed by net/http. The provider UUID is in the body.
	req.GetBody = nil
	res, err := a.feishuHTTP().Do(req)
	if err != nil {
		return errors.New("无法连接飞书")
	}
	defer res.Body.Close()
	var envelope struct {
		Code *int `json:"code"`
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return feishuInvalidResponse
	}
	decodeErr := json.Unmarshal(data, &envelope)
	if res.StatusCode < 200 || res.StatusCode >= 500 || (res.StatusCode >= 300 && res.StatusCode < 400) {
		return feishuInvalidResponse
	}
	if res.StatusCode >= 400 || (decodeErr == nil && envelope.Code != nil && *envelope.Code != 0) {
		e := &feishuAPIError{status: res.StatusCode}
		if envelope.Code != nil {
			e.code = *envelope.Code
		}
		return e
	}
	if decodeErr != nil || envelope.Code == nil {
		return feishuInvalidResponse
	}
	if out != nil && json.Unmarshal(data, out) != nil {
		return feishuInvalidResponse
	}
	return nil
}

func (s *feishuSession) feishuToken(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != "" && time.Now().Before(s.expires) {
		return s.token, nil
	}
	var res struct {
		Token  string `json:"tenant_access_token"`
		Expire int    `json:"expire"`
	}
	err := s.adapter.feishuRequest(ctx, http.MethodPost, "/open-apis/auth/v3/tenant_access_token/internal", "", map[string]string{"app_id": s.appID, "app_secret": s.secret}, &res)
	if err != nil {
		return "", err
	}
	if res.Token == "" {
		return "", feishuInvalidResponse
	}
	s.token = res.Token
	s.expires = time.Now().Add(time.Duration(res.Expire-60) * time.Second)
	return s.token, nil
}

func (s *feishuSession) feishuDo(ctx context.Context, method, path string, body, out any) error {
	token, err := s.feishuToken(ctx)
	if err != nil {
		return err
	}
	return s.adapter.feishuRequest(ctx, method, path, token, body, out)
}

func (s *feishuSession) feishuBot(ctx context.Context) (string, error) {
	var res struct {
		Bot struct {
			Name   string `json:"app_name"`
			OpenID string `json:"open_id"`
		} `json:"bot"`
	}
	if err := s.feishuDo(ctx, http.MethodGet, "/open-apis/bot/v3/info", nil, &res); err != nil {
		var provider *feishuAPIError
		if errors.As(err, &provider) && provider.code == 230006 {
			return "", feishuBotUnavailable
		}
		return "", err
	}
	if res.Bot.Name == "" {
		return "", feishuInvalidResponse
	}
	s.botOpenID = res.Bot.OpenID
	return res.Bot.Name, nil
}

// feishuTenant 读取企业名称（§11.9 卡片的「所属企业」，AM-037）。/bot/v3/info 只返回机器人名，
// 企业名要查 tenant/v2/tenant/query，它需要 tenant:tenant:readonly 权限；应用没有这个权限时
// 飞书返回 99991672。这是配置问题而不是鉴权失败：调用方不得因此把来源置为 auth_failed。
func (s *feishuSession) feishuTenant(ctx context.Context) (string, error) {
	var res struct {
		Tenant struct {
			Name string `json:"name"`
		} `json:"tenant"`
	}
	if err := s.feishuDo(ctx, http.MethodGet, "/open-apis/tenant/v2/tenant/query", nil, &res); err != nil {
		return "", err
	}
	return strings.TrimSpace(res.Tenant.Name), nil
}

// feishuTenantDenied 判断企业信息接口是否因应用缺少权限被拒（99991672 或 HTTP 403）。
func feishuTenantDenied(err error) bool {
	var provider *feishuAPIError
	if !errors.As(err, &provider) {
		return false
	}
	return provider.code == 99991672 || provider.status == http.StatusForbidden
}

// Reply sends a structured post. Its text nodes contain literal text, and the
// payload never creates an at node, including for input shaped like <at ...>.
func (a *Adapter) Reply(ctx context.Context, ref protocol.OriginRef, text, key string) (sources.ReplyResult, error) {
	a.mu.RLock()
	session := a.session
	available := a.status.Status == protocol.SourceOK
	a.mu.RUnlock()
	if !available || session == nil {
		return sources.ReplyResult{}, sources.ErrUnavailable
	}
	if ref.MessageID == nil || *ref.MessageID == "" || key == "" {
		return sources.ReplyResult{}, sources.ErrDefinite
	}
	if ref.ChatID == nil || *ref.ChatID == "" {
		// A failed favorite lookup did not establish the conversation type.
		// Sending a quoted reply here could broadcast it to a group.
		return sources.ReplyResult{}, sources.ErrUnavailable
	}
	var inThread bool
	err := a.opts.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		_, err := tx.FeishuChat(*ref.ChatID)
		inThread = err == nil
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	})
	if err != nil {
		return sources.ReplyResult{}, sources.ErrUnavailable
	}

	post, err := json.Marshal(map[string]any{"zh_cn": map[string]any{"content": [][]map[string]string{{{"tag": "text", "text": text}}}}})
	if err != nil {
		return sources.ReplyResult{}, sources.ErrDefinite
	}
	body := map[string]any{"msg_type": "post", "content": string(post), "reply_in_thread": inThread, "uuid": key}
	var res struct {
		Data struct {
			ID string `json:"message_id"`
		} `json:"data"`
	}
	token, err := session.feishuToken(ctx)
	if err != nil {
		return sources.ReplyResult{}, sources.ErrUnavailable
	}
	err = a.feishuRequest(ctx, http.MethodPost, "/open-apis/im/v1/messages/"+url.PathEscape(*ref.MessageID)+"/reply", token, body, &res)
	var provider *feishuAPIError
	if errors.As(err, &provider) {
		return sources.ReplyResult{}, &sources.ReplyError{ProviderCode: provider.code, Message: "飞书拒绝了回复"}
	}
	if err != nil {
		return sources.ReplyResult{}, err
	}
	if res.Data.ID == "" {
		return sources.ReplyResult{}, feishuInvalidResponse
	}
	return sources.ReplyResult{ProviderMessageID: res.Data.ID}, nil
}
