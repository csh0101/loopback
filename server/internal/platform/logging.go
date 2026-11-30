package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// 服务日志（SPEC §15、§17.4、CR-3、L-01；归属见 AM-002 P00-13）：
// <data_dir>/logs/loopbackd.log，JSON Lines（ts、level、msg 以及 method、client、request_id、item_id、code、duration_ms），
// 按大小轮转；敏感字段在写出前脱敏；第三方 SDK 的日志经 SDKLogger 适配器脱敏后输出。

// LogFileName 是服务日志文件名（SPEC §15）。
const LogFileName = "loopbackd.log"

// LogDir 返回日志目录 <data_dir>/logs（SPEC §15）。
func LogDir(dataDir string) string { return filepath.Join(dataDir, "logs") }

// Redacted 是脱敏后的占位值（SPEC §15）。
const Redacted = "[REDACTED]"

// LogOptions 是服务日志参数（SPEC §14.1 log.*、§15）。
type LogOptions struct {
	// Path 是日志文件路径，通常为 filepath.Join(LogDir(data_dir), LogFileName)。目录不存在时以 0700 创建。
	Path string
	// Level 是 log.level：debug、info、warn、error；空串为 info。
	Level string
	// MaxSizeMB 是单个文件的大小上限（log.max_size_mb，默认 10）。
	MaxSizeMB int
	// MaxFiles 是保留的文件总数，含当前文件（log.max_files，默认 5）。
	MaxFiles int
	// Now 供测试注入时间；nil 时用 time.Now。
	Now func() time.Time
}

// ParseLogLevel 解析 log.level（SPEC §14.1）。不认识的值返回错误。
func ParseLogLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("platform: unknown log level %q", s)
	}
}

// OpenServiceLog 打开服务日志（SPEC §15）：返回写 JSON Lines 的 *slog.Logger（已接上脱敏）与底层轮转文件。
// 调用方在退出时 Close 轮转文件。
func OpenServiceLog(opts LogOptions) (*slog.Logger, *RotatingFile, error) {
	level, err := ParseLogLevel(opts.Level)
	if err != nil {
		return nil, nil, err
	}
	maxBytes := int64(opts.MaxSizeMB) << 20
	f, err := OpenRotatingFile(opts.Path, maxBytes, opts.MaxFiles)
	if err != nil {
		return nil, nil, err
	}
	return NewJSONLogger(f, level, opts.Now), f, nil
}

// NewJSONLogger 返回写到 w 的 JSON Lines 日志（SPEC §15 字段名 ts、level、msg），所有记录先经 RedactHandler 脱敏。
// now 为 nil 时用记录自带的时间。
func NewJSONLogger(w io.Writer, level slog.Leveler, now func() time.Time) *slog.Logger {
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level, ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) > 0 {
			return a
		}
		switch a.Key {
		case slog.TimeKey:
			if a.Value.Kind() != slog.KindTime {
				return a
			}
			t := a.Value.Time()
			if now != nil {
				t = now()
			}
			return slog.String("ts", t.UTC().Format("2006-01-02T15:04:05.000Z07:00"))
		case slog.LevelKey:
			return slog.String("level", strings.ToLower(a.Value.String()))
		}
		return a
	}})
	return slog.New(NewRedactHandler(h))
}

// DiscardLogger 返回丢弃一切的日志（测试与未配置日志时使用）。
func DiscardLogger() *slog.Logger { return slog.New(slog.NewJSONHandler(io.Discard, nil)) }

// ---- 脱敏（SPEC §15、§17.4、CR-3、L-01） ----

// sensitiveKeyParts：键名（小写、去掉 - 和 _ 之后）包含其中任一片段即整体替换为 Redacted。
// 覆盖 §15 列出的 token、租约、App Secret、配对码、重新发放凭据的码、消息正文、回答、打回意见、回复正文，
// 以及可能夹带它们的原始请求、参数与负载。`code`（错误码）不在其中。
var sensitiveKeyParts = []string{
	"token", "lease", "secret", "password", "passwd", "authorization", "cookie", "credential",
	"pairing", "reissue", "otp",
	"body", "text", "content", "answer", "feedback", "reply", "comment", "message",
	"params", "payload", "raw", "line", "request", "response",
}

// safeKeys 是明确允许的键（避免误伤 §15 规定的字段，例如 request_id 含 "request"）。
var safeKeys = map[string]bool{
	"ts": true, "level": true, "msg": true, "method": true, "client": true, "request_id": true,
	"item_id": true, "code": true, "duration_ms": true, "conn": true, "pid": true, "uid": true,
	"err": true, "error": true, "title": true, "role": true, "step": true, "path": true,
}

// SensitiveKey 报告日志键 key 是否必须脱敏（SPEC §15）。
func SensitiveKey(key string) bool {
	k := strings.ToLower(key)
	if safeKeys[k] {
		return false
	}
	k = strings.NewReplacer("_", "", "-", "", ".", "").Replace(k)
	for _, part := range sensitiveKeyParts {
		if strings.Contains(k, part) {
			return true
		}
	}
	return false
}

var (
	// key=value / "key":"value" / Key: value 形式里的敏感值（SDK 自由文本、Prettify 输出、错误信息里夹带的请求体）。
	// 键名可带前缀（tenant_access_token、TenantAccessToken、AppSecret 都算）。
	sixDigits = regexp.MustCompile(`\b[0-9]{6}\b`)
	reKV      = regexp.MustCompile(`(?i)("?[A-Za-z_]*?(?:secret|token|lease|password|authorization|pairing_?code|reissue_?code|text|content|answer|feedback|reply|body)"?\s*[:=]\s*)("(?:[^"\\]|\\.)*"|[^\s,}&;]+)`)
	// Authorization: Bearer xxx
	reBearer = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]+`)
	// 32 字符以上的随机串（token、租约是 32 字节的 base64url，43 字符；飞书 token 形如 t-xxxx）。
	reOpaque = regexp.MustCompile(`[A-Za-z0-9_\-+/=]{32,}`)
)

// ScrubText 把自由文本里可能夹带的秘密替换为 Redacted（SPEC §15 SDK 日志脱敏）：
// 敏感键的值、Bearer 凭据、32 字符以上的随机串。
func ScrubText(s string) string {
	s = reBearer.ReplaceAllString(s, `${1} `+Redacted)
	if reKV.MatchString(s) {
		return Redacted
	}
	s = sixDigits.ReplaceAllString(s, Redacted)
	s = reOpaque.ReplaceAllString(s, Redacted)
	return s
}

// RedactHandler 在交给下游 Handler 之前对记录脱敏（SPEC §15、CR-3）：敏感键（SensitiveKey）的值整体替换为 Redacted；
// 其余字符串值与 msg 经 ScrubText 处理；分组与 WithAttrs 同样适用。
type RedactHandler struct {
	next         slog.Handler
	privateGroup bool
}

// NewRedactHandler 用脱敏包装 next（SPEC §15）。
func NewRedactHandler(next slog.Handler) *RedactHandler { return &RedactHandler{next: next} }

// Enabled 实现 slog.Handler。
func (h *RedactHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.next.Enabled(ctx, l)
}

// Handle 实现 slog.Handler。
func (h *RedactHandler) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, ScrubText(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(h.attr(a))
		return true
	})
	return h.next.Handle(ctx, out)
}

// WithAttrs 实现 slog.Handler。
func (h *RedactHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	red := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		red[i] = h.attr(a)
	}
	return &RedactHandler{next: h.next.WithAttrs(red), privateGroup: h.privateGroup}
}

// WithGroup 实现 slog.Handler。
func (h *RedactHandler) WithGroup(name string) slog.Handler {
	return &RedactHandler{next: h.next.WithGroup(name), privateGroup: h.privateGroup || SensitiveKey(name)}
}

func (h *RedactHandler) attr(a slog.Attr) slog.Attr {
	if h.privateGroup {
		return slog.String(a.Key, Redacted)
	}
	return redactAttr(a)
}

func redactAttr(a slog.Attr) slog.Attr {
	if (strings.EqualFold(a.Key, "code") && sixDigits.MatchString(a.Value.String())) || a.Key == "err" || a.Key == "error" {
		return slog.String(a.Key, Redacted)
	}
	if SensitiveKey(a.Key) {
		return slog.String(a.Key, Redacted)
	}
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindGroup:
		attrs := v.Group()
		red := make([]any, len(attrs))
		for i, g := range attrs {
			red[i] = redactAttr(g)
		}
		return slog.Group(a.Key, red...)
	case slog.KindString:
		return slog.String(a.Key, ScrubText(v.String()))
	case slog.KindAny:
		switch v.Any().(type) {
		case error, fmt.Stringer:
			return slog.String(a.Key, Redacted)
		case []byte:
			return slog.String(a.Key, Redacted)
		}
		switch rv := reflect.ValueOf(v.Any()); rv.Kind() {
		case reflect.String:
			return slog.String(a.Key, ScrubText(rv.String()))
		case reflect.Bool:
			return slog.Bool(a.Key, rv.Bool())
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			return slog.Int64(a.Key, rv.Int())
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			return slog.Uint64(a.Key, rv.Uint())
		default:
			// 结构体、map 等可能整体夹带秘密：只保留类型名。
			return slog.String(a.Key, fmt.Sprintf("<%T>", v.Any()))
		}
	default:
		return slog.Attr{Key: a.Key, Value: v}
	}
}

// ---- 第三方 SDK 日志适配器（SPEC §15、AM-002 P00-13） ----

// SDKLogMaxLen 是单条 SDK 日志保留的最大字符数。
const SDKLogMaxLen = 1024

// SDKLogger 把第三方 SDK（飞书 oapi-sdk-go 的 larkcore.Logger 接口：Debug/Info/Warn/Error(ctx, ...any)）
// 的日志脱敏后写入服务日志（SPEC §15）。Debug 级整体丢弃（SDK 在该级别输出完整的请求与响应体）；
// 其余级别只保留 SDK 名称和严重性。
type SDKLogger struct {
	l    *slog.Logger
	name string
}

// NewSDKLogger 返回名为 name（例如 "feishu"）的 SDK 日志适配器（SPEC §15）。l 为 nil 时丢弃。
func NewSDKLogger(l *slog.Logger, name string) *SDKLogger {
	if l == nil {
		l = DiscardLogger()
	}
	return &SDKLogger{l: l, name: name}
}

// Debug 丢弃（SPEC §15：SDK 调试日志含消息正文与凭据）。
func (s *SDKLogger) Debug(context.Context, ...interface{}) {}

// Info 实现 SDK 日志接口。
func (s *SDKLogger) Info(ctx context.Context, args ...interface{}) { s.log(ctx, slog.LevelInfo, args) }

// Warn 实现 SDK 日志接口。
func (s *SDKLogger) Warn(ctx context.Context, args ...interface{}) { s.log(ctx, slog.LevelWarn, args) }

// Error 实现 SDK 日志接口。
func (s *SDKLogger) Error(ctx context.Context, args ...interface{}) {
	s.log(ctx, slog.LevelError, args)
}

func (s *SDKLogger) log(ctx context.Context, level slog.Level, args []interface{}) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !s.l.Enabled(ctx, level) {
		return
	}
	// SDK arguments include unstructured message text and six-digit codes.
	// Retain the subsystem and severity without serializing opaque arguments.
	s.l.Log(ctx, level, "SDK 日志", "sdk", s.name)
}

// ---- 按大小轮转的文件（SPEC §15、§14.1 log.max_size_mb、log.max_files） ----

// RotatingFile 是按大小轮转的日志文件：写入会让当前文件超过上限时，先把 path 改名为 path.1
// （原 path.1 → path.2，以此类推，超过 maxFiles-1 的删除），再新建 path。文件 0600，目录 0700。并发安全。
type RotatingFile struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	maxFiles int
	f        *os.File
	size     int64
}

// OpenRotatingFile 打开（必要时创建）path（SPEC §15）。maxBytes<=0 时取 10 MiB，maxFiles<=0 时取 5。
func OpenRotatingFile(path string, maxBytes int64, maxFiles int) (*RotatingFile, error) {
	if path == "" {
		return nil, errors.New("platform: empty log path")
	}
	if maxBytes <= 0 {
		maxBytes = 10 << 20
	}
	if maxFiles <= 0 {
		maxFiles = 5
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	r := &RotatingFile{path: path, maxBytes: maxBytes, maxFiles: maxFiles}
	if err := r.open(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *RotatingFile) open() error {
	f, err := os.OpenFile(r.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	if !st.Mode().IsRegular() {
		f.Close()
		return errors.New("platform: log must be a regular file")
	}
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	r.f, r.size = f, st.Size()
	return nil
}

// Write 实现 io.Writer。单次写入大于上限时仍整条写入新文件（JSON Lines 不拆行）。
func (r *RotatingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return 0, os.ErrClosed
	}
	if r.size > 0 && r.size+int64(len(p)) > r.maxBytes {
		if err := r.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	return n, err
}

// rotated 返回第 i 个历史文件名（i ≥ 1）。
func (r *RotatingFile) rotated(i int) string { return fmt.Sprintf("%s.%d", r.path, i) }

func (r *RotatingFile) rotate() error {
	if err := r.f.Close(); err != nil {
		return err
	}
	r.f = nil
	keep := r.maxFiles - 1
	_ = os.Remove(r.rotated(keep))
	for i := keep - 1; i >= 1; i-- {
		if err := os.Rename(r.rotated(i), r.rotated(i+1)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if keep >= 1 {
		if err := os.Rename(r.path, r.rotated(1)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		_ = os.Remove(r.path)
	}
	return r.open()
}

// Purge 删除当前文件与全部历史文件，并重新打开一个空文件（SPEC §13.4「清除全部数据」同时清理日志）。
func (r *RotatingFile) Purge() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f != nil {
		_ = r.f.Close()
		r.f = nil
	}
	for i := 1; i < r.maxFiles+1; i++ {
		_ = os.Remove(r.rotated(i))
	}
	if err := os.Remove(r.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return r.open()
}

// Close 关闭文件；之后的 Write 返回 os.ErrClosed。
func (r *RotatingFile) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}
