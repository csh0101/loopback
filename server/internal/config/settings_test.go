package config

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/csh0101/loopback/server/internal/protocol"
)

// decodeSettings 按线上路径解码（数字为 json.Number）。
func decodeSettings(t *testing.T, s string) protocol.Settings {
	t.Helper()
	var out protocol.Settings
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		t.Fatalf("解码 %s：%v", s, err)
	}
	return out
}

// §14.2：默认设置本身合法，空 patch 返回完整默认设置。
func TestS14_2_DefaultsValid(t *testing.T) {
	got, perr := ValidateSettings(nil, nil)
	if perr != nil {
		t.Fatal(perr)
	}
	def := DefaultSettings()
	if def[protocol.SettingFeishuFavoriteEmoji] != "Fire" {
		t.Fatalf("O-7 默认收藏表情应为 Fire（🔥），得到 %v", def[protocol.SettingFeishuFavoriteEmoji])
	}
	if len(got) != len(def) || len(def) != len(settingKinds) {
		t.Fatalf("键数不一致：got=%d def=%d kinds=%d", len(got), len(def), len(settingKinds))
	}
	for k, v := range def {
		if got[k] != v {
			t.Fatalf("%s：%v != %v", k, got[k], v)
		}
		if _, perr := CheckSetting(k, v); perr != nil {
			t.Fatalf("默认值 %s=%v 不合法：%v", k, v, perr)
		}
	}
}

// §14.2：合法的修改合并到当前设置；返回完整设置，不修改入参。
func TestS14_2_ValidPatchMerged(t *testing.T) {
	current := DefaultSettings()
	current[protocol.SettingNotifyDigest] = true
	changes := decodeSettings(t, `{
		"service.accepting": false,
		"notify.dnd_from": "23:30", "notify.dnd_to": "07:00",
		"notify.digest_freq": "hourly",
		"notify.offline_alert_minutes": 1440,
		"privacy.retention": "forever",
		"feishu.keywords": "验收，上线, 紧急,,  发布 ",
		"feishu.favorite_emoji": "THUMBSUP",
		"rules.require_review": true,
		"notify.reply": false
	}`)
	got, perr := ValidateSettings(current, changes)
	if perr != nil {
		t.Fatal(perr)
	}
	if got[protocol.SettingServiceAccepting] != false || got[protocol.SettingNotifyDNDFrom] != "23:30" ||
		got[protocol.SettingNotifyOfflineAlertMin] != 1440 || got[protocol.SettingPrivacyRetention] != "forever" ||
		got[protocol.SettingNotifyDigest] != true || got[protocol.SettingFeishuFavoriteEmoji] != "THUMBSUP" {
		t.Fatalf("合并结果不对：%v", got)
	}
	if current[protocol.SettingServiceAccepting] != true {
		t.Fatal("不应修改 current")
	}
	if _, err := json.Marshal(got); err != nil {
		t.Fatalf("结果应可序列化：%v", err)
	}
	if kws := SplitKeywords("验收，上线, 紧急,,  发布 "); strings.Join(kws, "|") != "验收|上线|紧急|发布" {
		t.Fatalf("关键词拆分不对：%v", kws)
	}
}

// §14.2：任一字段不合法就整体拒绝，BAD_REQUEST 的 details.field 指出字段。
func TestS14_2_InvalidRejectedWithField(t *testing.T) {
	long := strings.Repeat("关", 21)
	many := strings.TrimSuffix(strings.Repeat("k,", 21), ",")
	cases := []struct {
		name, json, field string
	}{
		{"unknown_key", `{"rules.nope": true}`, "rules.nope"},
		{"bool_as_string", `{"service.accepting": "true"}`, "service.accepting"},
		{"bool_as_number", `{"notify.review": 1}`, "notify.review"},
		{"require_review_readonly", `{"rules.require_review": false}`, "rules.require_review"},
		{"notify_reply_readonly", `{"notify.reply": true}`, "notify.reply"},
		{"dnd_bad_format", `{"notify.dnd_from": "9:00"}`, "notify.dnd_from"},
		{"dnd_bad_hour", `{"notify.dnd_to": "24:00"}`, "notify.dnd_to"},
		{"dnd_bad_minute", `{"notify.dnd_to": "08:60"}`, "notify.dnd_to"},
		{"dnd_not_string", `{"notify.dnd_to": 800}`, "notify.dnd_to"},
		{"dnd_same_change_to", `{"notify.dnd_to": "22:00"}`, "notify.dnd_to"},
		{"dnd_same_change_from", `{"notify.dnd_from": "08:00"}`, "notify.dnd_from"},
		{"dnd_same_both", `{"notify.dnd_from": "10:00", "notify.dnd_to": "10:00"}`, "notify.dnd_to"},
		{"digest_freq_bad", `{"notify.digest_freq": "weekly"}`, "notify.digest_freq"},
		{"offline_small", `{"notify.offline_alert_minutes": 4}`, "notify.offline_alert_minutes"},
		{"offline_big", `{"notify.offline_alert_minutes": 1441}`, "notify.offline_alert_minutes"},
		{"offline_fraction", `{"notify.offline_alert_minutes": 30.5}`, "notify.offline_alert_minutes"},
		{"offline_string", `{"notify.offline_alert_minutes": "30"}`, "notify.offline_alert_minutes"},
		{"retention_bad", `{"privacy.retention": "1y"}`, "privacy.retention"},
		{"keywords_too_many", `{"feishu.keywords": "` + many + `"}`, "feishu.keywords"},
		{"keyword_too_long", `{"feishu.keywords": "a, ` + long + `"}`, "feishu.keywords"},
		{"keywords_not_string", `{"feishu.keywords": true}`, "feishu.keywords"},
		{"emoji_bad", `{"feishu.favorite_emoji": "👍"}`, "feishu.favorite_emoji"},
		{"emoji_space", `{"feishu.favorite_emoji": "THUMBS UP"}`, "feishu.favorite_emoji"},
		{"emoji_unknown_identifier", `{"feishu.favorite_emoji": "InventedEmoji"}`, "feishu.favorite_emoji"},
		{"emoji_digit_first", `{"feishu.favorite_emoji": "1OK"}`, "feishu.favorite_emoji"},
		{"one_bad_among_good", `{"service.accepting": false, "privacy.retention": "1y", "notify.review": false}`, "privacy.retention"},
	}
	current := DefaultSettings()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, perr := ValidateSettings(current, decodeSettings(t, c.json))
			if perr == nil {
				t.Fatalf("期望拒绝，实际 %v", got)
			}
			if got != nil {
				t.Fatal("拒绝时不应返回设置")
			}
			if perr.Code != protocol.CodeBadRequest || perr.Details[protocol.DetailField] != c.field {
				t.Fatalf("期望 BAD_REQUEST(field=%s)，实际 %s %v", c.field, perr.Code, perr.Details)
			}
		})
	}
}

// §14.2：边界值合法；关键词恰好 20 个、每个 20 字符可以接受；空关键词与空表情（尚未挑定）可以接受。
func TestS14_2_Boundaries(t *testing.T) {
	twenty := strings.TrimSuffix(strings.Repeat(strings.Repeat("词", 20)+",", 20), ",")
	for _, js := range []string{
		`{"notify.offline_alert_minutes": 5}`,
		`{"notify.offline_alert_minutes": 1440}`,
		`{"notify.dnd_from": "00:00", "notify.dnd_to": "23:59"}`,
		`{"feishu.keywords": "` + twenty + `"}`,
		`{"feishu.keywords": ""}`,
		`{"feishu.favorite_emoji": ""}`,
		`{"feishu.favorite_emoji": "OnIt"}`,
		`{"feishu.favorite_emoji": "18X"}`,
		`{"notify.digest_freq": "daily_18"}`,
		`{"privacy.retention": "7d"}`,
	} {
		if _, perr := ValidateSettings(nil, decodeSettings(t, js)); perr != nil {
			t.Fatalf("%s 应合法：%v", js, perr)
		}
	}
	// Go 内部调用的整数类型也接受，并规范化为 int。
	got, perr := ValidateSettings(nil, protocol.Settings{protocol.SettingNotifyOfflineAlertMin: int64(60)})
	if perr != nil || got[protocol.SettingNotifyOfflineAlertMin] != 60 {
		t.Fatalf("int64 应接受并规范化：%v %v", got, perr)
	}
}

// §14.2：已存的设置里有损坏或未知的值时回落到默认值，返回的仍是完整合法的设置。
func TestS14_2_CorruptCurrentFallsBack(t *testing.T) {
	current := protocol.Settings{
		protocol.SettingNotifyDNDFrom:      []any{"x"},
		protocol.SettingPrivacyRetention:   "1y",
		protocol.SettingRulesRequireReview: false,
		"legacy.key":                       true,
		protocol.SettingNotifyDigest:       true,
	}
	got, perr := ValidateSettings(current, nil)
	if perr != nil {
		t.Fatal(perr)
	}
	if got[protocol.SettingNotifyDNDFrom] != "22:00" || got[protocol.SettingPrivacyRetention] != "30d" ||
		got[protocol.SettingRulesRequireReview] != true || got[protocol.SettingNotifyDigest] != true {
		t.Fatalf("回落不对：%v", got)
	}
	if _, ok := got["legacy.key"]; ok {
		t.Fatal("未知键不应保留")
	}
}

// §14.2：已存的 dnd_from 与 dnd_to 相同（旧版本写入）时，合并结果仍需满足跨字段约束。
func TestS14_2_StoredEqualDNDRequiresRepair(t *testing.T) {
	current := DefaultSettings()
	current[protocol.SettingNotifyDNDFrom] = "22:00"
	current[protocol.SettingNotifyDNDTo] = "22:00"
	if _, perr := ValidateSettings(current, protocol.Settings{protocol.SettingNotifyReview: false}); perr == nil || perr.Details[protocol.DetailField] != protocol.SettingNotifyDNDFrom {
		t.Fatalf("必须拒绝仍不合法的合并结果：%v", perr)
	}
	if _, perr := ValidateSettings(current, protocol.Settings{protocol.SettingNotifyDNDTo: "07:00"}); perr != nil {
		t.Fatalf("修正结束时间应通过：%v", perr)
	}
	_, perr := ValidateSettings(current, protocol.Settings{protocol.SettingNotifyDNDFrom: "22:00"})
	if perr == nil || perr.Details[protocol.DetailField] != protocol.SettingNotifyDNDFrom {
		t.Fatalf("涉及免打扰时间且仍相同时应拒绝：%v", perr)
	}
}
