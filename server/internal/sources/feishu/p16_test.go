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
