package config

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// staticEnv 建一个隔离的数据目录，可选写入 config.toml，返回 Env 与 data_dir。
func staticEnv(t *testing.T, toml string, extra map[string]string) (Env, string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "p04-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	if toml != "" {
		if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte(toml), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := map[string]string{
		EnvDataDir:   dir,
		EnvSocket:    filepath.Join(dir, "s"),
		EnvConfigDir: filepath.Join(dir, "cfg"),
	}
	for k, v := range extra {
		m[k] = v
	}
	return Env{Getenv: envFromMap(m), UID: os.Getuid()}, dir
}

// §14.1：没有 config.toml 时全部取默认值，且默认值本身合法。
func TestS14_1_DefaultsWithoutFile(t *testing.T) {
	env, dir := staticEnv(t, "", nil)
	st, cerr := Load(env)
	if cerr != nil {
		t.Fatalf("意外错误：%v", cerr)
	}
	want := Static{
		UIBundleID:                    "dev.loopback.app",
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
	want.Paths = st.Paths
	if st != want {
		t.Fatalf("应等于默认值：\n%+v\n%+v", st, want)
	}
	if st.Paths.DataDir != dir || st.Paths.Socket != filepath.Join(dir, "s") {
		t.Fatalf("路径不对：%+v", st.Paths)
	}
	if cerr := ValidateStatic(Defaults()); cerr != nil {
		t.Fatalf("默认值应合法：%v", cerr)
	}
}

// §14.1 优先级：环境变量 > config.toml > 默认值。
func TestS14_1_Precedence(t *testing.T) {
	toml := `
[log]
level = "debug"
max_files = 9

[rpc]
wait_max_seconds = 60

[ui]
bundle_id = "dev.loopback.app.test"
`
	env, _ := staticEnv(t, toml, nil)
	st, cerr := Load(env)
	if cerr != nil {
		t.Fatal(cerr)
	}
	if st.LogLevel != "debug" || st.LogMaxFiles != 9 || st.RPCWaitMaxSeconds != 60 || st.UIBundleID != "dev.loopback.app.test" {
		t.Fatalf("config.toml 应覆盖默认值：%+v", st)
	}
	if st.LogMaxSizeMB != 10 || st.UndoWindowMS != 8000 {
		t.Fatalf("未写的键应保持默认值：%+v", st)
	}

	env, _ = staticEnv(t, toml, map[string]string{EnvLogLevel: "warn"})
	st, cerr = Load(env)
	if cerr != nil {
		t.Fatal(cerr)
	}
	if st.LogLevel != "warn" {
		t.Fatalf("环境变量应覆盖 config.toml：%s", st.LogLevel)
	}

	env, _ = staticEnv(t, "", map[string]string{EnvLogLevel: "error"})
	if st, _ = Load(env); st.LogLevel != "error" {
		t.Fatalf("环境变量应覆盖默认值：%s", st.LogLevel)
	}
	// 空的环境变量等同未设置。
	env, _ = staticEnv(t, toml, map[string]string{EnvLogLevel: ""})
	if st, _ = Load(env); st.LogLevel != "debug" {
		t.Fatalf("空环境变量应视为未设置：%s", st.LogLevel)
	}
}

// §14.1：config.toml 写全部键（取边界值）都能加载；点分键与表写法等价。
func TestS14_1_AllKeysAccepted(t *testing.T) {
	toml := `
ui.bundle_id = "x.y"
log = { level = "error", max_size_mb = 1, max_files = 1 }
[rpc]
max_line_bytes = 16777216
wait_max_seconds = 3600
subscriber_buffer = 100000
[agent]
offline_after_seconds = 30
[clients]
pending_ttl_hours = 720
[artifacts]
max_file_bytes = 1
max_files_per_submit = 100
max_total_bytes_per_submit = 1
max_pending_bytes_per_client = 1
chunk_bytes = 786432
[undo]
window_ms = 60000
[feishu]
backfill_max_hours = 0
backfill_max_per_chat = 1000
[folo]
sync_interval_seconds = 60
request_timeout_seconds = 5
sync_page_size = 1
max_sync_pages = 1
[research]
max_sources_per_task = 1
[rate]
per_client_rps = 1
burst = 1
[clock]
tick_seconds = 30
wake_catchup_seconds = 30
`
	env, _ := staticEnv(t, toml, nil)
	st, cerr := Load(env)
	if cerr != nil {
		t.Fatal(cerr)
	}
	want := Static{Paths: st.Paths, UIBundleID: "x.y", LogLevel: "error", LogMaxSizeMB: 1, LogMaxFiles: 1,
		RPCMaxLineBytes: 16777216, RPCWaitMaxSeconds: 3600, RPCSubscriberBuffer: 100000,
		AgentOfflineAfterSeconds: 30, ClientsPendingTTLHours: 720, ArtifactsMaxFileBytes: 1,
		ArtifactsMaxFilesPerSubmit: 100, ArtifactsMaxTotalBytesSubmit: 1, ArtifactsMaxPendingBytesPerCl: 1,
		ArtifactsChunkBytes: 786432, UndoWindowMS: 60000, FeishuBackfillMaxHours: 0, FeishuBackfillMaxPerChat: 1000,
		FoloSyncIntervalSeconds: 60, FoloRequestTimeoutSeconds: 5, FoloSyncPageSize: 1, FoloMaxSyncPages: 1, ResearchMaxSourcesPerTask: 1,
		RatePerClientRPS: 1, RateBurst: 1, ClockTickSeconds: 30, ClockWakeCatchupSeconds: 30}
	if st != want {
		t.Fatalf("全部静态键：got %+v want %+v", st, want)
	}
}

// §14.1、§16 F8：不合法的配置返回指明键和原因的 ConfigError；Static 回落到默认值并保留路径，供降级模式使用。
func TestS14_1_InvalidKeys(t *testing.T) {
	cases := []struct {
		name, toml string
		env        map[string]string
		key        string
	}{
		{"parse_error", "[log\nlevel=", nil, KeyConfigFile},
		{"unknown_key", "[log]\nlevle = \"info\"", nil, "log.levle"},
		{"empty_value_table", "log.max_files = {}", nil, "log.max_files"},
		{"unknown_table", "[nope]\nx = 1", nil, "nope.x"},
		{"paths_in_file", "[paths]\nsocket = \"/tmp/s.sock\"", nil, KeySocket},
		{"paths_data_dir_in_file", "paths.data_dir = \"/tmp/x\"", nil, KeyDataDir},
		{"bad_level_file", "[log]\nlevel = \"verbose\"", nil, KeyLogLevel},
		{"bad_level_env", "", map[string]string{EnvLogLevel: "INFO"}, KeyLogLevel},
		{"bad_level_env_overrides_good_file", "[log]\nlevel = \"debug\"", map[string]string{EnvLogLevel: "trace"}, KeyLogLevel},
		{"level_not_string", "[log]\nlevel = 1", nil, KeyLogLevel},
		{"bundle_not_string", "[ui]\nbundle_id = true", nil, KeyUIBundleID},
		{"bundle_empty", "[ui]\nbundle_id = \"\"", nil, KeyUIBundleID},
		{"int_as_string", "[rpc]\nwait_max_seconds = \"60\"", nil, "rpc.wait_max_seconds"},
		{"int_as_float", "[rpc]\nwait_max_seconds = 60.0", nil, "rpc.wait_max_seconds"},
		{"max_size_zero", "[log]\nmax_size_mb = 0", nil, "log.max_size_mb"},
		{"max_files_negative", "[log]\nmax_files = -1", nil, "log.max_files"},
		{"line_too_small", "[rpc]\nmax_line_bytes = 65535", nil, "rpc.max_line_bytes"},
		{"line_too_big", "[rpc]\nmax_line_bytes = 16777217", nil, "rpc.max_line_bytes"},
		{"wait_zero", "[rpc]\nwait_max_seconds = 0", nil, "rpc.wait_max_seconds"},
		{"wait_big", "[rpc]\nwait_max_seconds = 3601", nil, "rpc.wait_max_seconds"},
		{"buffer_small", "[rpc]\nsubscriber_buffer = 99", nil, "rpc.subscriber_buffer"},
		{"buffer_big", "[rpc]\nsubscriber_buffer = 100001", nil, "rpc.subscriber_buffer"},
		{"offline_small", "[agent]\noffline_after_seconds = 29", nil, "agent.offline_after_seconds"},
		{"offline_big", "[agent]\noffline_after_seconds = 86401", nil, "agent.offline_after_seconds"},
		{"ttl_small", "[clients]\npending_ttl_hours = 0", nil, "clients.pending_ttl_hours"},
		{"ttl_big", "[clients]\npending_ttl_hours = 721", nil, "clients.pending_ttl_hours"},
		{"file_bytes_zero", "[artifacts]\nmax_file_bytes = 0", nil, "artifacts.max_file_bytes"},
		{"files_per_submit_big", "[artifacts]\nmax_files_per_submit = 101", nil, "artifacts.max_files_per_submit"},
		{"total_less_than_file", "[artifacts]\nmax_file_bytes = 200\nmax_total_bytes_per_submit = 100\nmax_pending_bytes_per_client = 1000", nil, "artifacts.max_total_bytes_per_submit"},
		{"pending_less_than_total", "[artifacts]\nmax_pending_bytes_per_client = 314572799", nil, "artifacts.max_pending_bytes_per_client"},
		{"chunk_small", "[artifacts]\nchunk_bytes = 4095", nil, "artifacts.chunk_bytes"},
		{"chunk_big", "[artifacts]\nchunk_bytes = 786433", nil, "artifacts.chunk_bytes"},
		{"chunk_line_overflow", "[artifacts]\nchunk_bytes = 786432", nil, "artifacts.chunk_bytes"},
		{"chunk_line_overflow_small_line", "[rpc]\nmax_line_bytes = 65536\n[artifacts]\nchunk_bytes = 50000", nil, "artifacts.chunk_bytes"},
		{"undo_small", "[undo]\nwindow_ms = 999", nil, "undo.window_ms"},
		{"undo_big", "[undo]\nwindow_ms = 60001", nil, "undo.window_ms"},
		{"backfill_hours_neg", "[feishu]\nbackfill_max_hours = -1", nil, "feishu.backfill_max_hours"},
		{"backfill_hours_big", "[feishu]\nbackfill_max_hours = 169", nil, "feishu.backfill_max_hours"},
		{"backfill_chat_big", "[feishu]\nbackfill_max_per_chat = 1001", nil, "feishu.backfill_max_per_chat"},
		{"folo_interval_small", "[folo]\nsync_interval_seconds = 59", nil, "folo.sync_interval_seconds"},
		{"folo_interval_big", "[folo]\nsync_interval_seconds = 86401", nil, "folo.sync_interval_seconds"},
		{"folo_timeout_small", "[folo]\nrequest_timeout_seconds = 4", nil, "folo.request_timeout_seconds"},
		{"folo_page_size_zero", "[folo]\nsync_page_size = 0", nil, "folo.sync_page_size"},
		{"folo_pages_big", "[folo]\nmax_sync_pages = 101", nil, "folo.max_sync_pages"},
		{"research_sources_big", "[research]\nmax_sources_per_task = 201", nil, "research.max_sources_per_task"},
		{"rps_zero", "[rate]\nper_client_rps = 0", nil, "rate.per_client_rps"},
		{"burst_zero", "[rate]\nburst = 0", nil, "rate.burst"},
		{"tick_zero", "[clock]\ntick_seconds = 0", nil, "clock.tick_seconds"},
		{"tick_big", "[clock]\ntick_seconds = 31", nil, "clock.tick_seconds"},
		{"catchup_less_than_tick", "[clock]\ntick_seconds = 20\nwake_catchup_seconds = 19", nil, "clock.wake_catchup_seconds"},
		{"catchup_less_than_default_tick", "[clock]\nwake_catchup_seconds = 4", nil, "clock.wake_catchup_seconds"},
		{"duplicate_quoted_and_table", "\"log.level\" = \"debug\"\n[log]\nlevel = \"error\"", nil, KeyLogLevel},
		{"catchup_overflow", "[clock]\nwake_catchup_seconds = 9223372036854775807", nil, "clock.wake_catchup_seconds"},
		{"max_size_overflow", "[log]\nmax_size_mb = 9223372036854775807", nil, "log.max_size_mb"},
		{"huge_int", "[artifacts]\nmax_files_per_submit = 9223372036854775807", nil, "artifacts.max_files_per_submit"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env, dir := staticEnv(t, c.toml, c.env)
			st, cerr := Load(env)
			if cerr == nil {
				t.Fatalf("期望 %s 配置错误，实际成功：%+v", c.key, st)
			}
			if cerr.Key != c.key || cerr.Reason == "" {
				t.Fatalf("期望键 %s，实际 %s（%s）", c.key, cerr.Key, cerr.Reason)
			}
			if !strings.Contains(cerr.Error(), c.key) {
				t.Fatalf("错误信息应包含键名：%s", cerr.Error())
			}
			want := Defaults()
			want.Paths = st.Paths
			if st != want {
				t.Fatalf("出错时应回落到默认值：%+v", st)
			}
			if st.Paths.DataDir != dir {
				t.Fatalf("出错时仍应给出路径：%+v", st.Paths)
			}
		})
	}
}

// §14.1：config.toml 是目录等无法读取时，报 config.toml 键。
func TestS14_1_UnreadableFile(t *testing.T) {
	env, dir := staticEnv(t, "", nil)
	if err := os.Mkdir(filepath.Join(dir, ConfigFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, cerr := Load(env); cerr == nil || cerr.Key != KeyConfigFile {
		t.Fatalf("期望 config.toml 错误，实际 %v", cerr)
	}
}

// §14.1：Load 的路径与 ResolvePaths 一致；路径错误优先于 config.toml 的内容。
func TestS14_1_PathErrorFirst(t *testing.T) {
	env := Env{Getenv: envFromMap(map[string]string{EnvDataDir: "relative"}), Home: t.TempDir(), UID: os.Getuid()}
	st, cerr := Load(env)
	if cerr == nil || cerr.Key != KeyDataDir {
		t.Fatalf("期望 paths.data_dir 错误，实际 %v", cerr)
	}
	if st.Paths.DataDir != "" {
		t.Fatalf("data_dir 非法时不应给出 data_dir：%+v", st.Paths)
	}
}

// §14.1：Base64Len 的计算。
func TestS14_1_Base64Len(t *testing.T) {
	for n, want := range map[int64]int64{0: 0, 1: 4, 2: 4, 3: 4, 4: 8, 524288: 699052, 786432: 1048576} {
		if got := Base64Len(n); got != want {
			t.Fatalf("Base64Len(%d)=%d want %d", n, got, want)
		}
	}
}

func TestS14_1_ShadowedLogLevel(t *testing.T) {
	env, _ := staticEnv(t, "log.level = 123", map[string]string{EnvLogLevel: "warn"})
	st, err := Load(env)
	if err != nil || st.LogLevel != "warn" {
		t.Fatalf("level=%q error=%v", st.LogLevel, err)
	}
}

func TestF8_ConfigFIFO(t *testing.T) {
	env, dir := staticEnv(t, "", nil)
	if err := syscall.Mkfifo(filepath.Join(dir, ConfigFile), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(env); err == nil || err.Key != KeyConfigFile {
		t.Fatalf("error=%v", err)
	}
}

func TestS14_1_ChunkLineBoundary(t *testing.T) {
	s := Defaults()
	s.RPCMaxLineBytes = 65536
	s.ArtifactsChunkBytes = 46080 // 61440 base64 bytes and 4096 envelope bytes
	if err := ValidateStatic(s); err != nil {
		t.Fatal(err)
	}
	s.ArtifactsChunkBytes++
	if err := ValidateStatic(s); err == nil || err.Key != "artifacts.chunk_bytes" {
		t.Fatalf("err=%v", err)
	}
}
func TestS14_1_RateBeyondInt32(t *testing.T) {
	env, _ := staticEnv(t, "rate.burst = 2147483648", nil)
	s, err := Load(env)
	if err != nil || s.RateBurst != 2147483648 {
		t.Fatalf("burst=%d err=%v", s.RateBurst, err)
	}
}
