package config

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/csh0101/loopback/server/internal/protocol"
)

// 用户设置的取值约束（SPEC §14.2、§9.5.1）。
const (
	OfflineAlertMinutesMin = 5
	OfflineAlertMinutesMax = 1440
	KeywordsMaxCount       = 20
	KeywordMaxRunes        = 20
)

// DigestFreqs、Retentions 是 notify.digest_freq、privacy.retention 的合法取值（SPEC §14.2）。
var (
	DigestFreqs = []string{"hourly", "daily_18"}
	Retentions  = []string{"7d", "30d", "90d", "forever"}
)

type settingKind int

const (
	kindBool settingKind = iota
	kindReadOnlyBool
	kindTime
	kindDigestFreq
	kindOfflineMinutes
	kindRetention
	kindKeywords
	kindEmoji
)

var settingKinds = map[string]settingKind{
	protocol.SettingServiceAccepting:       kindBool,
	protocol.SettingRulesMention:           kindBool,
	protocol.SettingRulesFavorite:          kindBool,
	protocol.SettingRulesTrackAgentTasks:   kindBool,
	protocol.SettingRulesQuietGroup:        kindBool,
	protocol.SettingRulesRequireReview:     kindReadOnlyBool,
	protocol.SettingNotifyReview:           kindBool,
	protocol.SettingNotifyInput:            kindBool,
	protocol.SettingNotifyFail:             kindBool,
	protocol.SettingNotifySnooze:           kindBool,
	protocol.SettingNotifyRemind24:         kindBool,
	protocol.SettingNotifyDND:              kindBool,
	protocol.SettingNotifyReply:            kindReadOnlyBool,
	protocol.SettingNotifyDNDFrom:          kindTime,
	protocol.SettingNotifyDNDTo:            kindTime,
	protocol.SettingNotifyDigest:           kindBool,
	protocol.SettingNotifyDigestFreq:       kindDigestFreq,
	protocol.SettingNotifyOfflineAlertMin:  kindOfflineMinutes,
	protocol.SettingPrivacyStoreSummary:    kindBool,
	protocol.SettingPrivacyRetention:       kindRetention,
	protocol.SettingFeishuListenGroup:      kindBool,
	protocol.SettingFeishuListenDM:         kindBool,
	protocol.SettingFeishuListenAt:         kindBool,
	protocol.SettingFeishuListenKeywordsOn: kindBool,
	protocol.SettingFeishuListenThread:     kindBool,
	protocol.SettingFeishuKeywords:         kindKeywords,
	protocol.SettingFeishuFavoriteEmoji:    kindEmoji,
	protocol.SettingFeishuDMFromOthers:     kindBool,
	protocol.SettingFeishuIncludeBotMsgs:   kindBool,
}

// validateSettings 实现 ValidateSettings（§14.2）：按键名排序逐个校验，第一个不合法的字段决定 details.field。
func validateSettings(current, changes protocol.Settings) (protocol.Settings, *protocol.Error) {
	defaults := DefaultSettings()
	merged := make(protocol.Settings, len(defaults))
	for k, v := range defaults {
		merged[k] = v
	}
	// 已存的值只保留已知且合法的键；损坏或过时的值回落到默认值，保证返回的是一份完整合法的设置。
	for k, v := range current {
		if nv, perr := checkSetting(k, v, defaults); perr == nil {
			merged[k] = nv
		}
	}

	keys := make([]string, 0, len(changes))
	for k := range changes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		v, perr := checkSetting(key, changes[key], defaults)
		if perr != nil {
			return nil, perr
		}
		merged[key] = v
	}

	// 跨字段：免打扰的开始和结束不能相同（§14.2）。
	if merged[protocol.SettingNotifyDNDFrom] == merged[protocol.SettingNotifyDNDTo] {
		field := protocol.SettingNotifyDNDFrom
		if _, changed := changes[protocol.SettingNotifyDNDTo]; changed {
			field = protocol.SettingNotifyDNDTo
		}
		return nil, protocol.BadRequest(field, "免打扰的开始和结束时间不能相同")
	}
	return merged, nil
}

// CheckSetting 校验单个设置键的值并返回规范化后的值（数字统一为 int），对应 SPEC §14.2 表格的“校验”列。
// 不检查跨字段约束（dnd_from ≠ dnd_to），整体校验用 ValidateSettings。
func CheckSetting(key string, value any) (any, *protocol.Error) {
	return checkSetting(key, value, DefaultSettings())
}

func checkSetting(key string, v any, defaults protocol.Settings) (any, *protocol.Error) {
	kind, known := settingKinds[key]
	if !known {
		return nil, protocol.BadRequest(key, "未知的设置项")
	}
	switch kind {
	case kindBool, kindReadOnlyBool:
		b, ok := v.(bool)
		if !ok {
			return nil, protocol.BadRequest(key, "必须是布尔值")
		}
		if kind == kindReadOnlyBool && b != defaults[key] {
			return nil, protocol.BadRequest(key, "该设置项只读，不能修改")
		}
		return b, nil
	case kindTime:
		s, ok := v.(string)
		if !ok || !validHHMM(s) {
			return nil, protocol.BadRequest(key, "必须是 HH:MM 格式的时间（00:00–23:59）")
		}
		return s, nil
	case kindDigestFreq:
		s, ok := v.(string)
		if !ok || !slices.Contains(DigestFreqs, s) {
			return nil, protocol.BadRequest(key, "只能是 "+strings.Join(DigestFreqs, "、"))
		}
		return s, nil
	case kindRetention:
		s, ok := v.(string)
		if !ok || !slices.Contains(Retentions, s) {
			return nil, protocol.BadRequest(key, "只能是 "+strings.Join(Retentions, "、"))
		}
		return s, nil
	case kindOfflineMinutes:
		n, ok := integer(v)
		if !ok {
			return nil, protocol.BadRequest(key, "必须是整数")
		}
		if n < OfflineAlertMinutesMin || n > OfflineAlertMinutesMax {
			return nil, protocol.BadRequest(key, fmt.Sprintf("必须在 %d–%d 之间", OfflineAlertMinutesMin, OfflineAlertMinutesMax))
		}
		return int(n), nil
	case kindKeywords:
		s, ok := v.(string)
		if !ok {
			return nil, protocol.BadRequest(key, "必须是字符串")
		}
		if msg := checkKeywords(s); msg != "" {
			return nil, protocol.BadRequest(key, msg)
		}
		return s, nil
	case kindEmoji:
		s, ok := v.(string)
		if !ok || !validEmojiType(s) {
			return nil, protocol.BadRequest(key, "必须是飞书的 emoji_type 枚举值")
		}
		return s, nil
	}
	return nil, protocol.BadRequest(key, "未知的设置项")
}

// SplitKeywords 把 feishu.keywords 按英文或中文逗号拆开、去掉首尾空白，丢弃空项（SPEC §9.5.1、§14.2）。
func SplitKeywords(s string) []string {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '，' })
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func checkKeywords(s string) string {
	if !utf8.ValidString(s) {
		return "关键词必须是合法的 UTF-8"
	}
	kws := SplitKeywords(s)
	if len(kws) > KeywordsMaxCount {
		return fmt.Sprintf("关键词最多 %d 个，现在有 %d 个", KeywordsMaxCount, len(kws))
	}
	for _, k := range kws {
		if n := utf8.RuneCountInString(k); n > KeywordMaxRunes {
			return fmt.Sprintf("关键词「%s」有 %d 个字符，每个最多 %d 个", k, n, KeywordMaxRunes)
		}
	}
	return ""
}

// 飞书表情回复枚举（区分大小写）。来源：
// https://open.feishu.cn/document/server-docs/im-v1/message-reaction/emojis-introduce
var feishuEmojiTypes = strings.Fields(`
18X 2022 ANGRY APPLAUSE AWESOMEN Alarm BEAR BEER BETRAYED BLUBBER BLUSH BOMB BULL Basketball
BeamingFace BubbleTea CAKE CALF CANDIEDHAWS CHUCKLE CLAP CLEAVER COMFORT CRAZY CRY CUCUMBER
CheckMark ClownFace Coffee ColdSweat CrossMark DIZZY DONE DROOL DROWSY DULL Delighted Drumstick
EMBARRASSED ENOUGH ERROR EYESCLOSED EatingFood FACEPALM FINGERHEART FIRECRACKER FIREWORKS
FISTBUMP FORTUNE FROWN Fire FullMoonFace GIFT GLANCE GeneralBusinessTrip GeneralDoNotDisturb
GeneralInMeetingBusy GeneralMoonRest GeneralSun GeneralTravellingCar GeneralWorkFromHome Get
GoGoGo HAMMER HAUGHTY HEADSET HEART HEARTBROKEN HIGHFIVE HUG HUSKY HappyDragon Hundred
INNOCENTSMILE JIAYI JOYFUL JubilantRabbit KISS LAUGH LGTM LIPS LOL LOOKDOWN LOVE LUCK Lemon
Loudspeaker MONEY MUSCLE MeMeMe MinusOne MoonRabbit Mooncake Movie Music NOSEPICK No OBSESSED OK
OKR OnIt OneSecond PARTY PETRIFIED POOP PRAISE PROUD PUKE Partying Pepper Pin Pumpkin
RAINBOWPUKE REDPACKET ROSE RoarForYou SALUTE SCOWL SHAKE SHHH SHOCKED SHOWOFF SHY SICK SILENT
SKULL SLAP SLEEP SLIGHT SMART SMILE SMIRK SMOOCH SMUG SOB SPEECHLESS SPITBLOOD STRIVE SWEAT
SaluteFace Shrug Sigh Snowman Soccer StatusBus StatusEnjoyLife StatusFlashOfInspiration
StatusInFlight StatusReading Status_PrivateMessage StickyRiceBalls TEARS TEASE TERROR THANKS
THINKING THUMBSUP TOASTED TONGUE TRICK TV ThanksFace ThumbsDown Trophy Typing UPPERLEFT
VRHeadset WAIL WAVE WHAT WHIMPER WINK WITTY WOW WRONGED XBLUSH XmasHat XmasTree YAWN YEAH Yes
YouAreTheBest
`)

func validEmojiType(s string) bool {
	return s == "" || slices.Contains(feishuEmojiTypes, s)
}

func validHHMM(s string) bool {
	if len(s) != 5 || s[2] != ':' {
		return false
	}
	for _, i := range []int{0, 1, 3, 4} {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	h := int(s[0]-'0')*10 + int(s[1]-'0')
	m := int(s[3]-'0')*10 + int(s[4]-'0')
	return h <= 23 && m <= 59
}

// integer 接受 json.Number（协议解码）与 Go 整数/整值浮点（内部调用）。
func integer(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		if n != math.Trunc(n) || n < math.MinInt32 || n > math.MaxInt32 {
			return 0, false
		}
		return int64(n), true
	}
	return 0, false
}
