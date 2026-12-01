package e2e

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	p "github.com/csh0101/loopback/server/internal/protocol"
)

// i2Query 用系统自带的 sqlite3 只读查看数据库或备份（e2e 不导入驱动）。备份是脱离 WAL 的独立文件，按 immutable 打开。
func i2Query(s *i2Sys, path, sql string) []byte {
	s.t.Helper()
	if filepath.Dir(path) == filepath.Join(s.d.Data, "backups") {
		path = "file:" + path + "?immutable=1"
	}
	cmd := exec.Command("/usr/bin/sqlite3", "-readonly", path, sql)
	cmd.Env = s.d.env()
	b, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("SQLite inspection: %v %s", err, b)
	}
	return b
}

// i2Read 要求被检索的文件实际存在。
func i2Read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// i2AssertAbsent 断言 where（用 b 的内容表示）里没有 values 中任何一项的明文。
func i2AssertAbsent(t *testing.T, where string, b []byte, values map[string]string) {
	t.Helper()
	for kind, want := range values {
		if want == "" {
			t.Fatalf("缺少用于检索的%s", kind)
		}
		if bytes.Contains(b, []byte(want)) {
			t.Errorf("%s 里出现了%s的明文", where, kind)
		}
	}
}

// TestE2E09Plaintext 是 §19 X-04 的全文检索（AM-025 口径，AM-027 门槛）：
//   - App Secret、token、租约、配对码、重新发放码：数据库文件、WAL、备份、服务日志、导出文本里都不能出现；
//   - 回复正文：同上——Outbound 只存正文哈希，不写日志，也不进导出；时间线只有「你回复了来源」（AM-029）；
//   - 回答与打回意见：按 §4、§13.4 可以入库和导出，业务字段必须保留，但不得写进服务日志。
//
// 飞书不再是“服务端还没实现”：真实 loopbackd 指向本地假飞书，配置 App Secret（钥匙串不可用时落到 0600 文件）、
// 建立长连接、收到实时群消息建成事项、生成真实配对码、走真实的回复成功路径。配对码与回复正文进入秘密集合。
func TestE2E09Plaintext(t *testing.T) {
	fake := i2StartFakeFeishu(t)
	s := i2StartEnv(t, EnvFeishuBaseURL+"="+fake.URL())
	ui := s.ui()
	sub := s.subscribe()
	a := s.agent(ui, "worker")
	s.source(ui, "bot")
	old := s.credential("worker").Token
	var code p.CodeResult
	ui.mustOK("", p.MethodClientsReissue, p.ClientIDParams{MutationParams: p.MutationParams{RequestID: "i2-reissue"}, ClientID: a}, &code)
	s.ctlJSON(nil, "--agent", "worker", "register", "--code", code.Code)
	id := i2Assigned(ui, a, "隐私核验")
	r := i2Next(s)
	// 打回意见长于 30 字：时间线按 §5.3 T16 只收录「你打回修改：<前 30 字>」。
	answer := strings.Repeat("a", 48) + "-i2-private-answer"
	feedback := strings.Repeat("f", 48) + "-i2-private-feedback"
	i2Held(s, r, nil, "ask", "--question", "核验")
	ui.mustOK("", p.MethodItemsAnswer, p.ItemsAnswerParams{ItemID: id, Text: answer, ExpectedVersion: i2Version(ui, id)}, nil)
	// 真实 CLI 会提供 request_id，幂等缓存也在检索范围内。
	i2Held(s, r, nil, "submit", "--summary", "完成")
	// 回答可以入库：智能体在本轮的问答里照常读到它（打回后 round+1，回答留在上一轮）。
	var task p.TasksGetResult
	s.ctlJSON(&task, "--agent", "worker", "tasks", "get", id)
	if len(task.Task.Exchanges) != 1 || task.Task.Exchanges[0].Answer == nil || *task.Task.Exchanges[0].Answer != answer {
		t.Fatalf("智能体应读到回答：exchanges=%+v", task.Task.Exchanges)
	}
	ui.mustOK("", p.MethodItemsReject, p.ItemsRejectParams{ItemID: id, Feedback: feedback, ExpectedVersion: i2Version(ui, id)}, nil)
	// 回复来源与飞书配置走真实的 P16 路径：App Secret 落到 <data_dir>/secrets（本测试的 HOME 没有登录钥匙串），
	// 适配器连上本地假飞书，实时群消息建成事项；配对码由真实服务生成；回复成功后 Outbound 只有正文哈希。
	reply := strings.Repeat("r", 48) + "-i2-private-reply"
	secret := fake.Secret
	ui.mustOK("", p.MethodFeishuConfigure, p.FeishuConfigureParams{AppID: fake.AppID, AppSecret: &secret, MutationParams: p.MutationParams{RequestID: "i2-configure"}}, nil)
	var feishuID string
	sub.waitFor("飞书来源 ok 且实时群消息建成事项", func() bool {
		if src, ok := sub.sources["src_feishu"]; !ok || src.Status != p.SourceOK {
			return false
		}
		for itemID, it := range sub.items {
			if it.Origin.SourceType == p.SourceTypeFeishu && strings.Contains(it.Title, "I2FEISHUEVENT") {
				feishuID = itemID
			}
		}
		return feishuID != ""
	})
	if problems := fake.Problems(); len(problems) != 0 {
		t.Fatalf("假飞书收到不合规请求：%s", strings.Join(problems, "\n"))
	}
	// 没有飞书来源的事项不能回复：请求真实经过解析、校验、错误处理和请求日志，正文同样不得落盘。
	ui.mustErr("", p.MethodItemsReplySource, p.ItemsReplySourceParams{MutationParams: p.MutationParams{RequestID: "i2-reply"}, ItemID: id, Text: reply}, p.CodeBadRequest)
	var pairing p.CodeResult
	ui.mustOK("", p.MethodFeishuPairingCode, p.MutationParams{RequestID: "i2-pairing"}, &pairing)
	if len(pairing.Code) != 6 {
		t.Fatalf("配对码应为 6 位数字：%q", pairing.Code)
	}
	var sent p.ItemsReplySourceResult
	replyParams := p.ItemsReplySourceParams{MutationParams: p.MutationParams{RequestID: "i2-reply-sent"}, ItemID: feishuID, Text: reply}
	ui.mustOK("", p.MethodItemsReplySource, replyParams, &sent)
	if sent.State != "sent" || sent.OutboundID != "i2-reply-sent" || sent.Cursor <= 0 {
		t.Fatalf("回复应成功：%+v", sent)
	}
	// 同一个 request_id 重放：按记录状态返回，不再发送。
	var again p.ItemsReplySourceResult
	ui.mustOK("", p.MethodItemsReplySource, replyParams, &again)
	if again.State != "sent" || again.OutboundID != "i2-reply-sent" {
		t.Fatalf("重放应返回 sent：%+v", again)
	}
	if replies := fake.Replies(); len(replies) != 1 || replies[0].UUID != "i2-reply-sent" || !replies[0].InThread || replies[0].ContentType != "post" ||
		!strings.Contains(replies[0].Content, reply) || strings.Contains(replies[0].Content, `"tag":"at"`) {
		t.Fatalf("飞书应只收到一次话题内的字面回复：%+v", replies)
	}

	secrets := map[string]string{
		"ui token": s.uiToken, "作废的 token": old, "token": s.credential("worker").Token, "来源 token": s.credential("bot").Token,
		"租约": r.Lease, "重新发放码": code.Code, "App Secret": secret, "回复正文": reply, "回复摘录": reply[:24], "配对码": pairing.Code,
		"假飞书 token": fake.Token,
	}
	private := map[string]string{"回答摘录": answer[:24], "打回摘录": feedback[:24], "飞书消息正文": "I2FEISHUEVENT"}

	// Secret 的落盘位置：钥匙串不可用时退到 0700 目录里的 0600 文件，并记活动记录（§9.4.1）。
	secretsDir := filepath.Join(s.d.Data, "secrets")
	if fi, err := os.Lstat(secretsDir); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("secrets 目录应为 0700：%v %v", fi, err)
	}
	fallback := filepath.Join(secretsDir, "feishu.json")
	if fi, err := os.Lstat(fallback); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("secrets/feishu.json 应为 0600：%v %v", fi, err)
	}
	if b, err := os.ReadFile(fallback); err != nil || !bytes.Contains(b, []byte(secret)) {
		t.Fatalf("退路文件应保存 App Secret：%v %q", err, b)
	}
	if n := strings.TrimSpace(string(i2Query(s, filepath.Join(s.d.Data, "loopback.db"),
		"SELECT count(*) FROM event_log WHERE text = '飞书密钥已保存到受限的本机文件'"))); n != "1" {
		t.Errorf("改用文件退路时应记一条活动记录：count=%s", n)
	}

	db := filepath.Join(s.d.Data, "loopback.db")
	wal := i2Read(t, db+"-wal")
	if !bytes.Contains(wal, []byte(feedback)) {
		t.Fatal("未检索到包含本轮打回记录的 WAL")
	}
	i2AssertAbsent(t, "活动 WAL", wal, secrets)
	i2AssertAbsent(t, "迁移前主库", i2Read(t, db), secrets)
	export, _ := i2Export(ui)
	oldProc := s.p
	backup := i2Backup(s)
	ui = s.ui()
	// 迁移备份前的重启让适配器重新连接假飞书（长连接、补齐、重发同一条消息被去重）：每次连接都是真实握手与鉴权。
	sub2 := s.subscribe()
	sub2.waitFor("重启后飞书来源重新 ok", func() bool {
		src, ok := sub2.sources["src_feishu"]
		return ok && src.Status == p.SourceOK
	})
	sub2.mu.Lock()
	items := 0
	for _, it := range sub2.items {
		if it.Origin.SourceType == p.SourceTypeFeishu {
			items++
		}
	}
	sub2.mu.Unlock()
	if items != 1 {
		t.Errorf("重发的同一条飞书消息不应再建事项：%d", items)
	}
	sub2.close()
	if sockets, tokens, history := fake.Counts(); sockets < 2 || tokens < 1 || history < 1 {
		t.Errorf("适配器应真实走过长连接、鉴权与补齐：sockets=%d tokens=%d history=%d", sockets, tokens, history)
	}
	if problems := fake.Problems(); len(problems) != 0 {
		t.Errorf("假飞书收到不合规请求：%s", strings.Join(problems, "\n"))
	}
	for _, proc := range []*daemonProc{oldProc, s.p} {
		if n := strings.Count(proc.stderr.String(), "event-dispatch is ready"); n > 1 {
			t.Errorf("SDK 分发器应每个进程只构造一次，stdout 出现 %d 次", n)
		}
	}

	// 导出（§13.4）：不含任何秘密与回复正文；回答与打回意见留在业务字段里。
	i2AssertAbsent(t, "导出", export, secrets)
	var doc struct {
		Items []struct {
			ID             string            `json:"id"`
			Exchanges      []p.Exchange      `json:"exchanges"`
			ReworkFeedback *string           `json:"rework_feedback"`
			Timeline       []p.TimelineEvent `json:"timeline"`
		} `json:"items"`
	}
	if err := json.Unmarshal(export, &doc); err != nil {
		t.Fatal(err)
	}
	var exported bool
	for _, it := range doc.Items {
		if it.ID != id {
			continue
		}
		exported = true
		if len(it.Exchanges) != 1 || it.Exchanges[0].Answer == nil || *it.Exchanges[0].Answer != answer || it.ReworkFeedback == nil || *it.ReworkFeedback != feedback {
			t.Errorf("导出应保留回答与打回意见：exchanges=%+v rework_feedback=%v", it.Exchanges, it.ReworkFeedback)
		}
		// §5.3 T16 规定的时间线文案收录打回意见的前 30 字，它同样允许入库和导出。
		var excerpt bool
		for _, ev := range it.Timeline {
			if ev.Type == p.TLItemRejected && ev.Text == "你打回修改："+strings.Repeat("f", 29)+"…" {
				excerpt = true
			}
		}
		if !excerpt {
			t.Errorf("导出的时间线缺少 §5.3 T16 的打回摘录：%+v", it.Timeline)
		}
	}
	if !exported {
		t.Fatalf("导出里没有 %s", id)
	}

	// 同时查看原始文件和 SQLite 解码后的记录，覆盖跨溢出页的值。
	for _, path := range []string{db, backup} {
		i2AssertAbsent(t, filepath.Base(path), i2Read(t, path), secrets)
		dump := i2Query(s, path, ".dump")
		if !bytes.Contains(dump, []byte(answer)) || !bytes.Contains(dump, []byte(feedback)) {
			t.Fatalf("%s 缺少本次业务记录", path)
		}
		i2AssertAbsent(t, filepath.Base(path)+" SQL", dump, secrets)
	}
	sum := sha256.Sum256([]byte(reply))
	got := strings.TrimSpace(string(i2Query(s, db, "SELECT quote(text_sha256) FROM outbound")))
	if got != "'"+hex.EncodeToString(sum[:])+"'" {
		t.Errorf("Outbound 应只存回复正文的哈希：text_sha256=%q", got)
	}
	if row := strings.TrimSpace(string(i2Query(s, db, "SELECT state, quote(provider_message_id), quote(error) FROM outbound"))); row != "sent|'om_i2_sent_1'|NULL" {
		t.Errorf("Outbound 成功行应为 sent 且无错误：%q", row)
	}
	// 时间线只记「你回复了来源」，没有正文或摘录（AM-029）。
	var feishuItem p.ItemsGetResult
	ui.mustOK("", p.MethodItemsGet, p.ItemsGetParams{ItemID: feishuID}, &feishuItem)
	var replyEvents int
	if feishuItem.Item.Timeline != nil {
		for _, ev := range *feishuItem.Item.Timeline {
			if ev.Type == p.TLItemReplySent {
				replyEvents++
				if ev.Text != "你回复了来源" || len(ev.Data) != 0 {
					t.Errorf("item.reply_sent 不得保存正文：%+v", ev)
				}
			}
		}
	}
	if replyEvents != 1 {
		t.Errorf("应有且只有一条 item.reply_sent：%d", replyEvents)
	}
	if origin := feishuItem.Item.Origin; origin.ChannelLabel != "飞书 · "+fake.ChatName || origin.SenderLabel == nil || *origin.SenderLabel != fake.UserName ||
		origin.Trust != p.TrustThirdParty || origin.Ref == nil || origin.Ref.MessageID == nil || *origin.Ref.MessageID != fake.eventID {
		t.Errorf("飞书事项的 origin 不符合 §9.4.4：%+v", origin)
	}

	// 打回意见可以入库：智能体与 App 照常读到它。
	s.ctlJSON(&task, "--agent", "worker", "tasks", "get", id)
	if task.Task.ReworkFeedback == nil || *task.Task.ReworkFeedback != feedback {
		t.Errorf("智能体应读到打回意见：%v", task.Task.ReworkFeedback)
	}
	if v := i2Item(ui, id); v.ReworkFeedback == nil || *v.ReworkFeedback != feedback {
		t.Errorf("App 应读到打回意见：%v", v.ReworkFeedback)
	}

	// 日志边界：服务日志里既没有秘密和回复正文，也没有回答与打回意见。日志开到了 debug，每个请求都有一行。
	logs, err := filepath.Glob(filepath.Join(s.d.Data, "logs", "*"))
	if err != nil || len(logs) == 0 {
		t.Fatal("缺少服务日志")
	}
	var logged bytes.Buffer
	for _, path := range logs {
		b := i2Read(t, path)
		i2AssertAbsent(t, "服务日志 "+filepath.Base(path), b, secrets)
		i2AssertAbsent(t, "服务日志 "+filepath.Base(path), b, private)
		logged.Write(b)
	}
	for _, method := range []p.Method{p.MethodItemsAnswer, p.MethodItemsReject, p.MethodItemsReplySource, p.MethodFeishuConfigure, p.MethodFeishuPairingCode} {
		if !bytes.Contains(logged.Bytes(), []byte(`"method":"`+string(method)+`"`)) {
			t.Errorf("服务日志缺少 %s 的请求记录", method)
		}
	}
	for _, proc := range []*daemonProc{oldProc, s.p} {
		b := []byte(proc.stderr.String())
		i2AssertAbsent(t, "服务进程输出", b, secrets)
		i2AssertAbsent(t, "服务进程输出", b, private)
	}
}
