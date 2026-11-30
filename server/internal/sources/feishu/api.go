package feishu

import (
	"context"
	"net/http"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/platform"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/sources"

	// 飞书官方 Go SDK（SPEC §3.4 RECOMMENDED），长连接与 OpenAPI。
	_ "github.com/larksuite/oapi-sdk-go/v3"
)

// 常量（SPEC §9.4）。
const (
	SecretAccount        = "app_secret" // 钥匙串账户名（服务名 platform.KeychainServiceFeishu）
	PairingCodeTTL       = 10 * time.Minute
	PairingMaxFailures   = 5
	ReconnectMin         = time.Second
	ReconnectMax         = 5 * time.Minute
	DisconnectWarnAfter  = 2 * time.Minute
	AuthRetryInterval    = 10 * time.Minute
	ChatLabelRefresh     = 24 * time.Hour
	DefaultChatLabel     = "飞书群"
	FavoriteFetchFailure = "收藏的飞书消息"
)

// EventSource 抽象长连接事件流，测试注入假实现（§19 Extension Conformance）。
type EventSource interface {
	// Run 连接并把事件交给 handle，直到 ctx 结束或连接出错。
	Run(ctx context.Context, handle func(sources.InboundMessage)) error
}

// Options 是适配器参数。
type Options struct {
	Core    *core.Core
	Secrets platform.SecretStore
	// HTTP 用于 OpenAPI 调用（取消息、历史、群信息、回复）；测试指向假服务。
	HTTP *http.Client
	// BaseURL 是 OpenAPI 地址；空时用飞书默认地址。
	BaseURL string
	// Events 为 nil 时使用 SDK 的长连接。
	Events EventSource
}

// Adapter 是飞书来源适配器，实现 sources.Adapter 与 sources.Replier。
type Adapter struct {
	opts Options
}

// New 构造适配器（不连接；Start 后才连接）。
func New(opts Options) *Adapter { return &Adapter{opts: opts} }

// Start 实现 sources.Adapter：已配置且未暂停时建立长连接；断线退避重连并补齐（§9.4.3）。
func (a *Adapter) Start(ctx context.Context) error { return protocol.ErrNotImplemented("feishu.Start") }

// Stop 实现 sources.Adapter。
func (a *Adapter) Stop() error { return nil }

// Status 实现 sources.Adapter。
func (a *Adapter) Status() sources.Status {
	return sources.Status{Status: protocol.SourceUnconfigured}
}

// Reply 实现 sources.Replier（§9.7）：群消息在原话题回复，私聊引用回复；转义保证逐字显示、不触发提及。
func (a *Adapter) Reply(ctx context.Context, ref protocol.OriginRef, text, idempotencyKey string) (sources.ReplyResult, error) {
	return sources.ReplyResult{}, protocol.ErrNotImplemented("feishu.Reply")
}

// Configure 实现 feishu.configure：写入凭据（Secret 只进 SecretStore）并（重新）连接（§9.4.1）。
func (a *Adapter) Configure(ctx context.Context, in *protocol.FeishuConfigureParams) error {
	return protocol.ErrNotImplemented("feishu.Configure")
}

// Test 实现 feishu.test（§9.4.3 测试连接）。
func (a *Adapter) Test(ctx context.Context) (*protocol.FeishuTestResult, error) {
	return nil, protocol.ErrNotImplemented("feishu.Test")
}

// Pause 实现 feishu.pause。
func (a *Adapter) Pause(ctx context.Context, paused bool) error {
	return protocol.ErrNotImplemented("feishu.Pause")
}

// PairingCode 实现 feishu.pairing_code（§9.4.2）：生成新码，旧码作废。
func (a *Adapter) PairingCode(ctx context.Context) (*protocol.CodeResult, error) {
	return nil, protocol.ErrNotImplemented("feishu.PairingCode")
}

// ConfirmOwner 实现 feishu.confirm_owner（§9.4.2 第 4 步）。
func (a *Adapter) ConfirmOwner(ctx context.Context, in *protocol.FeishuConfirmOwnerParams) error {
	return protocol.ErrNotImplemented("feishu.ConfirmOwner")
}

// Unbind 实现 feishu.unbind。
func (a *Adapter) Unbind(ctx context.Context) error {
	return protocol.ErrNotImplemented("feishu.Unbind")
}

// RuleSettings 是规则引擎用到的设置快照（§9.5.1）。
type RuleSettings struct {
	Paused, Unconfigured                          bool
	RulesMention, RulesFavorite, RulesQuietGroup  bool
	ListenGroup, ListenDM, ListenAt, ListenThread bool
	KeywordsEnabled                               bool
	Keywords                                      []string
	FavoriteEmoji                                 string
	DMFromOthers, IncludeBotMessages              bool
	OwnerOpenID                                   string // 空表示未绑定
	PairingActive                                 bool
}

// Action 是规则引擎的决定（§9.5.2）。
type Action string

// Action 取值。
const (
	ActionDrop      Action = "drop"
	ActionCreate    Action = "create"
	ActionIndexOnly Action = "index_only" // 普通群消息：只推进水位与计数，不建事项（quiet_group）
	ActionPairing   Action = "pairing"
	ActionFetchFav  Action = "fetch_favorite" // 收藏：先在事务外取原消息，再建事项
)

// Decision 是规则引擎的输出（§9.5.2）。
type Decision struct {
	Action Action
	Trust  protocol.Trust
	Reason string // 写进 item.created 的 data.reason：「@我」「关键词」「收藏」「私聊」「私聊转给回环」
}

// Decide 是 §9.5.2 的纯函数决策过程（去重在事务内由调用方完成）。
func Decide(m sources.InboundMessage, s RuleSettings) Decision { return Decision{Action: ActionDrop} }

var (
	_ sources.Adapter = (*Adapter)(nil)
	_ sources.Replier = (*Adapter)(nil)
)
