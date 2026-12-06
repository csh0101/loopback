package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	toml "github.com/pelletier/go-toml/v2"
)

// 静态配置键（SPEC §14.1）。ConfigError.Key 取这些值；读 config.toml 本身失败时 Key 为 KeyConfigFile。
const (
	KeyConfigFile = "config.toml"
	KeyUIBundleID = "ui.bundle_id"
	KeyLogLevel   = "log.level"
)

// ChunkLineReserve 是 artifacts.chunk_bytes 校验时给请求信封其余部分（method、token、upload_id、request_id 等）
// 预留的字节数：要求 base64(chunk_bytes) + ChunkLineReserve ≤ rpc.max_line_bytes（SPEC §14.1 artifacts.chunk_bytes）。
const ChunkLineReserve = 4096

// LogLevels 是 log.level 的合法取值（SPEC §14.1）。
var LogLevels = []string{"debug", "info", "warn", "error"}

// intKey 描述一个整数键：TOML 位置、取值范围与写入 Static 的方式（SPEC §14.1 表格）。
type intKey struct {
	key      string
	min, max int64 // max=math.MaxInt64 表示无上限
	get      func(*Static) int64
	set      func(*Static, int64)
}

// maxDurationSeconds 是能换算成 time.Duration 而不溢出的最大秒数。
// §14.1 对 log.max_size_mb、rate.*、clock.wake_catchup_seconds 只规定了下限；这里的上限只为防止换算溢出。
const maxDurationSeconds = math.MaxInt64 / int64(time.Second)

// staticIntKeys 按 §14.1 表格顺序列出全部整数键（不含跨键约束，跨键约束见 validateCross）。
var staticIntKeys = []intKey{
	{"log.max_size_mb", 1, math.MaxInt64 >> 20, func(s *Static) int64 { return int64(s.LogMaxSizeMB) }, func(s *Static, v int64) { s.LogMaxSizeMB = int(v) }},
	{"log.max_files", 1, math.MaxInt64, func(s *Static) int64 { return int64(s.LogMaxFiles) }, func(s *Static, v int64) { s.LogMaxFiles = int(v) }},
	{"rpc.max_line_bytes", 65536, 16777216, func(s *Static) int64 { return int64(s.RPCMaxLineBytes) }, func(s *Static, v int64) { s.RPCMaxLineBytes = int(v) }},
	{"rpc.wait_max_seconds", 1, 3600, func(s *Static) int64 { return int64(s.RPCWaitMaxSeconds) }, func(s *Static, v int64) { s.RPCWaitMaxSeconds = int(v) }},
	{"rpc.subscriber_buffer", 100, 100000, func(s *Static) int64 { return int64(s.RPCSubscriberBuffer) }, func(s *Static, v int64) { s.RPCSubscriberBuffer = int(v) }},
	{"agent.offline_after_seconds", 30, 86400, func(s *Static) int64 { return int64(s.AgentOfflineAfterSeconds) }, func(s *Static, v int64) { s.AgentOfflineAfterSeconds = int(v) }},
	{"clients.pending_ttl_hours", 1, 720, func(s *Static) int64 { return int64(s.ClientsPendingTTLHours) }, func(s *Static, v int64) { s.ClientsPendingTTLHours = int(v) }},
	{"artifacts.max_file_bytes", 1, math.MaxInt64, func(s *Static) int64 { return s.ArtifactsMaxFileBytes }, func(s *Static, v int64) { s.ArtifactsMaxFileBytes = v }},
	{"artifacts.max_files_per_submit", 1, 100, func(s *Static) int64 { return int64(s.ArtifactsMaxFilesPerSubmit) }, func(s *Static, v int64) { s.ArtifactsMaxFilesPerSubmit = int(v) }},
	{"artifacts.max_total_bytes_per_submit", 1, math.MaxInt64, func(s *Static) int64 { return s.ArtifactsMaxTotalBytesSubmit }, func(s *Static, v int64) { s.ArtifactsMaxTotalBytesSubmit = v }},
	{"artifacts.max_pending_bytes_per_client", 1, math.MaxInt64, func(s *Static) int64 { return s.ArtifactsMaxPendingBytesPerCl }, func(s *Static, v int64) { s.ArtifactsMaxPendingBytesPerCl = v }},
	{"artifacts.chunk_bytes", 4096, 786432, func(s *Static) int64 { return int64(s.ArtifactsChunkBytes) }, func(s *Static, v int64) { s.ArtifactsChunkBytes = int(v) }},
	{"undo.window_ms", 1000, 60000, func(s *Static) int64 { return int64(s.UndoWindowMS) }, func(s *Static, v int64) { s.UndoWindowMS = int(v) }},
	{"feishu.backfill_max_hours", 0, 168, func(s *Static) int64 { return int64(s.FeishuBackfillMaxHours) }, func(s *Static, v int64) { s.FeishuBackfillMaxHours = int(v) }},
	{"feishu.backfill_max_per_chat", 0, 1000, func(s *Static) int64 { return int64(s.FeishuBackfillMaxPerChat) }, func(s *Static, v int64) { s.FeishuBackfillMaxPerChat = int(v) }},
	{"folo.sync_interval_seconds", 60, 86400, func(s *Static) int64 { return int64(s.FoloSyncIntervalSeconds) }, func(s *Static, v int64) { s.FoloSyncIntervalSeconds = int(v) }},
	{"folo.request_timeout_seconds", 5, 120, func(s *Static) int64 { return int64(s.FoloRequestTimeoutSeconds) }, func(s *Static, v int64) { s.FoloRequestTimeoutSeconds = int(v) }},
	{"folo.sync_page_size", 1, 500, func(s *Static) int64 { return int64(s.FoloSyncPageSize) }, func(s *Static, v int64) { s.FoloSyncPageSize = int(v) }},
	{"folo.max_sync_pages", 1, 100, func(s *Static) int64 { return int64(s.FoloMaxSyncPages) }, func(s *Static, v int64) { s.FoloMaxSyncPages = int(v) }},
	{"research.max_sources_per_task", 1, 200, func(s *Static) int64 { return int64(s.ResearchMaxSourcesPerTask) }, func(s *Static, v int64) { s.ResearchMaxSourcesPerTask = int(v) }},
	{"rate.per_client_rps", 1, math.MaxInt, func(s *Static) int64 { return int64(s.RatePerClientRPS) }, func(s *Static, v int64) { s.RatePerClientRPS = int(v) }},
	{"rate.burst", 1, math.MaxInt, func(s *Static) int64 { return int64(s.RateBurst) }, func(s *Static, v int64) { s.RateBurst = int(v) }},
	{"clock.tick_seconds", 1, 30, func(s *Static) int64 { return int64(s.ClockTickSeconds) }, func(s *Static, v int64) { s.ClockTickSeconds = int(v) }},
	{"clock.wake_catchup_seconds", 1, maxDurationSeconds, func(s *Static) int64 { return int64(s.ClockWakeCatchupSeconds) }, func(s *Static, v int64) { s.ClockWakeCatchupSeconds = int(v) }},
}

// staticIntKeyIndex 按键名索引 staticIntKeys。
var staticIntKeyIndex = func() map[string]intKey {
	m := make(map[string]intKey, len(staticIntKeys))
	for _, k := range staticIntKeys {
		m[k.key] = k
	}
	return m
}()

// load 实现 Load（§14.1、§16 F8、§18.1）。出错时返回 Defaults() 加上已解析出的路径，不应用半份配置。
func load(env Env) (Static, *ConfigError) {
	s := Defaults()
	paths, cerr := resolvePaths(env)
	s.Paths = paths
	if cerr != nil {
		return s, cerr
	}
	// 回退目录已存在时先做只读 lstat 校验，坏目录在启动时即进入降级模式（P-12）；不存在时留给绑定 socket 时创建。
	if paths.SocketFallback {
		if cerr := checkSocketDir(filepath.Dir(paths.Socket), env.UID, false); cerr != nil {
			return s, cerr
		}
	}

	file, cerr := readConfigFile(filepath.Join(paths.DataDir, ConfigFile))
	if cerr != nil {
		return s, cerr
	}
	out := s
	level := env.getenv(EnvLogLevel)
	if cerr := applyFile(&out, file, level); cerr != nil {
		return s, cerr
	}
	if v := level; v != "" {
		if !validLogLevel(v) {
			return s, &ConfigError{Key: KeyLogLevel, Reason: fmt.Sprintf("取值 %q 不合法，只能是 %s（来自 %s）",
				v, strings.Join(LogLevels, "、"), EnvLogLevel)}
		}
		out.LogLevel = v
	}
	if cerr := ValidateStatic(out); cerr != nil {
		return s, cerr
	}
	return out, nil
}

// readConfigFile 读取 <data_dir>/config.toml（可选，§14.1）。不存在时返回 nil 表。
func readConfigFile(path string) (map[string]any, *ConfigError) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, &ConfigError{Key: KeyConfigFile, Reason: "无法读取：" + err.Error()}
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, &ConfigError{Key: KeyConfigFile, Reason: err.Error()}
	}
	if !info.Mode().IsRegular() {
		return nil, &ConfigError{Key: KeyConfigFile, Reason: "必须是普通文件"}
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, &ConfigError{Key: KeyConfigFile, Reason: err.Error()}
	}
	var doc map[string]any
	if err := toml.Unmarshal(raw, &doc); err != nil {
		var de *toml.DecodeError
		if errors.As(err, &de) {
			row, col := de.Position()
			return nil, &ConfigError{Key: KeyConfigFile, Reason: fmt.Sprintf("第 %d 行第 %d 列格式错误：%s", row, col, de.Error())}
		}
		return nil, &ConfigError{Key: KeyConfigFile, Reason: "格式错误：" + err.Error()}
	}
	return doc, nil
}

// flatten 把 TOML 文档展开成点分键（"log.level" 等），表以外的值都视为叶子。
// 带引号的键（如 "log.level" = …）与表写法展开后撞名时，记为重复键（dup），由调用方报配置错误。
func flatten(prefix string, m map[string]any, out map[string]any, dup map[string]bool) {
	for k, v := range m {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		if sub, ok := v.(map[string]any); ok && len(sub) > 0 {
			flatten(key, sub, out, dup)
			continue
		}
		if _, exists := out[key]; exists {
			dup[key] = true
		}
		out[key] = v
	}
}

// applyFile 把 config.toml 的键写入 s；未知键、类型不符和 paths.*（只能用环境变量）都是配置错误。
// 按键名排序逐个处理，保证多处错误时报告的键是确定的。
func applyFile(s *Static, doc map[string]any, envLevel string) *ConfigError {
	if len(doc) == 0 {
		return nil
	}
	flat := map[string]any{}
	dup := map[string]bool{}
	flatten("", doc, flat, dup)
	keys := make([]string, 0, len(flat))
	for k := range flat {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if dup[key] {
			return &ConfigError{Key: key, Reason: "在 config.toml 里重复出现（带引号的点分键与表写法指向同一个键）"}
		}
	}
	for _, key := range keys {
		v := flat[key]
		switch {
		case strings.HasPrefix(key, "paths."):
			return &ConfigError{Key: key, Reason: "不能写在 config.toml 里：三端共用的路径只能由环境变量或默认值决定"}
		case key == KeyUIBundleID:
			str, ok := v.(string)
			if !ok {
				return &ConfigError{Key: key, Reason: "必须是字符串（config.toml）"}
			}
			s.UIBundleID = str
		case key == KeyLogLevel:
			if envLevel != "" {
				continue
			}
			str, ok := v.(string)
			if !ok {
				return &ConfigError{Key: key, Reason: "必须是字符串（config.toml）"}
			}
			if !validLogLevel(str) {
				return &ConfigError{Key: key, Reason: fmt.Sprintf("取值 %q 不合法，只能是 %s（config.toml）", str, strings.Join(LogLevels, "、"))}
			}
			s.LogLevel = str
		default:
			if _, emptyTable := v.(map[string]any); emptyTable && slices.Contains([]string{"ui", "log", "rpc", "agent", "clients", "artifacts", "undo", "feishu", "rate", "clock"}, key) {
				continue
			}
			ik, ok := staticIntKeyIndex[key]
			if !ok {
				return &ConfigError{Key: key, Reason: "未知的配置键（config.toml）"}
			}
			n, ok := v.(int64)
			if !ok {
				return &ConfigError{Key: key, Reason: "必须是整数（config.toml）"}
			}
			if n < ik.min || n > ik.max {
				return &ConfigError{Key: key, Reason: rangeReason(n, ik) + "（config.toml）"}
			}
			ik.set(s, n)
		}
	}
	return nil
}

func rangeReason(n int64, k intKey) string {
	if k.max == math.MaxInt64 {
		return fmt.Sprintf("取值 %d 超出范围，必须 ≥ %d", n, k.min)
	}
	return fmt.Sprintf("取值 %d 超出范围，必须在 %d–%d 之间", n, k.min, k.max)
}

func validLogLevel(v string) bool { return slices.Contains(LogLevels, v) }

// ValidateStatic 按 SPEC §14.1 表格逐键校验静态配置（不含路径，路径由 ResolvePaths/CheckSocketDir 校验），
// 包括跨键约束：max_total_bytes_per_submit ≥ max_file_bytes、max_pending_bytes_per_client ≥ max_total_bytes_per_submit、
// chunk_bytes 的 base64 加上 ChunkLineReserve 不超过 rpc.max_line_bytes、wake_catchup_seconds ≥ tick_seconds。
// 按表格顺序返回第一个不合法的键。
func ValidateStatic(s Static) *ConfigError {
	if s.UIBundleID == "" {
		return &ConfigError{Key: KeyUIBundleID, Reason: "不能为空"}
	}
	if !validLogLevel(s.LogLevel) {
		return &ConfigError{Key: KeyLogLevel, Reason: fmt.Sprintf("取值 %q 不合法，只能是 %s", s.LogLevel, strings.Join(LogLevels, "、"))}
	}
	for _, k := range staticIntKeys {
		if n := k.get(&s); n < k.min || n > k.max {
			return &ConfigError{Key: k.key, Reason: rangeReason(n, k)}
		}
		switch k.key {
		case "artifacts.max_total_bytes_per_submit":
			if s.ArtifactsMaxTotalBytesSubmit < s.ArtifactsMaxFileBytes {
				return &ConfigError{Key: k.key, Reason: fmt.Sprintf("取值 %d 小于 artifacts.max_file_bytes（%d）",
					s.ArtifactsMaxTotalBytesSubmit, s.ArtifactsMaxFileBytes)}
			}
		case "artifacts.max_pending_bytes_per_client":
			if s.ArtifactsMaxPendingBytesPerCl < s.ArtifactsMaxTotalBytesSubmit {
				return &ConfigError{Key: k.key, Reason: fmt.Sprintf("取值 %d 小于 artifacts.max_total_bytes_per_submit（%d）",
					s.ArtifactsMaxPendingBytesPerCl, s.ArtifactsMaxTotalBytesSubmit)}
			}
		case "artifacts.chunk_bytes":
			if line := Base64Len(int64(s.ArtifactsChunkBytes)) + ChunkLineReserve; line > int64(s.RPCMaxLineBytes) {
				return &ConfigError{Key: k.key, Reason: fmt.Sprintf("取值 %d 经 base64 编码后整行约 %d 字节，超过 rpc.max_line_bytes（%d）",
					s.ArtifactsChunkBytes, line, s.RPCMaxLineBytes)}
			}
		case "clock.wake_catchup_seconds":
			if s.ClockWakeCatchupSeconds < s.ClockTickSeconds {
				return &ConfigError{Key: k.key, Reason: fmt.Sprintf("取值 %d 小于 clock.tick_seconds（%d）",
					s.ClockWakeCatchupSeconds, s.ClockTickSeconds)}
			}
		}
	}
	return nil
}

// Base64Len 返回 n 字节经标准 base64（带填充）编码后的长度（SPEC §14.1 artifacts.chunk_bytes）。
func Base64Len(n int64) int64 { return (n + 2) / 3 * 4 }
