package platform

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 秘密样本（L-01）：任何一个出现在日志文件里都算失败。
var l01Secrets = map[string]string{
	"token":        "tok_Zq81LmPx0vN3sR6tY9wB2cE5fH7jK4aD1gU0",
	"lease":        "lease-9f8e7d6c5b4a39281706f5e4d3c2b1a0ffee",
	"app_secret":   "appsecret-123",
	"pairing_code": "482913",
	"reissue_code": "771204",
	"text":         "私信正文：今晚八点上线",
	"answer":       "回答：用方案 B",
	"feedback":     "打回意见：缺少回滚步骤",
	"reply_text":   "回复正文：收到",
	"body":         "消息正文 hello",
}

func readLogLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("not JSON Lines: %q: %v", sc.Text(), err)
		}
		for _, k := range []string{"ts", "level", "msg"} {
			if _, ok := m[k]; !ok {
				t.Fatalf("missing %q in %s", k, sc.Text())
			}
		}
		out = append(out, m)
	}
	return out
}

// TestL01_Redaction：服务日志不含 token、租约、App Secret、配对码、重新发放凭据的码、消息正文、回答、打回意见、回复正文（SPEC §15、CR-3）。
func TestL01_Redaction(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(LogDir(dir), LogFileName)
	fixed := time.Date(2026, 12, 1, 8, 30, 0, 0, time.UTC)
	log, f, err := OpenServiceLog(LogOptions{Path: path, Level: "debug", Now: func() time.Time { return fixed }})
	if err != nil {
		t.Fatal(err)
	}
	var args []any
	for k, v := range l01Secrets {
		args = append(args, k, v)
	}
	log.Info("request", append(args, "method", "tasks.submit", "client", "codex", "request_id", "r-1",
		"item_id", "task_004", "code", "TASK_NOT_HELD", "duration_ms", 12, "title", "整理上线清单")...)
	log.With("Authorization", "Bearer "+l01Secrets["token"], "LOOPBACK-TOKEN", l01Secrets["token"]).
		Warn("with attrs", slog.Group("params", "answer", l01Secrets["answer"]),
			slog.Group("ctx", "lease", l01Secrets["lease"], "text", l01Secrets["text"], "n", 3))
	log.Error("token " + l01Secrets["token"] + " leaked into msg")
	log.Info("err carries body", "err", errors.New(`http 400: {"app_secret":"`+l01Secrets["app_secret"]+`","token":"`+l01Secrets["token"]+`"}`))
	log.Info("struct", "detail", struct{ Token string }{l01Secrets["token"]}, "raw", []byte(l01Secrets["text"]))
	log.Info("named string", "message", l01Secrets["reply_text"], "kind", fmt.Stringer(nil))
	log.Debug("debug enabled", "code", "BAD_REQUEST")
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range l01Secrets {
		if strings.Contains(string(raw), v) {
			t.Errorf("log contains %s value %q:\n%s", k, v, raw)
		}
	}
	lines := readLogLines(t, path)
	if len(lines) != 7 {
		t.Fatalf("lines = %d", len(lines))
	}
	first := lines[0]
	want := map[string]any{"ts": "2026-12-01T08:30:00.000Z", "level": "info", "msg": "request", "method": "tasks.submit",
		"client": "codex", "request_id": "r-1", "item_id": "task_004", "code": "TASK_NOT_HELD", "duration_ms": float64(12),
		"title": "整理上线清单", "token": Redacted, "pairing_code": Redacted}
	for k, v := range want {
		if first[k] != v {
			t.Errorf("%s = %v, want %v", k, first[k], v)
		}
	}
	if lines[6]["level"] != "debug" || lines[6]["code"] != "BAD_REQUEST" {
		t.Errorf("debug line: %v", lines[6])
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("log file mode %v", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(LogDir(dir)); fi.Mode().Perm() != 0o700 {
		t.Errorf("log dir mode %v", fi.Mode().Perm())
	}
}

func TestL01_SensitiveKey(t *testing.T) {
	for _, k := range []string{"token", "ui_token", "Lease", "app_secret", "AppSecret", "pairing_code", "reissue_code",
		"text", "answer", "feedback", "reply", "reply_text", "body", "content", "message", "params", "raw_line", "Authorization"} {
		if !SensitiveKey(k) {
			t.Errorf("%q should be sensitive", k)
		}
	}
	for _, k := range []string{"ts", "level", "msg", "method", "client", "request_id", "item_id", "code", "duration_ms", "title", "conn", "err"} {
		if SensitiveKey(k) {
			t.Errorf("%q should be allowed", k)
		}
	}
}

func TestL01_SDKAdapter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sdk.log")
	log, f, err := OpenServiceLog(LogOptions{Path: path, Level: "debug"})
	if err != nil {
		t.Fatal(err)
	}
	sdk := NewSDKLogger(log, "feishu")
	ctx := context.Background()
	sdk.Debug(ctx, "req:", `{"app_secret":"`+l01Secrets["app_secret"]+`","content":"{\"text\":\"`+l01Secrets["text"]+`\"}"}`)
	sdk.Info(ctx, "connected to wss://open.feishu.cn, tenant_access_token=t-g1044ab2cdEFGHijklmnopqrstuvwxyz0123 ok")
	sdk.Warn(ctx, "Authorization: Bearer u-abcdefghijklmnop ", "retry", 3)
	sdk.Error(ctx, `send failed: {"code":99991663,"msg":"x","content":"`+l01Secrets["body"]+`","secret":"`+l01Secrets["app_secret"]+`"}`)
	sdk.Warn(ctx, `custom app tenantAccessToken cache, err:{ TenantAccessToken: "t-short1", AppSecret: "`+l01Secrets["app_secret"]+`" }`)
	sdk.Error(ctx, strings.Repeat("长", SDKLogMaxLen+100), "消息", l01Secrets["text"], "配对", l01Secrets["pairing_code"], "重新发放", l01Secrets["reissue_code"])
	f.Close()
	raw, _ := os.ReadFile(path)
	for k, v := range l01Secrets {
		if strings.Contains(string(raw), v) {
			t.Errorf("sdk log contains %s: %s", k, raw)
		}
	}
	for _, leak := range []string{"t-g1044ab2cdEFGHijklmnopqrstuvwxyz0123", "u-abcdefghijklmnop", "t-short1"} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("sdk log contains %q: %s", leak, raw)
		}
	}
	lines := readLogLines(t, path)
	if len(lines) != 5 {
		t.Fatalf("debug must be dropped; lines=%d\n%s", len(lines), raw)
	}
	if lines[0]["sdk"] != "feishu" || lines[0]["level"] != "info" || lines[0]["msg"] != "SDK 日志" {
		t.Errorf("sdk line: %v", lines[0])
	}
	if strings.Contains(lines[2]["msg"].(string), "99991663") {
		t.Errorf("unstructured SDK text retained: %v", lines[2])
	}
	if n := len([]rune(lines[4]["msg"].(string))); n > SDKLogMaxLen+10 {
		t.Errorf("sdk line not truncated: %d runes", n)
	}
}

// 按大小轮转（SPEC §15、§14.1 log.max_size_mb、log.max_files）。
func TestLogRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "logs", LogFileName)
	r, err := OpenRotatingFile(path, 100, 3)
	if err != nil {
		t.Fatal(err)
	}
	line := []byte(strings.Repeat("x", 39) + "\n") // 40 字节；每个文件放 2 行
	for i := 0; i < 10; i++ {
		if _, err := r.Write(line); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{path, path + ".1", path + ".2"} {
		fi, err := os.Stat(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if fi.Size() > 100 || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s size %d mode %v", name, fi.Size(), fi.Mode().Perm())
		}
	}
	if _, err := os.Stat(path + ".3"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("max_files exceeded: %v", err)
	}
	// 单行超过上限时照样整行写入新文件，不拆行。
	big := []byte(strings.Repeat("y", 150) + "\n")
	if _, err := r.Write(big); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != string(big) {
		t.Errorf("big line split: %q", b)
	}
	// 重新打开时接着已有大小计算。
	r.Close()
	r2, err := OpenRotatingFile(path, 100, 3)
	if err != nil {
		t.Fatal(err)
	}
	r2.Write(line)
	if b, _ := os.ReadFile(path); string(b) != string(line) {
		t.Errorf("reopen did not rotate: %q", b)
	}
	if err := r2.Purge(); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("purge left %d files", len(entries))
	}
	r2.Close()
	if _, err := r2.Write(line); !errors.Is(err, os.ErrClosed) {
		t.Errorf("write after close: %v", err)
	}
}

func TestParseLogLevel(t *testing.T) {
	for in, want := range map[string]slog.Level{"": slog.LevelInfo, "DEBUG": slog.LevelDebug, "warn": slog.LevelWarn, "error": slog.LevelError} {
		if got, err := ParseLogLevel(in); err != nil || got != want {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
	if _, err := ParseLogLevel("loud"); err == nil {
		t.Errorf("bad level accepted")
	}
	if _, _, err := OpenServiceLog(LogOptions{Path: filepath.Join(t.TempDir(), "x.log"), Level: "loud"}); err == nil {
		t.Errorf("OpenServiceLog accepted bad level")
	}
}

func TestL01_CodeResultAndGroupedBody(t *testing.T) {
	var out strings.Builder
	log := NewJSONLogger(&out, slog.LevelDebug, nil)
	log.Info("配对码已签发", "code", "012345")
	log.WithGroup("message").With("detail", "嵌套正文").Warn("消息处理失败", "detail", "打回记录")
	log.Error("处理失败", "err", errors.New("未标记的正文"))
	for _, v := range []string{"012345", "嵌套正文", "打回记录", "未标记的正文"} {
		if strings.Contains(out.String(), v) {
			t.Errorf("日志出现敏感字段 %q", v)
		}
	}
}
