package e2e

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

// i2AssertAbsent 断言 where（用 b 的内容表示）里没有 values 中任何一项的明文（判法见 i2PlaintextHits）。
func i2AssertAbsent(t *testing.T, where string, b []byte, values map[string]string) {
	t.Helper()
	for kind, want := range values {
		if want == "" {
			t.Fatalf("缺少用于检索的%s", kind)
		}
		for _, off := range i2PlaintextHits(b, want) {
			t.Errorf("%s 里出现了%s的明文：%s", where, kind, i2HitContext(b, want, off))
		}
	}
}

// i2TokenChars 是可能紧贴在一个 6 位码前面的 ASCII 字符：字母、数字、小数点。
const i2TokenChars = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz."

// i2SixDigitCode 报告 want 是否是协议规定的一次性码形态：恰好 6 位十进制数字（§6.3 重新发放码、§9.4 配对码）。
func i2SixDigitCode(want string) bool {
	if len(want) != 6 {
		return false
	}
	for i := 0; i < len(want); i++ {
		if want[i] < '0' || want[i] > '9' {
			return false
		}
	}
	return true
}

// i2PlaintextHits 返回 want 以明文出现在 b 里的全部偏移。
//
// 不是 6 位码的秘密（token、租约、App Secret、回复正文及其摘录）每次出现都算：它们不可能偶然出现在 SHA-256 十六进制摘要或
// 时间戳里，没有需要抑制的误报；若也按左邻过滤，紧贴在以字母、数字结尾的前一列后面就会漏报（如 clients 行里 token_hash
// 紧跟 state='approved' 的 d）。
//
// 6 位码只在左邻（若有）不是字母、数字或小数点时才算。不能直接用 bytes.Contains：配对码与重新发放码是随机的 6 位数字，
// 而数据库与 WAL 里合法地存着 SHA-256 十六进制摘要（token_hash、reissue_code_hash、lease_hash、params_sha256、text_sha256）
// 和微秒精度的时间戳（pairing_windows）。每个 64 位十六进制串平均含 3.5 个纯数字的 6 位窗口，WAL 在 checkpoint 前还保留
// 每一版页：TestE2E09Plaintext 读到的活动 WAL 一次实测有 87 个这样的窗口，逐字节子串检索对两个 6 位码的误报率约为
// 87 × 2 × 10⁻⁶ ≈ 2 × 10⁻⁴/次。这些窗口的左邻只会是字母、数字或小数点：摘要内部的窗口左邻是十六进制字符，摘要开头的窗口
// 左邻是前一列的末字符（如方法名 tasks.submit 的 t），小数部分的窗口左邻是小数点。
//
// 这条过滤的盲区：6 位码若是某一列值的开头、而前一列的最后一个字节是字母、数字或小数点，原始字节里就看不出来。
// SQLite 记录的头部长度与串类型字节都在正文之前，正文里各列的值首尾相接，所以「独立 TEXT 列」的左邻不是串类型字节，
// 而是前一列的末字节：credential_gen=1（串类型 9，无正文）的 clients 行里 reissue_code_hash 紧跟 token_hash 的最后一个
// 十六进制字符；event_log.text 紧跟 at 的 'Z'。这些形态由 .dump 检索覆盖（SQL 引号包裹每个值）：TestE2E09Plaintext 在
// 重新发放码仍在库里时与备份后各做一次。右邻不检查：下一列的字节紧随其后，可能以数字开头（例如过期时间）。
// 代价是紧贴在字母、数字或小数点后面的码（如 "pair123456"、"00123456"）不会被识别，这些不是协议规定的 6 位码本身。
func i2PlaintextHits(b []byte, want string) []int {
	if want == "" {
		return nil
	}
	filterByLeft := i2SixDigitCode(want)
	var hits []int
	for off := 0; ; {
		i := bytes.Index(b[off:], []byte(want))
		if i < 0 {
			return hits
		}
		i += off
		if !filterByLeft || i == 0 || strings.IndexByte(i2TokenChars, b[i-1]) < 0 {
			hits = append(hits, i)
		}
		off = i + 1
	}
}

// i2HitContext 描述 want 在 b 的 off 处的出现：前后各 32 字节的十六进制与可打印形式；
// b 是 SQLite WAL 时再给出所属帧序号与页号（32 字节文件头，之后每帧 24 字节帧头加一页），便于对照 .dump 定位记录。
func i2HitContext(b []byte, want string, off int) string {
	lo, hi := max(off-32, 0), min(off+len(want)+32, len(b))
	return fmt.Sprintf("offset=%d hex=%x bytes=%q%s", off, b[lo:hi], b[lo:hi], i2WALFrame(b, off))
}

// i2WALFrame 报告 WAL 文件偏移 off 所属的帧与页；b 不是 WAL 时返回空串。
func i2WALFrame(b []byte, off int) string {
	if len(b) < 32 || (!bytes.Equal(b[0:4], []byte{0x37, 0x7f, 0x06, 0x82}) && !bytes.Equal(b[0:4], []byte{0x37, 0x7f, 0x06, 0x83})) {
		return ""
	}
	pageSize := int(binary.BigEndian.Uint32(b[8:12]))
	if pageSize == 1 {
		pageSize = 65536
	}
	if pageSize < 512 || off < 32 {
		return " wal=header"
	}
	frame, in := (off-32)/(24+pageSize), (off-32)%(24+pageSize)
	if in < 24 {
		return fmt.Sprintf(" wal=frame#%d-header", frame)
	}
	start := 32 + frame*(24+pageSize)
	return fmt.Sprintf(" wal=frame#%d page=%d page_offset=%d", frame, binary.BigEndian.Uint32(b[start:start+4]), in-24)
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
	// 重新发放码只以哈希入库，用掉后 reissue_code_hash 即清空：它还在库里时做一次 SQL 检索，覆盖原始字节检索的盲区
	// （credential_gen=1 时该列紧跟 token_hash 的十六进制末字符，见 i2PlaintextHits）。同一事务写入的活动记录必须在 .dump 里，
	// 否则这次检索没有读到 WAL。
	reissueDump := i2Query(s, filepath.Join(s.d.Data, "loopback.db"), ".dump")
	if !bytes.Contains(reissueDump, []byte("已为 worker 生成重新发放凭据的码")) {
		t.Fatal("重新发放码有效期间的 .dump 缺少同一事务写入的活动记录")
	}
	i2AssertAbsent(t, "重新发放码有效期间的数据库 SQL", reissueDump, map[string]string{"重新发放码": code.Code})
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

// TestE2E09PlaintextTokenRule 固定 i2PlaintextHits 的判法：SHA-256 十六进制摘要、微秒时间戳、更长整数里的 6 位数字串
// 不算明文；JSON 字符串、句子里的数字照常算明文；不是 6 位码的秘密不按左邻过滤。SQLite 记录的样例取自
// TestE2E09Plaintext 的 clients 与 event_log 行在 WAL 里的真实字节（头部长度与串类型字节在正文之前，各列值首尾相接）。
func TestE2E09PlaintextTokenRule(t *testing.T) {
	// 人造的 64 位十六进制摘要，含两个纯数字窗口（475674240、872607），形态同活动 WAL 里的 token_hash。
	const digest = "a1466d66beff5325a4f67694f3dc5e1f475674240b0e2a872607c0482bc341f"
	const token = "i2-FAKE-TOKEN-abcdefghijklmnopqrstuvw"
	const dumpRow = "INSERT INTO clients VALUES('cli_X','agent','worker','worker','W','approved','" + digest + "',1,'123456','2026-12-01T15:23:52.530Z');"
	const dumpEvent = "INSERT INTO event_log VALUES(7,'2026-12-01T15:13:52.530Z','123456 已生成');"
	cases := []struct {
		name string
		b    string
		want string
		hits []int
	}{
		{"摘要内部的窗口", "approved" + digest + "2026-12-01T14:59:36.520Z", "475674", nil},
		{"摘要内部的第二个窗口", "approved" + digest, "756742", nil},
		{"摘要以码开头、前面是方法名", "tasks.submit475674240b0e2a872607c0482bc341e", "475674", nil},
		{"摘要以码开头、前面不是字母数字（保守地报命中）", "\x00475674240b0e2a872607c0482bc341e", "475674", []int{1}},
		{"微秒时间戳的小数部分", `\"2026-12-01T14:59:36.520982Z\",\"end\"`, "520982", nil},
		{"更长整数的一部分", "00123456", "123456", nil},
		{"紧贴字母的码（不是协议规定的 6 位码本身）", "pair123456", "123456", nil},
		{"clients 行：credential_gen=2 的正文 0x02 之后是 reissue_code_hash", "approved" + digest + "\x021234562026-12-01T15:23:52.530Z", "123456", []int{len("approved"+digest) + 1}},
		// 以下是原始字节检索的盲区（由 TestE2E09Plaintext 的两次 .dump 检索覆盖），固定下来以免被当成已经覆盖。
		{"clients 行：credential_gen=1 无正文，reissue_code_hash 紧跟 token_hash 的十六进制末字符（盲区）", "approved" + digest + "1234562026-12-01T15:23:52.530Z", "123456", nil},
		{"event_log 行：text 以码开头，紧跟 at 的 'Z'（盲区）", "2026-12-01T15:13:52.530Z123456 已生成", "123456", nil},
		{".dump 里以 SQL 引号包裹的列值", dumpRow, "123456", []int{strings.Index(dumpRow, "'123456'") + 1}},
		{".dump 里 text 以码开头", dumpEvent, "123456", []int{strings.Index(dumpEvent, "'123456") + 1}},
		{"JSON 字符串", `{"code":"123456","cursor":7}`, "123456", []int{9}},
		{"JSON 数字", `{"code":123456,"cursor":7}`, "123456", []int{8}},
		{"句子里的数字", "配对码 123456，10 分钟内有效", "123456", []int{len("配对码 ")}},
		{"文件开头", "123456 abc", "123456", []int{0}},
		{"两处命中，第三处紧贴字母", "a 123456 b\n123456\tc123456", "123456", []int{2, 11}},
		{"没有出现", "nothing here", "123456", nil},
		// 不是 6 位码的秘密不按左邻过滤：它们不会偶然出现在摘要或时间戳里，而列值的首尾在记录里相接。
		{"token 明文紧跟 state='approved'（clients 行的 token_hash）", "approved" + token, token, []int{len("approved")}},
		{"token 明文紧跟摘要（credential_gen=1 之后的列）", digest + token, token, []int{len(digest)}},
		{"长秘密：前面是引号", `{"app_secret":"i2-fake-app-secret-never-persist-1"}`, "i2-fake-app-secret-never-persist-1", []int{15}},
		{"长秘密：前面是字母也报", "xi2-fake-app-secret-never-persist-1", "i2-fake-app-secret-never-persist-1", []int{1}},
		{"5 位数字串不按 6 位码过滤", "x12345", "12345", []int{1}},
	}
	for _, c := range cases {
		got := i2PlaintextHits([]byte(c.b), c.want)
		if fmt.Sprint(got) != fmt.Sprint(c.hits) {
			t.Errorf("%s：i2PlaintextHits(%q, %q) = %v，want %v", c.name, c.b, c.want, got, c.hits)
		}
	}
	for want, six := range map[string]bool{"123456": true, "012345": true, "12345": false, "1234567": false, "12345a": false, "": false} {
		if got := i2SixDigitCode(want); got != six {
			t.Errorf("i2SixDigitCode(%q) = %v，want %v", want, got, six)
		}
	}
	if hits := i2PlaintextHits([]byte("123456"), ""); len(hits) != 0 {
		t.Errorf("空串不应有命中：%v", hits)
	}

	// 命中上下文：偏移、前后字节，以及 WAL 里的帧与页。
	wal := make([]byte, 32+24+4096)
	copy(wal[0:4], []byte{0x37, 0x7f, 0x06, 0x82})
	binary.BigEndian.PutUint32(wal[8:12], 4096)
	binary.BigEndian.PutUint32(wal[32:36], 36)
	copy(wal[32+24+3796:], "1234562026-12-01")
	hits := i2PlaintextHits(wal, "123456")
	if len(hits) != 1 || hits[0] != 32+24+3796 {
		t.Fatalf("WAL 页内的码应命中一次：%v", hits)
	}
	if ctx := i2HitContext(wal, "123456", hits[0]); !strings.Contains(ctx, "offset=3852") || !strings.Contains(ctx, "wal=frame#0 page=36 page_offset=3796") {
		t.Errorf("命中上下文应含偏移与 WAL 帧页：%s", ctx)
	}
	if ctx := i2HitContext([]byte("x 123456 y"), "123456", 2); ctx != "offset=2 hex=78203132333435362079 bytes=\"x 123456 y\"" {
		t.Errorf("非 WAL 的命中上下文：%s", ctx)
	}
}
