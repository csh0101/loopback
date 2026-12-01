package feishu

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/platform"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/sources"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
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
	Logger  *platform.SDKLogger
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
	opts         Options
	configMu     sync.Mutex
	lifecycle    sync.Mutex
	cancel       context.CancelFunc
	reconnect    context.CancelFunc
	done         chan struct{}
	change       chan struct{}
	mu           sync.RWMutex
	status       sources.Status
	session      *feishuSession
	pairingMu    sync.Mutex
	pairing      feishuPairing
	pairingTimer *time.Timer
	// SDK 的事件分发器只构造一次；dispatcherHandle 指向当前连接的处理函数（见 feishuDispatcher）。
	dispatcherOnce   sync.Once
	dispatcher       *dispatcher.EventDispatcher
	dispatcherHandle atomic.Pointer[func(context.Context, feishuEvent) error]
}

// New 构造适配器（不连接；Start 后才连接）。
func New(opts Options) *Adapter {
	return &Adapter{opts: opts, change: make(chan struct{}, 1), status: sources.Status{Status: protocol.SourceUnconfigured}}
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

var (
	_ sources.Adapter = (*Adapter)(nil)
	_ sources.Replier = (*Adapter)(nil)
)
