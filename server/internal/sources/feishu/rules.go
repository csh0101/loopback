package feishu

import (
	"regexp"
	"strings"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/sources"
)

var feishuPairingDigits = regexp.MustCompile("^[0-9]{6}$")

func feishuFold(s string) string {
	return strings.ToLower(strings.Map(func(r rune) rune {
		if r >= '！' && r <= '～' {
			return r - 0xfee0
		}
		if r == '　' {
			return ' '
		}
		return r
	}, s))
}

// Decide applies the generation rules before the transactional deduplication step.
func Decide(m sources.InboundMessage, s RuleSettings) Decision {
	drop := Decision{Action: ActionDrop}
	if s.Paused || s.Unconfigured {
		return drop
	}
	if m.Trigger == sources.TriggerReaction {
		if s.OwnerOpenID != "" && s.RulesFavorite && m.EventActorID == s.OwnerOpenID && s.FavoriteEmoji != "" && m.EmojiType == s.FavoriteEmoji {
			return Decision{ActionFetchFav, protocol.TrustOwner, "收藏"}
		}
		return drop
	}
	if (m.SenderType == sources.SenderBot && !s.IncludeBotMessages) || (m.IsThreadReply && !s.ListenThread) {
		return drop
	}
	if m.ChatType == sources.ChatP2P {
		if s.PairingActive && m.SenderType == sources.SenderUser && feishuPairingDigits.MatchString(strings.TrimSpace(m.Text)) {
			return Decision{Action: ActionPairing}
		}
		if !s.ListenDM {
			return drop
		}
		if s.OwnerOpenID != "" && m.MessageSenderID == s.OwnerOpenID {
			if s.RulesFavorite {
				return Decision{ActionCreate, protocol.TrustOwner, "私聊转给回环"}
			}
		} else if s.DMFromOthers {
			return Decision{ActionCreate, protocol.TrustThirdParty, "私聊"}
		}
		return drop
	}
	if m.ChatType != sources.ChatGroup || !s.ListenGroup {
		return drop
	}
	if s.RulesMention && s.ListenAt && s.OwnerOpenID != "" && m.MentionsOwner {
		return Decision{ActionCreate, protocol.TrustThirdParty, "@我"}
	}
	if s.KeywordsEnabled {
		body := feishuFold(m.Text)
		for _, entry := range s.Keywords {
			for _, kw := range config.SplitKeywords(entry) {
				if kw != "" && strings.Contains(body, feishuFold(kw)) {
					return Decision{ActionCreate, protocol.TrustThirdParty, "关键词"}
				}
			}
		}
	}
	if s.RulesQuietGroup {
		return Decision{Action: ActionIndexOnly}
	}
	return drop
}
