package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/platform"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/sources"
	"github.com/csh0101/loopback/server/internal/store"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

type feishuTestSecrets struct {
	mu          sync.Mutex
	value       string
	writes      int
	unavailable bool
	beforeSet   func() error
}

func (s *feishuTestSecrets) Get(context.Context, string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unavailable {
		return "", platform.ErrSecretUnavailable
	}
	if s.value == "" {
		return "", platform.ErrSecretNotFound
	}
	return s.value, nil
}
func (s *feishuTestSecrets) Set(_ context.Context, _ string, value string) error {
	if s.beforeSet != nil {
		if err := s.beforeSet(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.value = value
	s.writes++
	s.unavailable = false
	return nil
}
func (s *feishuTestSecrets) Delete(context.Context, string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.value = ""
	return nil
}

func feishuTestFixture(t *testing.T, provider http.HandlerFunc, beforeCommit func() error) (*Adapter, *feishuTestSecrets, string) {
	t.Helper()
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "loopback.db")
	st, err := store.Open(ctx, store.Options{Path: db, BackupDir: filepath.Join(filepath.Dir(db), "backups"), BeforeCommit: beforeCommit})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	c := core.New(core.Deps{Store: st, Config: config.Defaults(), Clock: core.NewFakeClock(time.Unix(1700000000, 0), time.UTC)})
	if _, err = c.Write(ctx, func(tx store.WriteTx) error { return c.Sources.EnsureBuiltin(ctx, tx) }); err != nil {
		t.Fatal(err)
	}
	tls := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if provider != nil {
			provider(w, r)
			return
		}
		http.Error(w, "unexpected stub request", http.StatusNotFound)
	}))
	t.Cleanup(tls.Close)
	secrets := &feishuTestSecrets{}
	a := New(Options{Core: c, Secrets: secrets, HTTP: tls.Client(), BaseURL: tls.URL})
	t.Cleanup(func() {
		_ = a.Stop()
		if a.pairingTimer != nil {
			a.pairingTimer.Stop()
		}
	})
	secret := "fixture-secret-never-persist"
	req := &protocol.FeishuConfigureParams{AppID: "cli_mock", AppSecret: &secret, MutationParams: protocol.MutationParams{RequestID: "configure-1"}}
	first, err := a.ConfigureResult(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.ConfigureResult(ctx, req)
	if err != nil || *first != *second || secrets.writes != 1 {
		t.Fatalf("bad configure replay: %v, writes %d", err, secrets.writes)
	}
	return a, secrets, db
}

func feishuTestMessage(a *Adapter, id string) feishuEvent {
	return feishuEvent{InboundMessage: sources.InboundMessage{
		RefKey: id, ChatID: "oc_test", ChatType: sources.ChatGroup, ChatLabel: "工程组", MessageSenderID: "ou_other", MessageSenderLabel: "其他人",
		SenderType: sources.SenderUser, EventActorID: "ou_other", Trigger: sources.TriggerMessage, At: a.opts.Core.Clock.Now(),
	}}
}

func feishuTestItems(t *testing.T, a *Adapter) []*store.Item {
	t.Helper()
	var items []*store.Item
	if err := a.opts.Core.Store.Read(context.Background(), func(tx store.ReadTx) error {
		var err error
		items, err = tx.ListItems(store.ItemQuery{})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return items
}

func TestP16R01Rules(t *testing.T) {
	base := RuleSettings{OwnerOpenID: "owner", RulesMention: true, RulesFavorite: true, RulesQuietGroup: true, ListenGroup: true, ListenDM: true, ListenAt: true,
		KeywordsEnabled: true, Keywords: []string{"上线，URGENT,验收"}, FavoriteEmoji: "Fire"}
	group := sources.InboundMessage{ChatType: sources.ChatGroup, SenderType: sources.SenderUser, Trigger: sources.TriggerMessage, MessageSenderID: "other"}
	dm := group
	dm.ChatType = sources.ChatP2P
	ownerDM := dm
	ownerDM.MessageSenderID = "owner"
	mention := group
	mention.MentionsOwner = true
	keyword := group
	keyword.Text = "ＵｒＧｅＮＴ"
	atAndKeyword := keyword
	atAndKeyword.MentionsOwner = true
	thread := keyword
	thread.IsThreadReply = true
	bot := keyword
	bot.SenderType = sources.SenderBot
	favorite := group
	favorite.Trigger, favorite.EventActorID, favorite.EmojiType = sources.TriggerReaction, "owner", "Fire"
	otherReaction, otherEmoji := favorite, favorite
	otherReaction.EventActorID = "other"
	otherEmoji.EmojiType = "FIRE"
	pairing := dm
	pairing.Text = " 123456\t"
	for _, tc := range []struct {
		name      string
		message   sources.InboundMessage
		customize func(*RuleSettings)
		want      Decision
	}{
		{"owner dm", ownerDM, nil, Decision{ActionCreate, protocol.TrustOwner, "私聊转给回环"}},
		{"foreign dm", dm, nil, Decision{Action: ActionDrop}},
		{"allow foreign dm", dm, func(s *RuleSettings) { s.DMFromOthers = true }, Decision{ActionCreate, protocol.TrustThirdParty, "私聊"}},
		{"dm before listen", ownerDM, func(s *RuleSettings) { s.ListenDM = false }, Decision{Action: ActionDrop}},
		{"mention", mention, nil, Decision{ActionCreate, protocol.TrustThirdParty, "@我"}},
		{"keyword case and width", keyword, nil, Decision{ActionCreate, protocol.TrustThirdParty, "关键词"}},
		{"mention before keyword", atAndKeyword, nil, Decision{ActionCreate, protocol.TrustThirdParty, "@我"}},
		{"quiet", group, nil, Decision{Action: ActionIndexOnly}},
		{"skip quiet", group, func(s *RuleSettings) { s.RulesQuietGroup = false }, Decision{Action: ActionDrop}},
		{"thread disabled", thread, nil, Decision{Action: ActionDrop}},
		{"thread enabled", thread, func(s *RuleSettings) { s.ListenThread = true }, Decision{ActionCreate, protocol.TrustThirdParty, "关键词"}},
		{"bot disabled", bot, nil, Decision{Action: ActionDrop}},
		{"bot enabled", bot, func(s *RuleSettings) { s.IncludeBotMessages = true }, Decision{ActionCreate, protocol.TrustThirdParty, "关键词"}},
		{"favorite current owner", favorite, func(s *RuleSettings) { s.ListenGroup, s.ListenDM, s.ListenAt = false, false, false }, Decision{ActionFetchFav, protocol.TrustOwner, "收藏"}},
		{"foreign reaction", otherReaction, nil, Decision{Action: ActionDrop}},
		{"case sensitive emoji", otherEmoji, nil, Decision{Action: ActionDrop}},
		{"active pairing ignores dm listen", pairing, func(s *RuleSettings) { s.PairingActive = true; s.ListenDM = false }, Decision{Action: ActionPairing}},
		{"unbound", mention, func(s *RuleSettings) { s.OwnerOpenID = "" }, Decision{Action: ActionIndexOnly}},
		{"paused", keyword, func(s *RuleSettings) { s.Paused = true }, Decision{Action: ActionDrop}},
		{"unconfigured", favorite, func(s *RuleSettings) { s.Unconfigured = true }, Decision{Action: ActionDrop}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rules := base
			if tc.customize != nil {
				tc.customize(&rules)
			}
			if got := Decide(tc.message, rules); got != tc.want {
				t.Fatalf("got %+v want %+v", got, tc.want)
			}
		})
	}
}

func TestP16R03R05InboundPrivacy(t *testing.T) {
	a, _, db := feishuTestFixture(t, nil, nil)
	ctx := context.Background()
	event := feishuTestMessage(a, "om_long")
	event.Text = "@_user_1 @MockBot 紧急\x01" + strings.Repeat("长", 350) + "XX_UNTRUSTED_TAIL\nsecond line"
	session := &feishuSession{adapter: a}
	if err := a.feishuInbound(ctx, session, event, "MockBot"); err != nil {
		t.Fatal(err)
	}
	items := feishuTestItems(t, a)
	if len(items) != 1 {
		t.Fatalf("items = %d", len(items))
	}
	item := items[0]
	if len([]rune(item.Title)) != 60 || len([]rune(item.Summary)) != 280 || !strings.HasPrefix(item.Title, "紧急") ||
		item.Origin.Trust != protocol.TrustThirdParty || item.Origin.ContentTrust != protocol.ContentTrustThirdParty {
		t.Fatalf("incorrect truncation or trust: %+v", item)
	}
	c := a.opts.Core
	if _, err := c.Write(ctx, func(tx store.WriteTx) error {
		settings, err := tx.Settings()
		if err != nil {
			return err
		}
		settings[protocol.SettingPrivacyStoreSummary] = false
		return tx.PutSettings(settings)
	}); err != nil {
		t.Fatal(err)
	}
	event.RefKey = "om_lines"
	event.Text = "@_user_5 \t验收\r\n正文"
	if err := a.feishuInbound(ctx, session, event, "MockBot"); err != nil {
		t.Fatal(err)
	}
	item = feishuTestItems(t, a)[1]
	if item.Title != "验收" || item.Summary != "" {
		t.Fatalf("title=%q summary=%q", item.Title, item.Summary)
	}
	if got := feishuPlainText("post", `{"zh_cn":{"title":"标题","content":[[{"tag":"text","text":"A"},{"tag":"at","user_id":"all"},{"tag":"img"}],[{"tag":"a","text":"B"}]]}}`); got != "标题\nA[图片]\nB" {
		t.Fatalf("post=%q", got)
	}
	if got := feishuPlainText("file", `{"file_name":"../交付.md"}`); got != "[文件] 交付.md" {
		t.Fatalf("file=%q", got)
	}
	feishuTestNoMarkers(t, a, db, "XX_UNTRUSTED_TAIL", "fixture-secret-never-persist")
}

func feishuTestNoMarkers(t *testing.T, a *Adapter, db string, markers ...string) {
	t.Helper()
	for _, path := range []string{db, db + "-wal"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, needle := range markers {
			if bytes.Contains(data, []byte(needle)) {
				t.Fatalf("sensitive marker found in %s", filepath.Base(path))
			}
		}
	}
	if err := a.opts.Core.Store.Read(context.Background(), func(tx store.ReadTx) error {
		p := &protocol.DataExportParams{}
		for {
			res, err := a.opts.Core.DataLife.Export(context.Background(), tx, p)
			if err != nil {
				return err
			}
			for _, needle := range markers {
				if strings.Contains(res.Chunk, needle) {
					t.Fatal("sensitive marker found in export")
				}
			}
			if res.Next == nil {
				return nil
			}
			p.Cursor = res.Next
		}
	}); err != nil {
		t.Fatal(err)
	}
}

func TestP16R01PairingAndFavorites(t *testing.T) {
	provider := func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"fixture-token-never-persist","expire":7200}`)
		case "/open-apis/im/v1/messages/om_fav":
			fmt.Fprint(w, `{"code":0,"data":{"items":[{"message_id":"om_fav","chat_id":"oc_test","message_position":"42","msg_type":"text","create_time":"1699999998000","sender":{"id":"ou_author","sender_name":"原作者","sender_type":"user"},"body":{"content":"{\"text\":\"收藏的原文\"}"}}]}}`)
		case "/open-apis/im/v1/chats/oc_test":
			fmt.Fprint(w, `{"code":0,"data":{"name":"原群"}}`)
		default:
			http.Error(w, "fixture denied", 404)
		}
	}
	a, _, db := feishuTestFixture(t, provider, nil)
	ctx := context.Background()
	session, err := a.feishuCredentials(ctx, "cli_mock")
	if err != nil {
		t.Fatal(err)
	}
	dm := feishuTestMessage(a, "")
	dm.ChatType = sources.ChatP2P
	dm.MessageSenderID, dm.MessageSenderLabel = "ou_first", "第一个用户"
	attempt := func(id, text string) {
		t.Helper()
		dm.RefKey, dm.Text = id, text
		if err := a.feishuInbound(ctx, session, dm, ""); err != nil {
			t.Fatal(err)
		}
	}
	code, err := a.PairingCode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wrong := "000000"
	if wrong == code.Code {
		wrong = "000001"
	}
	for i := 0; i < PairingMaxFailures; i++ {
		id := fmt.Sprintf("om_wrong%d", i)
		attempt(id, wrong)
		if i < PairingMaxFailures-1 {
			attempt(id, wrong)
			if a.pairing.failures != i+1 {
				t.Fatal("duplicate attempt consumed an extra try")
			}
		}
	}
	if a.pairing.code != "" {
		t.Fatal("fifth failed attempt did not invalidate code")
	}
	first, err := a.PairingCode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	attempt("om_pair", first.Code)
	attempt("om_pair", first.Code)
	src, err := a.feishuReadSource(ctx)
	if err != nil || src.Config["owner_open_id"] != "ou_first" {
		t.Fatalf("first binding: %+v %v", src, err)
	}
	second, err := a.PairingCode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dm.MessageSenderID, dm.MessageSenderLabel = "ou_next", "下一位用户"
	attempt("om_replace", second.Code)
	src, err = a.feishuReadSource(ctx)
	if err != nil || src.Config["owner_open_id"] != "ou_first" || src.Config["pending_owner_open_id"] != "ou_next" {
		t.Fatalf("candidate: %+v %v", src, err)
	}
	accept := true
	params := &protocol.FeishuConfirmOwnerParams{OpenID: "ou_next", Accept: &accept, MutationParams: protocol.MutationParams{RequestID: "confirm-1"}}
	if err := a.ConfirmOwner(ctx, params); err != nil {
		t.Fatal(err)
	}
	if err := a.ConfirmOwner(ctx, params); err != nil {
		t.Fatalf("confirmation replay: %v", err)
	}
	for _, id := range []string{"om_fav", "om_fetch_failure"} {
		reaction := feishuTestMessage(a, id)
		reaction.Trigger, reaction.EmojiType, reaction.EventActorID = sources.TriggerReaction, "Fire", "ou_next"
		if err := a.feishuInbound(ctx, session, reaction, ""); err != nil {
			t.Fatal(err)
		}
		if err := a.feishuInbound(ctx, session, reaction, ""); err != nil {
			t.Fatal(err)
		}
	}
	items := feishuTestItems(t, a)
	if len(items) != 2 || items[0].Title != "收藏的原文" || *items[0].Origin.SenderLabel != "原作者" ||
		items[0].Origin.Trust != protocol.TrustOwner || items[0].Origin.ContentTrust != protocol.ContentTrustThirdParty ||
		items[1].Title != FavoriteFetchFailure || items[1].Summary != "" {
		t.Fatalf("unexpected favorites: %+v", items)
	}
	if err := a.Unbind(ctx); err != nil {
		t.Fatal(err)
	}
	feishuTestNoMarkers(t, a, db, first.Code, second.Code, "fixture-secret-never-persist", "fixture-token-never-persist")
}

func TestP16R04X01BackfillAndRollback(t *testing.T) {
	var pages atomic.Int32
	var failCommit atomic.Bool
	cutoff := time.Unix(1700000000, 0)
	fixturePage := func(msgs []map[string]any, more bool, token string) any {
		return map[string]any{"code": 0, "data": map[string]any{"items": msgs, "has_more": more, "page_token": token}}
	}
	msg := func(id string, n int) map[string]any {
		return map[string]any{"message_id": id, "chat_id": "oc_test", "create_time": fmt.Sprint(cutoff.Add(time.Duration(n) * time.Second).UnixMilli()),
			"msg_type": "text", "body": map[string]string{"content": `{"text":"紧急交付"}`}, "sender": map[string]string{"id": "ou_other", "sender_name": "作者", "sender_type": "user"}}
	}
	provider := func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"fixture-token","expire":7200}`)
			return
		}
		if r.URL.Path != "/open-apis/im/v1/messages" {
			http.Error(w, "unknown", 404)
			return
		}
		q := r.URL.Query()
		if q.Get("container_id") == "oc_inaccessible" {
			fmt.Fprint(w, `{"code":230002,"msg":"bot removed from group"}`)
			return
		}
		pages.Add(1)
		if q.Get("start_time") != "1699999980" || q.Get("end_time") != "1700000001" || q.Get("container_id") != "oc_test" {
			t.Errorf("wrong history query: %v", q)
		}
		if q.Get("page_token") == "" {
			_ = json.NewEncoder(w).Encode(fixturePage([]map[string]any{msg("om_future", 1), msg("om_c", -1)}, true, "page-2"))
		} else {
			_ = json.NewEncoder(w).Encode(fixturePage([]map[string]any{msg("om_b", -2), msg("om_a", -2), msg("om_older", -3)}, false, ""))
		}
	}
	a, _, _ := feishuTestFixture(t, provider, func() error {
		if failCommit.Swap(false) {
			return errors.New("simulated restart before transaction commit")
		}
		return nil
	})
	a.opts.Core.Config.FeishuBackfillMaxPerChat = 2
	ctx := context.Background()
	session, err := a.feishuCredentials(ctx, "cli_mock")
	if err != nil {
		t.Fatal(err)
	}
	realtime := feishuTestMessage(a, "om_initial")
	realtime.At = cutoff.Add(-20 * time.Second)
	if err = a.feishuInbound(ctx, session, realtime, ""); err != nil {
		t.Fatal(err)
	}
	inaccessible := realtime
	inaccessible.ChatID, inaccessible.RefKey = "oc_inaccessible", "om_inaccessible"
	if err := a.feishuInbound(ctx, session, inaccessible, ""); err != nil {
		t.Fatal(err)
	}

	failed := feishuTestMessage(a, "om_c")
	failed.At = cutoff.Add(-time.Second)
	failed.Text = "紧急交付"
	failCommit.Store(true)
	if err = a.feishuInbound(ctx, session, failed, ""); err == nil {
		t.Fatal("simulated commit failure disappeared")
	}
	if len(feishuTestItems(t, a)) != 0 {
		t.Fatal("rolled back message persisted")
	}
	count, clipped, err := a.feishuBackfill(ctx, session, cutoff, "")
	if err != nil || count != 2 || !clipped || pages.Load() != 2 {
		t.Fatalf("backfill count=%d clipped=%v pages=%d error=%v", count, clipped, pages.Load(), err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := a.feishuInbound(ctx, session, failed, ""); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	items := feishuTestItems(t, a)
	if len(items) != 2 || *items[0].Origin.Ref.MessageID != "om_b" || *items[1].Origin.Ref.MessageID != "om_c" {
		t.Fatalf("unexpected backfill items: %+v", items)
	}
	if err = a.opts.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		chat, err := tx.FeishuChat("oc_test")
		if err != nil {
			return err
		}
		if chat.WatermarkMessageID != "om_c" || chat.MsgCount != 1 {
			t.Errorf("unexpected watermark: %+v", chat)
		}
		inaccessible, err := tx.FeishuChat("oc_inaccessible")
		if err != nil {
			return err
		}
		if inaccessible.WatermarkMessageID != "om_inaccessible" {
			t.Errorf("inaccessible watermark moved: %+v", inaccessible)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

type feishuTestEventSource struct{}

func (feishuTestEventSource) Run(ctx context.Context, _ func(sources.InboundMessage)) error {
	<-ctx.Done()
	return ctx.Err()
}

func feishuTestWaitStatus(t *testing.T, a *Adapter, want protocol.SourceStatus) {
	t.Helper()
	end := time.Now().Add(3 * time.Second)
	for time.Now().Before(end) {
		if a.Status().Status == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("want %s, got %+v", want, a.Status())
}

func TestP16X02LifecycleAlerts(t *testing.T) {
	var invalid atomic.Bool
	invalid.Store(true)
	a, secrets, _ := feishuTestFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			if invalid.Load() {
				fmt.Fprint(w, `{"code":10014,"msg":"do not expose secret"}`)
				return
			}
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"fixture-token","expire":7200}`)
			return
		}
		fmt.Fprint(w, `{"code":0,"bot":{"app_name":"MockBot"}}`)
	}, nil)
	a.opts.Events = feishuTestEventSource{}
	ctx := context.Background()
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	feishuTestWaitStatus(t, a, protocol.SourceAuthFailed)
	items := feishuTestItems(t, a)
	if len(items) != 1 || items[0].Alert == nil || items[0].Alert.Code != protocol.AlertSourceAuth {
		t.Fatalf("auth alert: %+v", items)
	}
	invalid.Store(false)
	if err := a.Configure(ctx, &protocol.FeishuConfigureParams{AppID: "cli_mock"}); err != nil {
		t.Fatal(err)
	}
	feishuTestWaitStatus(t, a, protocol.SourceOK)
	if feishuTestItems(t, a)[0].State != protocol.StateResolved {
		t.Fatal("auth alert was not resolved")
	}
	secrets.mu.Lock()
	secrets.unavailable = true
	secrets.mu.Unlock()
	if err := a.Configure(ctx, &protocol.FeishuConfigureParams{AppID: "cli_mock"}); err != nil {
		t.Fatal(err)
	}
	feishuTestWaitStatus(t, a, protocol.SourceSecretUnavailable)
	items = feishuTestItems(t, a)
	if len(items) != 2 || items[1].Alert.Code != protocol.AlertSourceError || a.Status().Message != feishuNoSecret {
		t.Fatalf("secret alert: %+v", items)
	}
	if err := a.Pause(ctx, true); err != nil {
		t.Fatal(err)
	}
	feishuTestWaitStatus(t, a, protocol.SourcePaused)
	if feishuTestItems(t, a)[1].State != protocol.StateResolved {
		t.Fatal("secret alert was not resolved by pause")
	}
}

// P16 评审：应用未开启机器人能力（230006）不是鉴权错误：状态为 disconnected、不产生提醒、继续退避重试，
// 状态栏直接显示原因；在开放平台开启后无需重新配置即自动恢复。
func TestP16ReviewBotCapabilityUnavailable(t *testing.T) {
	var enabled atomic.Bool
	a, _, _ := feishuTestFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"fixture-token","expire":7200}`)
			return
		}
		if enabled.Load() {
			fmt.Fprint(w, `{"code":0,"bot":{"app_name":"MockBot"}}`)
			return
		}
		fmt.Fprint(w, `{"code":230006,"msg":"bot capability not enabled"}`)
	}, nil)
	a.opts.Events = feishuTestEventSource{}
	ctx := context.Background()
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	end := time.Now().Add(3 * time.Second)
	for a.Status().Status != protocol.SourceDisconnected || a.Status().Message != feishuBotUnavailable.Error() {
		if time.Now().After(end) {
			t.Fatalf("want disconnected with reason, got %+v", a.Status())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if items := feishuTestItems(t, a); len(items) != 0 {
		t.Fatalf("bot capability problem must not raise an alert: %+v", items)
	}
	enabled.Store(true)
	feishuTestWaitStatus(t, a, protocol.SourceOK)
}

func TestP16X03ReplyLiteralAndX05SDKLog(t *testing.T) {
	const marker = "payload-marker-for-privacy"
	var logged bytes.Buffer
	text := "<at user_id=\"all\"> & <b>原文</b>"
	a, _, _ := feishuTestFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"fixture-token","expire":7200}`)
		case "/open-apis/im/v1/messages/om_reply/reply":
			var req struct {
				Type    string `json:"msg_type"`
				Content string `json:"content"`
				UUID    string `json:"uuid"`
				Thread  bool   `json:"reply_in_thread"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			var post map[string]feishuPost
			if err := json.Unmarshal([]byte(req.Content), &post); err != nil {
				t.Error(err)
			}
			lines := post["zh_cn"].Content
			if req.Type != "post" || req.Thread != (req.UUID == "request-uuid") || len(lines) != 1 || len(lines[0]) != 1 ||
				lines[0][0].Tag != "text" || lines[0][0].Text != text {
				t.Errorf("incorrect literal reply: %+v %+v", req, post)
			}
			fmt.Fprint(w, `{"code":0,"data":{"message_id":"om_sent"}}`)
		case "/callback/ws/endpoint":
			fmt.Fprintf(w, `{"code":403,"msg":%q}`, marker)
		default:
			http.Error(w, "unexpected", 404)
		}
	}, nil)
	a.opts.Logger = platform.NewSDKLogger(slog.New(slog.NewTextHandler(&logged, nil)), "feishu")
	ctx := context.Background()
	session, err := a.feishuCredentials(ctx, "cli_mock")
	if err != nil {
		t.Fatal(err)
	}
	if err := session.feishuSocket(ctx, func() { t.Error("unauthorized SDK unexpectedly became ready") }, func(context.Context, feishuEvent) error { return nil }); !errors.Is(err, feishuSocketAuth) {
		t.Fatalf("socket auth: %v", err)
	}
	if strings.Contains(logged.String(), marker) || !strings.Contains(logged.String(), "feishu") {
		t.Fatalf("SDK log redaction failed: %s", logged.String())
	}
	if err := a.feishuStoreStatus(ctx, protocol.SourceOK, "", "", session); err != nil {
		t.Fatal(err)
	}
	id, root, group, dm := "om_reply", "om_topic", "oc_group", "oc_dm"
	if _, err := a.opts.Core.Write(ctx, func(tx store.WriteTx) error {
		return tx.UpsertFeishuChat(&store.FeishuChat{ChatID: group, Label: DefaultChatLabel})
	}); err != nil {
		t.Fatal(err)
	}
	for key, chat := range map[string]string{"request-uuid": group, "dm-uuid": dm} {
		result, err := a.Reply(ctx, protocol.OriginRef{MessageID: &id, RootID: &root, ChatID: &chat}, text, key)
		if err != nil || result.ProviderMessageID != "om_sent" {
			t.Fatalf("reply: %+v %v", result, err)
		}
	}
	if _, err := a.Reply(ctx, protocol.OriginRef{MessageID: &id}, text, "no-chat"); !errors.Is(err, sources.ErrUnavailable) {
		t.Fatalf("unclassified reply: %v", err)
	}
}

func TestP16ConfigureCredentialWritesOutsideSQLite(t *testing.T) {
	a, secrets, _ := feishuTestFixture(t, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	secrets.beforeSet = func() error {
		_, err := a.opts.Core.Write(ctx, func(tx store.WriteTx) error {
			return tx.AppendEventLog(a.opts.Core.Clock.Now(), "independent writer")
		})
		return err
	}
	secret := "fixture-rotation-secret"
	if err := a.Configure(ctx, &protocol.FeishuConfigureParams{AppID: "cli_mock", AppSecret: &secret}); err != nil {
		t.Fatal(err)
	}
}

// P16 评审：持久化的 pairing_active 必须进入规则快照，否则 §9.5.2 的配对分支在生产中永远不会生效，
// 没被 feishuTryPairing 消费的 6 位私聊会按普通私聊建成事项，把数字当成正文落盘。
func TestP16ReviewPairingActiveFromPersistedConfig(t *testing.T) {
	a, _, _ := feishuTestFixture(t, nil, nil)
	ctx := context.Background()
	c := a.opts.Core
	if _, err := c.Write(ctx, func(tx store.WriteTx) error {
		src, err := tx.Source(protocol.SourceIDFeishu)
		if err != nil {
			return err
		}
		src.Config["owner_open_id"], src.Config["owner_label"], src.Config["pairing_active"] = "ou_owner", "当前 owner", true
		return tx.UpsertSource(src)
	}); err != nil {
		t.Fatal(err)
	}
	var rules RuleSettings
	if err := c.Store.Read(ctx, func(tx store.ReadTx) error {
		src, err := tx.Source(protocol.SourceIDFeishu)
		if err != nil {
			return err
		}
		rules, err = feishuRules(tx, src)
		return err
	}); err != nil || !rules.PairingActive {
		t.Fatalf("rules.PairingActive = %v, %v", rules.PairingActive, err)
	}
	// 内存里没有码（例如重启后尚未对账），消息也不在任何配对时间窗内：feishuTryPairing 不会消费它，
	// 必须由 Decide 的配对分支拦住，不能按「私聊转给回环」落盘。
	dm := feishuTestMessage(a, "om_digits")
	dm.ChatType, dm.Text = sources.ChatP2P, "123456"
	dm.MessageSenderID, dm.MessageSenderLabel = "ou_owner", "当前 owner"
	if err := a.feishuInbound(ctx, &feishuSession{adapter: a}, dm, ""); err != nil {
		t.Fatal(err)
	}
	if items := feishuTestItems(t, a); len(items) != 0 {
		t.Fatalf("pairing-digit DM created %d items: %+v", len(items), items)
	}
	if a.pairing.code != "" {
		t.Fatal("no code should be held in memory")
	}
}

// P16 评审：实时事件与历史接口对机器人的 sender_type 取值不同（bot / app），两条路径必须得到同一个 SenderType；
// 粘贴带来的首尾空白不能进入保存的 App Secret。
func TestP16ReviewSenderTypeNormalizationAndSecretTrim(t *testing.T) {
	live := feishuLiveMessage(&larkim.P2MessageReceiveV1Data{Sender: &larkim.EventSender{SenderType: ptrOf("app"), SenderId: &larkim.UserId{OpenId: ptrOf("ou_bot")}},
		Message: &larkim.EventMessage{MessageId: ptrOf("om_1"), ChatId: ptrOf("oc_1"), ChatType: ptrOf("group"), MessageType: ptrOf("text"), Content: ptrOf(`{"text":"紧急"}`), CreateTime: ptrOf("1700000000000")}})
	history := feishuHistoryMessage(&larkim.Message{MessageId: ptrOf("om_2"), ChatId: ptrOf("oc_1"), CreateTime: ptrOf("1700000000000"), MsgType: ptrOf("text"),
		Body: &larkim.MessageBody{Content: ptrOf(`{"text":"紧急"}`)}, Sender: &larkim.Sender{Id: ptrOf("ou_bot"), SenderType: ptrOf("app")}}, sources.ChatGroup)
	if live.SenderType != sources.SenderBot || history.SenderType != sources.SenderBot {
		t.Fatalf("live=%q history=%q", live.SenderType, history.SenderType)
	}
	for kind, want := range map[string]sources.SenderType{"user": sources.SenderUser, "bot": sources.SenderBot, "app": sources.SenderBot, "unknown": "unknown"} {
		if got := feishuSenderType(kind); got != want {
			t.Fatalf("feishuSenderType(%q) = %q, want %q", kind, got, want)
		}
	}
	rules := RuleSettings{OwnerOpenID: "ou_owner", ListenGroup: true, KeywordsEnabled: true, Keywords: []string{"紧急"}}
	if d := Decide(live.InboundMessage, rules); d.Action != ActionDrop {
		t.Fatalf("bot message must be dropped by default: %+v", d)
	}
	rules.IncludeBotMessages = true
	if d := Decide(live.InboundMessage, rules); d.Action != ActionCreate {
		t.Fatalf("bot message should be created when enabled: %+v", d)
	}

	a, secrets, _ := feishuTestFixture(t, nil, nil)
	secrets.mu.Lock()
	secrets.value = ""
	secrets.writes = 0
	secrets.mu.Unlock()
	withSpace := "  fixture-trimmed-secret \t "
	if _, err := a.ConfigureResult(context.Background(), &protocol.FeishuConfigureParams{AppID: "cli_mock", AppSecret: &withSpace,
		MutationParams: protocol.MutationParams{RequestID: "configure-trim"}}); err != nil {
		t.Fatal(err)
	}
	secrets.mu.Lock()
	stored := secrets.value
	secrets.mu.Unlock()
	if stored != "fixture-trimmed-secret" {
		t.Fatalf("stored secret = %q", stored)
	}
	blank := "   \t"
	if _, err := a.ConfigureResult(context.Background(), &protocol.FeishuConfigureParams{AppID: "cli_mock", AppSecret: &blank,
		MutationParams: protocol.MutationParams{RequestID: "configure-blank"}}); err == nil {
		t.Fatal("whitespace-only secret accepted")
	}
}

func ptrOf[T any](v T) *T { return &v }

func TestP16SuppressExpiredPairingAndOwnMessages(t *testing.T) {
	a, _, db := feishuTestFixture(t, nil, nil)
	ctx := context.Background()
	c := a.opts.Core
	if _, err := c.Write(ctx, func(tx store.WriteTx) error {
		src, err := tx.Source(protocol.SourceIDFeishu)
		if err != nil {
			return err
		}
		src.Config["owner_open_id"], src.Config["owner_label"] = "ou_owner", "当前 owner"
		if err := tx.UpsertSource(src); err != nil {
			return err
		}
		settings, err := tx.Settings()
		if err != nil {
			return err
		}
		settings[protocol.SettingFeishuIncludeBotMsgs] = true
		return tx.PutSettings(settings)
	}); err != nil {
		t.Fatal(err)
	}
	code, err := a.PairingCode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	expired := feishuTestMessage(a, "om_expired")
	expired.ChatType = sources.ChatP2P
	expired.MessageSenderID, expired.MessageSenderLabel = "ou_owner", "当前 owner"
	expired.Text = code.Code
	c.Clock.(*core.FakeClock).Advance(time.Minute)
	if _, err := a.PairingCode(ctx); err != nil {
		t.Fatal(err)
	}
	c.Clock.(*core.FakeClock).Advance(PairingCodeTTL + time.Second)
	a.feishuResetExpiredPairing(ctx)
	session := &feishuSession{adapter: a, appID: "cli_mock", botOpenID: "ou_bot"}
	if err := a.feishuInbound(ctx, session, expired, ""); err != nil {
		t.Fatal(err)
	}
	reply := feishuTestMessage(a, "om_own_reply")
	reply.SenderType, reply.MessageSenderID, reply.Text = sources.SenderBot, "ou_bot", "紧急 fixture-reply-must-not-persist"
	if err := a.feishuInbound(ctx, session, reply, ""); err != nil {
		t.Fatal(err)
	}
	if items := feishuTestItems(t, a); len(items) != 0 {
		t.Fatalf("suppressed DMs or reply created %d items", len(items))
	}
	other := reply
	other.RefKey, other.MessageSenderID, other.Text = "om_other_bot", "ou_other_bot", "紧急其他机器人"
	if err := a.feishuInbound(ctx, session, other, ""); err != nil {
		t.Fatal(err)
	}
	if items := feishuTestItems(t, a); len(items) != 1 {
		t.Fatalf("other bot created %d items", len(items))
	}
	feishuTestNoMarkers(t, a, db, code.Code, "fixture-reply-must-not-persist")
}

func TestP16RecoverLateThreadBehindRealtimeWatermark(t *testing.T) {
	var threadFetched atomic.Bool
	a, _, _ := feishuTestFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"fixture-token","expire":7200}`)
		case "/open-apis/im/v1/messages":
			q := r.URL.Query()
			if q.Get("container_id_type") == "thread" {
				threadFetched.Store(true)
				if q.Get("container_id") != "omt_known" || q.Has("start_time") || q.Has("end_time") {
					t.Errorf("unexpected thread query: %v", q)
				}
				fmt.Fprint(w, `{"code":0,"data":{"items":[{"message_id":"om_late_reply","root_id":"om_root","create_time":"1699999996000","msg_type":"text","body":{"content":"{\"text\":\"验收话题回复\"}"},"sender":{"id":"ou_user","sender_type":"user","sender_name":"发件人"}}]}}`)
			} else {
				if q.Get("start_time") != "1699999996" {
					t.Errorf("recovery started after the gap: %v", q)
				}
				fmt.Fprint(w, `{"code":0,"data":{"items":[]}}`)
			}
		default:
			http.Error(w, "unknown", 404)
		}
	}, nil)
	ctx := context.Background()
	session, err := a.feishuCredentials(ctx, "cli_mock")
	if err != nil {
		t.Fatal(err)
	}
	c := a.opts.Core
	if _, err = c.Write(ctx, func(tx store.WriteTx) error {
		settings, err := tx.Settings()
		if err != nil {
			return err
		}
		settings[protocol.SettingFeishuListenThread] = true
		return tx.PutSettings(settings)
	}); err != nil {
		t.Fatal(err)
	}
	base := feishuTestMessage(a, "om_root")
	base.At = base.At.Add(-10 * time.Second)

	if err = a.feishuInbound(ctx, session, base, ""); err != nil {
		t.Fatal(err)
	}
	newer := feishuTestMessage(a, "om_newer")
	newer.At = newer.At.Add(-2 * time.Second)
	if err = a.feishuInbound(ctx, session, newer, ""); err != nil {
		t.Fatal(err)
	}
	late := feishuTestMessage(a, "om_late_reply")
	late.At = late.At.Add(-4 * time.Second)
	late.threadID = "omt_known"
	if err = a.feishuProtectLateEvent(ctx, late); err != nil {
		t.Fatal(err)
	}
	count, truncated, err := a.feishuBackfill(ctx, session, c.Clock.Now(), "")
	if err != nil || count != 1 || truncated || !threadFetched.Load() {
		t.Fatalf("late history count=%d truncated=%v thread=%v err=%v", count, truncated, threadFetched.Load(), err)
	}
	items := feishuTestItems(t, a)
	if len(items) != 1 || items[0].Origin.Ref.RootID == nil || *items[0].Origin.Ref.RootID != "om_root" {
		t.Fatalf("missing recovered reply: %+v", items)
	}
	if err = c.Store.Read(ctx, func(tx store.ReadTx) error {
		chat, err := tx.FeishuChat("oc_test")
		if err != nil {
			return err
		}
		if chat.WatermarkMessageID != "om_newer" {
			t.Errorf("watermark regressed: %+v", chat)
		}
		gap, err := feishuReadGap(tx, "oc_test")
		if !gap.IsZero() {
			t.Errorf("success did not clear gap: %v", gap)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestP16BackfillDiscoversThreadBeforeChatCap(t *testing.T) {
	a, _, _ := feishuTestFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"fixture-token","expire":7200}`)
		case "/open-apis/im/v1/messages":
			q := r.URL.Query()
			if q.Get("container_id_type") == "thread" {
				if q.Get("container_id") != "omt_root" {
					t.Errorf("thread id %v", q)
				}
				fmt.Fprint(w, `{"code":0,"data":{"items":[{"message_id":"om_latest_reply","root_id":"om_root","create_time":"1699999999000"}]}}`)
			} else {
				fmt.Fprint(w, `{"code":0,"data":{"items":[{"message_id":"om_later_root","create_time":"1699999998000"},{"message_id":"om_root","thread_id":"omt_root","create_time":"1699999997000"}]}}`)
			}
		default:
			http.Error(w, "unconfigured", 404)
		}
	}, nil)
	ctx := context.Background()
	s, err := a.feishuCredentials(ctx, "cli_mock")
	if err != nil {
		t.Fatal(err)
	}
	upper := a.opts.Core.Clock.Now()
	chat := feishuRecoveryChat{FeishuChat: &store.FeishuChat{ChatID: "oc_test"}}
	events, clipped, err := s.feishuRecoverChat(ctx, chat, upper.Add(-time.Minute), upper, 1, true)
	if err != nil || !clipped || len(events) != 1 || events[0].RefKey != "om_latest_reply" {
		t.Fatalf("cap skipped newer reply: %+v %v %v", events, clipped, err)
	}
}

// AM-037（D-P21-2）：卡片的「所属企业」来自 tenant/v2/tenant/query。读到名称写进 config；
// 应用缺少 tenant:tenant:readonly（99991672）时来源仍为 ok、不产生提醒，只记 config 状态和一条活动记录，
// 再次连接不重复；其他失败只记状态；成功后保留旧名之外的故障状态被清掉；换 App ID 时清掉旧企业名。
func TestAM037TenantName(t *testing.T) {
	type tenantAnswer struct {
		status int
		body   string
	}
	ok := tenantAnswer{200, `{"code":0,"tenant":{"name":"示例企业"}}`}
	denied := tenantAnswer{200, `{"code":99991672,"msg":"access denied"}`}
	broken := tenantAnswer{500, `oops`}
	var answer atomic.Value // tenantAnswer
	answer.Store(denied)
	a, _, _ := feishuTestFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"fixture-token","expire":7200}`)
			return
		}
		if r.URL.Path == "/open-apis/tenant/v2/tenant/query" {
			ans := answer.Load().(tenantAnswer)
			w.WriteHeader(ans.status)
			fmt.Fprint(w, ans.body)
			return
		}
		fmt.Fprint(w, `{"code":0,"bot":{"app_name":"MockBot"}}`)
	}, nil)
	a.opts.Events = feishuTestEventSource{}
	ctx := context.Background()
	// onReady 先写 ok 再写企业名，所以按条件等待而不是只等状态。
	settle := func(want func(cfg protocol.Object, logs int) bool) {
		t.Helper()
		end := time.Now().Add(3 * time.Second)
		for {
			var cfg protocol.Object
			var entries []store.EventLogEntry
			if err := a.opts.Core.Store.Read(ctx, func(tx store.ReadTx) error {
				src, err := tx.Source(protocol.SourceIDFeishu)
				if err != nil {
					return err
				}
				cfg = src.Config
				entries, err = tx.EventLog(500)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			logs := 0
			for _, e := range entries {
				if e.Text == feishuTenantPermissionLog {
					logs++
				}
			}
			if want(cfg, logs) {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("state did not settle: %v logs=%d status=%+v", cfg, logs, a.Status())
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	reconnect := func() {
		t.Helper()
		if err := a.Configure(ctx, &protocol.FeishuConfigureParams{AppID: "cli_mock"}); err != nil {
			t.Fatal(err)
		}
		feishuTestWaitStatus(t, a, protocol.SourceOK)
	}
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	feishuTestWaitStatus(t, a, protocol.SourceOK)
	settle(func(cfg protocol.Object, logs int) bool {
		return cfg[feishuConfigTenantName] == nil && cfg[feishuConfigTenantStatus] == feishuTenantPermissionMissing && logs == 1
	})
	if items := feishuTestItems(t, a); len(items) != 0 {
		t.Fatalf("missing tenant scope must not raise an alert: %+v", items)
	}
	reconnect()
	settle(func(cfg protocol.Object, logs int) bool {
		return logs == 1 && cfg[feishuConfigTenantStatus] == feishuTenantPermissionMissing
	})
	answer.Store(broken)
	reconnect()
	settle(func(cfg protocol.Object, logs int) bool {
		return cfg[feishuConfigTenantStatus] == feishuTenantUnavailable && logs == 1
	})
	answer.Store(ok)
	reconnect()
	settle(func(cfg protocol.Object, logs int) bool {
		return cfg[feishuConfigTenantName] == "示例企业" && cfg[feishuConfigTenantStatus] == nil && logs == 1
	})
	answer.Store(denied)
	reconnect()
	settle(func(cfg protocol.Object, logs int) bool {
		return cfg[feishuConfigTenantName] == "示例企业" && cfg[feishuConfigTenantStatus] == feishuTenantPermissionMissing && logs == 2
	})
	if a.Status().Status != protocol.SourceOK {
		t.Fatalf("tenant lookup failure changed the source status: %+v", a.Status())
	}
	// 换 App ID 清掉旧企业名和机器人名；暂停时不重连，便于核对。
	if err := a.Pause(ctx, true); err != nil {
		t.Fatal(err)
	}
	secret := "fixture-secret-never-persist"
	if _, err := a.ConfigureResult(ctx, &protocol.FeishuConfigureParams{AppID: "cli_other", AppSecret: &secret,
		MutationParams: protocol.MutationParams{RequestID: "configure-other"}}); err != nil {
		t.Fatal(err)
	}
	var cfg protocol.Object
	if err := a.opts.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		src, err := tx.Source(protocol.SourceIDFeishu)
		if err != nil {
			return err
		}
		cfg = src.Config
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if cfg[feishuConfigTenantName] != nil || cfg[feishuConfigTenantStatus] != nil || cfg["bot_name"] != nil {
		t.Fatalf("app id change must clear tenant and bot names: %v", cfg)
	}
}

type feishuCountingEventSource struct{ runs atomic.Int32 }

func (s *feishuCountingEventSource) Run(ctx context.Context, _ func(sources.InboundMessage)) error {
	s.runs.Add(1)
	<-ctx.Done()
	return ctx.Err()
}

// AM-038（D-P21-3）：已知群的历史接口被拒（230027，应用没有「获取群组中所有消息」权限）时，补齐只记 gap
// 与活动记录，长连接进入 ok 且不再被反复取消；其他非拒绝类错误仍按原样返回（连接取消、退避重连、不会 ok）。
// 真机上这条路径在第一条群消息进入索引后的每次重连都会触发。
func TestAM038HistoryDeniedKeepsConnection(t *testing.T) {
	var historyCode atomic.Int32
	historyCode.Store(230027)
	var historyCalls atomic.Int32
	a, _, _ := feishuTestFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"fixture-token","expire":7200}`)
			return
		}
		switch r.URL.Path {
		case "/open-apis/bot/v3/info":
			fmt.Fprint(w, `{"code":0,"bot":{"app_name":"MockBot"}}`)
		case "/open-apis/im/v1/messages":
			historyCalls.Add(1)
			fmt.Fprintf(w, `{"code":%d,"msg":"history"}`, historyCode.Load())
		default:
			http.Error(w, "unconfigured", 404)
		}
	}, nil)
	ctx := context.Background()
	session, err := a.feishuCredentials(ctx, "cli_mock")
	if err != nil {
		t.Fatal(err)
	}
	// 一条实时群消息让群进入已知索引（与真机 12:00 那条消息相同），之后每次连接就绪都要补齐这个群。
	if err = a.feishuInbound(ctx, session, feishuTestMessage(a, "om_known"), ""); err != nil {
		t.Fatal(err)
	}
	events := &feishuCountingEventSource{}
	a.opts.Events = events
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	feishuTestWaitStatus(t, a, protocol.SourceOK)
	time.Sleep(1500 * time.Millisecond) // 修复前 1 秒退避后就会重连并再次补齐
	if a.Status().Status != protocol.SourceOK || events.runs.Load() != 1 || historyCalls.Load() != 1 {
		t.Fatalf("denied history must not cancel the connection: status=%+v runs=%d history=%d", a.Status(), events.runs.Load(), historyCalls.Load())
	}
	var gap, watermark time.Time
	var watermarkID string
	var logs int
	if err := a.opts.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		var err error
		if gap, err = feishuReadGap(tx, "oc_test"); err != nil {
			return err
		}
		chat, err := tx.FeishuChat("oc_test")
		if err != nil {
			return err
		}
		if chat.WatermarkTime != nil {
			watermark, watermarkID = *chat.WatermarkTime, chat.WatermarkMessageID
		}
		entries, err := tx.EventLog(500)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if e.Text == "飞书有群聊历史暂时无法读取" {
				logs++
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if gap.IsZero() || !gap.Equal(watermark) || watermarkID != "om_known" || logs != 1 {
		t.Fatalf("gap=%v watermark=%v/%s logs=%d: gap must sit at the untouched watermark with one activity entry", gap, watermark, watermarkID, logs)
	}
	// 其他错误（未知码）不是拒绝：补齐失败取消连接，退避重连，状态不会回到 ok。
	historyCode.Store(500000)
	if err := a.Configure(ctx, &protocol.FeishuConfigureParams{AppID: "cli_mock"}); err != nil {
		t.Fatal(err)
	}
	// 失败发生在 onReady（补齐）阶段，早于 Events.Run，所以看补齐次数而不是 Run 次数：退避后会反复重试。
	end := time.Now().Add(3 * time.Second)
	for historyCalls.Load() < 2 && time.Now().Before(end) {
		time.Sleep(5 * time.Millisecond)
	}
	if calls := historyCalls.Load(); calls < 2 || a.Status().Status == protocol.SourceOK || events.runs.Load() != 1 {
		t.Fatalf("non-denial history errors must still fail the connection: status=%+v history=%d runs=%d", a.Status(), calls, events.runs.Load())
	}
}

// AM-038 评审补充：feishuChatDenied 只认历史接口的权限/可见性拒绝码。网络、无效响应、鉴权（token 类错误码与 HTTP 401）、
// 限流（99991400 / HTTP 429）、参数错误（230001）、未启用机器人（230006）都不能被当成「该群暂时不可读」吞掉；
// 被拒的 230027 也不是鉴权失败，不能把来源置为 auth_failed。
func TestAM038ChatDeniedClassification(t *testing.T) {
	denied := func(code, status int) error { return &feishuAPIError{code: code, status: status} }
	for _, tc := range []struct {
		name       string
		err        error
		chat, auth bool
	}{
		{"230027 HTTP 400（官方文档：Lack of necessary permissions）", denied(230027, http.StatusBadRequest), true, false},
		{"230027 HTTP 200", denied(230027, http.StatusOK), true, false},
		{"230027 wrapped", fmt.Errorf("history: %w", denied(230027, http.StatusBadRequest)), true, false},
		{"230002 bot not in group", denied(230002, http.StatusBadRequest), true, false},
		{"230073 thread invisible", denied(230073, http.StatusBadRequest), true, false},
		{"231203 chat type unsupported", denied(231203, http.StatusBadRequest), true, false},
		{"230001 invalid parameter", denied(230001, http.StatusBadRequest), false, false},
		{"230006 bot ability off", denied(230006, http.StatusBadRequest), false, false},
		{"230013 user outside availability", denied(230013, http.StatusBadRequest), false, false},
		{"99991400 frequency limit", denied(99991400, http.StatusBadRequest), false, false},
		{"HTTP 429", denied(0, http.StatusTooManyRequests), false, false},
		{"HTTP 401 with 230027 body", denied(230027, http.StatusUnauthorized), false, true},
		{"HTTP 403", denied(0, http.StatusForbidden), false, true},
		{"10003 app id invalid", denied(10003, http.StatusOK), false, true},
		{"10014 app secret invalid", denied(10014, http.StatusOK), false, true},
		{"99991661 token invalid", denied(99991661, http.StatusOK), false, true},
		{"99991672 token or permission", denied(99991672, http.StatusOK), false, true},
		{"network", errors.New("无法连接飞书"), false, false},
		{"invalid response", feishuInvalidResponse, false, false},
		{"context canceled", context.Canceled, false, false},
		{"nil", nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := feishuChatDenied(tc.err); got != tc.chat {
				t.Errorf("feishuChatDenied(%v) = %v, want %v", tc.err, got, tc.chat)
			}
			if got := feishuAuthError(tc.err); got != tc.auth {
				t.Errorf("feishuAuthError(%v) = %v, want %v", tc.err, got, tc.auth)
			}
		})
	}
}

// AM-038 评审补充：被拒期间记下的 gap 在权限恢复后的下一次连接必须补上。水位处的消息会再次出现在历史里，
// 要靠 ref_key 去重：不重复建事项、不重复计数、水位不倒退；补齐后 gap 清掉，提示不再是 0 条也不说「未补齐」。
func TestAM038DeniedThenGrantedBackfillsFromGap(t *testing.T) {
	var denied atomic.Bool
	denied.Store(true)
	var historyCalls atomic.Int32
	t0 := time.Unix(1700000000, 0)
	msg := func(id, text string, at time.Time) map[string]any {
		body, _ := json.Marshal(map[string]string{"text": text})
		return map[string]any{"message_id": id, "chat_id": "oc_test", "create_time": fmt.Sprint(at.UnixMilli()),
			"msg_type": "text", "body": map[string]string{"content": string(body)},
			"sender": map[string]string{"id": "ou_other", "sender_name": "作者", "sender_type": "user"}}
	}
	a, _, _ := feishuTestFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"fixture-token","expire":7200}`)
		case r.URL.Path == "/open-apis/bot/v3/info":
			fmt.Fprint(w, `{"code":0,"bot":{"app_name":"MockBot"}}`)
		case r.URL.Path == "/open-apis/im/v1/messages":
			historyCalls.Add(1)
			if denied.Load() {
				w.WriteHeader(http.StatusBadRequest) // 官方文档里 230027 的 HTTP 状态码
				fmt.Fprint(w, `{"code":230027,"msg":"access denied for this bot operation"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"has_more": false, "items": []map[string]any{
				msg("om_h2", "紧急交付 h2", t0.Add(20*time.Second)), msg("om_h1", "紧急交付 h1", t0.Add(10*time.Second)), msg("om_known", "普通消息", t0.Add(-5*time.Second)),
			}}})
		default:
			http.Error(w, "unconfigured", http.StatusNotFound)
		}
	}, nil)
	ctx := context.Background()
	session, err := a.feishuCredentials(ctx, "cli_mock")
	if err != nil {
		t.Fatal(err)
	}
	known := feishuTestMessage(a, "om_known")
	known.At = t0.Add(-5 * time.Second) // 水位
	if err = a.feishuInbound(ctx, session, known, ""); err != nil {
		t.Fatal(err)
	}
	events := &feishuCountingEventSource{}
	a.opts.Events = events
	if err = a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	feishuTestWaitStatus(t, a, protocol.SourceOK) // 第一次补齐被拒：只记 gap，不补任何消息
	if calls := historyCalls.Load(); calls != 1 || !strings.Contains(a.Status().Message, "已补齐 0 条消息") {
		t.Fatalf("denied backfill: history=%d message=%q", calls, a.Status().Message)
	}
	// 被拒期间又收到一条实时消息，水位前进；随后权限恢复并重连（同一 App ID 再保存一次会唤醒重连）。
	a.opts.Core.Clock.(*core.FakeClock).Advance(35 * time.Second)
	live := feishuTestMessage(a, "om_live")
	live.At = t0.Add(30 * time.Second)
	if err = a.feishuInbound(ctx, session, live, ""); err != nil {
		t.Fatal(err)
	}
	denied.Store(false)
	a.opts.Core.Clock.(*core.FakeClock).Advance(35 * time.Second)
	if err = a.Configure(ctx, &protocol.FeishuConfigureParams{AppID: "cli_mock"}); err != nil {
		t.Fatal(err)
	}
	end := time.Now().Add(3 * time.Second)
	// ok 与历史回调都发生在第二次 Events.Run 之前；三者都要等，否则会把第一次连接的 runs=1 误判为未重连。
	for time.Now().Before(end) && (a.Status().Status != protocol.SourceOK || historyCalls.Load() < 2 || events.runs.Load() < 2) {
		time.Sleep(5 * time.Millisecond)
	}
	status := a.Status()
	if status.Status != protocol.SourceOK || historyCalls.Load() != 2 || events.runs.Load() != 2 {
		t.Fatalf("granted backfill: status=%+v history=%d runs=%d", status, historyCalls.Load(), events.runs.Load())
	}
	// 条数是这次交给规则引擎的历史消息数，含从 gap 起再次取回的 om_known（已有行为：水位处的消息去重后仍计入），所以这里只看它不是 0、也没说「未补齐」。
	if m := status.Message; !strings.Contains(m, "已补齐 ") || strings.Contains(m, "未补齐") || strings.HasSuffix(m, "已补齐 0 条消息") {
		t.Fatalf("recovery message must report the backfilled messages: %q", m)
	}
	var gap, watermark time.Time
	var watermarkID string
	var msgCount, logs int
	if err := a.opts.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		var err error
		if gap, err = feishuReadGap(tx, "oc_test"); err != nil {
			return err
		}
		chat, err := tx.FeishuChat("oc_test")
		if err != nil {
			return err
		}
		if chat.WatermarkTime != nil {
			watermark, watermarkID = *chat.WatermarkTime, chat.WatermarkMessageID
		}
		msgCount = int(chat.MsgCount)
		entries, err := tx.EventLog(500)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if e.Text == "飞书有群聊历史暂时无法读取" {
				logs++
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// gap 已清；水位停在实时那条（om_live），没有倒退；两条安静消息（om_known、om_live）各计一次，补齐没有重复计数；活动记录仍只有被拒那一条。
	if !gap.IsZero() || !watermark.Equal(live.At) || watermarkID != "om_live" || msgCount != 2 || logs != 1 {
		t.Fatalf("after recovery: gap=%v watermark=%v/%s msg_count=%d logs=%d", gap, watermark, watermarkID, msgCount, logs)
	}
	items := feishuTestItems(t, a)
	if len(items) != 2 || *items[0].Origin.Ref.MessageID != "om_h1" || *items[1].Origin.Ref.MessageID != "om_h2" {
		t.Fatalf("backfill must create exactly the two missed items: %+v", items)
	}
}
