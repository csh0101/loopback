package config

import (
	"errors"
	"fmt"

	"github.com/csh0101/loopback/server/internal/protocol"
)

// 环境变量（SPEC §14.1、§7.1）。
const (
	EnvDataDir   = "LOOPBACK_DATA_DIR"
	EnvSocket    = "LOOPBACK_SOCKET"
	EnvConfigDir = "LOOPBACK_CONFIG_DIR"
	EnvLogLevel  = "LOOPBACK_LOG_LEVEL"
	EnvAgent     = "LOOPBACK_AGENT"
	EnvSource    = "LOOPBACK_SOURCE"
	EnvLease     = "LOOPBACK_LEASE"
	EnvToken     = "LOOPBACK_TOKEN"
)

// 默认路径片段（SPEC §14.1、§3.6）。
const (
	DefaultDataDirRel   = "Library/Application Support/Loopback" // 相对 $HOME
	DefaultConfigDirRel = ".config/loopback"                     // 相对 $HOME
	SocketRel           = "run/loopbackd.sock"                   // 相对 data_dir
	UITokenFile         = "ui.token"
	ConfigFile          = "config.toml"
	DatabaseFile        = "loopback.db"
	LockFile            = "loopbackd.lock"
	// SocketMaxBytes：socket 路径的 UTF-8 长度上限，超过时回退到 /tmp/loopback-<uid>-<hex8(sha256(data_dir))>/s.sock（§14.1）。
	SocketMaxBytes = 103
	// UIBundleIDDefault 是 ui.bundle_id 的默认值（§6.3、§3.6）。
	UIBundleIDDefault = "dev.loopback.app"
)

// ErrNotImplemented 是第 0b 波骨架占位。
var ErrNotImplemented = errors.New("config: not implemented")

// Env 是路径解析与配置加载的输入。测试注入它，MUST NOT 触碰真实目录（§14.1 末段）。
type Env struct {
	// Getenv 读取环境变量；nil 时视为全部未设置。
	Getenv func(key string) string
	// Home 是用户主目录（绝对路径）。
	Home string
	// UID 是当前用户 uid，用于回退 socket 目录名与属主校验。
	UID int
}

// Paths 是解析后的路径（SPEC §14.1）。三端共用。
type Paths struct {
	DataDir   string // paths.data_dir
	Socket    string // paths.socket
	UIToken   string // paths.ui_token
	ConfigDir string // paths.config_dir（CLI 凭据目录）
	// SocketFallback 为 true 表示 socket 用了 /tmp 回退目录，服务启动时须用 lstat 校验（§14.1）。
	SocketFallback bool
}

// ConfigError 指出哪个键、什么原因不合法；服务据此进入降级模式并在 status 里报告（§14.1、§16 F8）。
type ConfigError struct {
	Key    string
	Reason string
}

// Error 实现 error 接口。
func (e *ConfigError) Error() string { return fmt.Sprintf("配置错误：%s %s", e.Key, e.Reason) }

// ResolvePaths 按 §14.1 解析路径：环境变量 > 默认值；data_dir 必须是绝对路径；
// 默认 socket 超过 SocketMaxBytes 时回退到带哈希的 /tmp 目录；显式指定的超长 socket 是配置错误。
// 本函数不创建目录、不访问文件系统（回退目录的 lstat 校验见 CheckSocketDir）。
func ResolvePaths(env Env) (Paths, error) {
	p, cerr := resolvePaths(env)
	if cerr != nil {
		return p, cerr
	}
	return p, nil
}

// CheckSocketDir 用 lstat 校验回退 socket 目录：属于本用户、权限 0700、不是符号链接（§14.1、P-12）。
// 不存在时以 0700 创建。不合法时返回 *ConfigError。
func CheckSocketDir(dir string, uid int) error {
	if cerr := checkSocketDir(dir, uid, true); cerr != nil {
		return cerr
	}
	return nil
}

// Static 是静态配置（SPEC §14.1 表格）。字段与键一一对应。
type Static struct {
	Paths                         Paths
	UIBundleID                    string // ui.bundle_id
	LogLevel                      string // log.level
	LogMaxSizeMB                  int    // log.max_size_mb
	LogMaxFiles                   int    // log.max_files
	RPCMaxLineBytes               int    // rpc.max_line_bytes
	RPCWaitMaxSeconds             int    // rpc.wait_max_seconds
	RPCSubscriberBuffer           int    // rpc.subscriber_buffer
	AgentOfflineAfterSeconds      int    // agent.offline_after_seconds
	ClientsPendingTTLHours        int    // clients.pending_ttl_hours
	ArtifactsMaxFileBytes         int64  // artifacts.max_file_bytes
	ArtifactsMaxFilesPerSubmit    int    // artifacts.max_files_per_submit
	ArtifactsMaxTotalBytesSubmit  int64  // artifacts.max_total_bytes_per_submit
	ArtifactsMaxPendingBytesPerCl int64  // artifacts.max_pending_bytes_per_client
	ArtifactsChunkBytes           int    // artifacts.chunk_bytes
	UndoWindowMS                  int    // undo.window_ms
	FeishuBackfillMaxHours        int    // feishu.backfill_max_hours
	FeishuBackfillMaxPerChat      int    // feishu.backfill_max_per_chat
	FoloSyncIntervalSeconds       int    // folo.sync_interval_seconds
	FoloRequestTimeoutSeconds     int    // folo.request_timeout_seconds
	FoloSyncPageSize              int    // folo.sync_page_size
	FoloMaxSyncPages              int    // folo.max_sync_pages
	ResearchMaxSourcesPerTask     int    // research.max_sources_per_task
	RatePerClientRPS              int    // rate.per_client_rps
	RateBurst                     int    // rate.burst
	ClockTickSeconds              int    // clock.tick_seconds
	ClockWakeCatchupSeconds       int    // clock.wake_catchup_seconds
}

// Defaults 返回 §14.1 表格中的默认值（Paths 为空，由 Load 解析填入）。
func Defaults() Static {
	return Static{
		UIBundleID:                    UIBundleIDDefault,
		LogLevel:                      "info",
		LogMaxSizeMB:                  10,
		LogMaxFiles:                   5,
		RPCMaxLineBytes:               1048576,
		RPCWaitMaxSeconds:             300,
		RPCSubscriberBuffer:           1000,
		AgentOfflineAfterSeconds:      600,
		ClientsPendingTTLHours:        24,
		ArtifactsMaxFileBytes:         104857600,
		ArtifactsMaxFilesPerSubmit:    10,
		ArtifactsMaxTotalBytesSubmit:  314572800,
		ArtifactsMaxPendingBytesPerCl: 524288000,
		ArtifactsChunkBytes:           524288,
		UndoWindowMS:                  8000,
		FeishuBackfillMaxHours:        24,
		FeishuBackfillMaxPerChat:      200,
		FoloSyncIntervalSeconds:       900,
		FoloRequestTimeoutSeconds:     15,
		FoloSyncPageSize:              100,
		FoloMaxSyncPages:              10,
		ResearchMaxSourcesPerTask:     20,
		RatePerClientRPS:              20,
		RateBurst:                     40,
		ClockTickSeconds:              5,
		ClockWakeCatchupSeconds:       10,
	}
}

// Load 解析路径并加载配置：环境变量 > <data_dir>/config.toml（可选）> 默认值，然后逐键校验（§14.1）。
// 返回的 *ConfigError 非 nil 时，Static 仍包含尽量解析出的路径，服务据此进入降级模式（§18.1）。
func Load(env Env) (Static, *ConfigError) {
	return load(env)
}

// DefaultSettings 返回用户设置的默认值（SPEC §14.2、§9.5.1、§12.2）。
// feishu.favorite_emoji 默认为 Fire（🔥 火，O-7 已由用户挑定；飞书枚举区分大小写）。
func DefaultSettings() protocol.Settings {
	return protocol.Settings{
		protocol.SettingServiceAccepting:       true,
		protocol.SettingRulesMention:           true,
		protocol.SettingRulesFavorite:          true,
		protocol.SettingRulesTrackAgentTasks:   true,
		protocol.SettingRulesQuietGroup:        true,
		protocol.SettingRulesRequireReview:     true,
		protocol.SettingNotifyReview:           true,
		protocol.SettingNotifyInput:            true,
		protocol.SettingNotifyFail:             true,
		protocol.SettingNotifySnooze:           true,
		protocol.SettingNotifyRemind24:         true,
		protocol.SettingNotifyDND:              true,
		protocol.SettingNotifyReply:            false,
		protocol.SettingNotifyDNDFrom:          "22:00",
		protocol.SettingNotifyDNDTo:            "08:00",
		protocol.SettingNotifyDigest:           false,
		protocol.SettingNotifyDigestFreq:       "daily_18",
		protocol.SettingNotifyOfflineAlertMin:  30,
		protocol.SettingPrivacyStoreSummary:    true,
		protocol.SettingPrivacyRetention:       "30d",
		protocol.SettingFeishuListenGroup:      true,
		protocol.SettingFeishuListenDM:         true,
		protocol.SettingFeishuListenAt:         true,
		protocol.SettingFeishuListenKeywordsOn: true,
		protocol.SettingFeishuListenThread:     false,
		protocol.SettingFeishuKeywords:         "验收, 上线, 紧急",
		protocol.SettingFeishuFavoriteEmoji:    "Fire",
		protocol.SettingFeishuDMFromOthers:     false,
		protocol.SettingFeishuIncludeBotMsgs:   false,
	}
}

// ValidateSettings 整体校验 settings.patch 的 changes（§14.2）：任一字段不合法就整体拒绝，
// 返回 BAD_REQUEST 且 details.field 指出字段；只读键（rules.require_review、notify.reply）修改时也是 BAD_REQUEST。
// 合法时返回合并后的完整设置。
func ValidateSettings(current, changes protocol.Settings) (protocol.Settings, *protocol.Error) {
	return validateSettings(current, changes)
}

// PathCase 是 server/testdata/paths/*.json 金样例的冻结格式（P-12，由 P04 编写样例，Swift 端共用）。
// 每个文件是一个 PathCase：给定 env、home、uid，期望得到 expect，或者得到 expect_error（ConfigError.Key）。
type PathCase struct {
	Name        string            `json:"name"`
	Env         map[string]string `json:"env"`
	Home        string            `json:"home"`
	UID         int               `json:"uid"`
	Expect      *PathsJSON        `json:"expect,omitempty"`
	ExpectError string            `json:"expect_error,omitempty"`
}

// PathsJSON 是 Paths 在金样例里的 JSON 形式。
type PathsJSON struct {
	DataDir        string `json:"data_dir"`
	Socket         string `json:"socket"`
	UIToken        string `json:"ui_token"`
	ConfigDir      string `json:"config_dir"`
	SocketFallback bool   `json:"socket_fallback"`
}
