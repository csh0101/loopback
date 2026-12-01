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

// TestE2E09Plaintext 是 §19 X-04 的全文检索（AM-025 口径）：
//   - App Secret、token、租约、配对码、重新发放码：数据库文件、WAL、备份、服务日志、导出文本里都不能出现；
//   - 回复正文：同上——Outbound 只存正文哈希，不写日志，也不进导出；
//   - 回答与打回意见：按 §4、§13.4 可以入库和导出，业务字段必须保留，但不得写进服务日志。
func TestE2E09Plaintext(t *testing.T) {
	s := i2Start(t)
	ui := s.ui()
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
	// 回复来源与飞书配置属于 P16，这个服务端还没有实现。不管它怎么答复，请求里的正文都不能落盘：
	// 每个请求都真实经过了解析、校验、错误处理和请求日志。
	reply := strings.Repeat("r", 48) + "-i2-private-reply"
	secret := strings.Repeat("s", 48) + "-i2-private-app-secret"
	replyErr := ui.call("", p.MethodItemsReplySource, p.ItemsReplySourceParams{MutationParams: p.MutationParams{RequestID: "i2-reply"}, ItemID: id, Text: reply}, nil)
	ui.call("", p.MethodFeishuConfigure, p.FeishuConfigureParams{AppID: "cli_i2", AppSecret: &secret}, nil)
	var pairing p.CodeResult
	pairingErr := ui.call("", p.MethodFeishuPairingCode, p.MutationParams{RequestID: "i2-pairing"}, &pairing)

	secrets := map[string]string{
		"ui token": s.uiToken, "作废的 token": old, "token": s.credential("worker").Token, "来源 token": s.credential("bot").Token,
		"租约": r.Lease, "重新发放码": code.Code, "App Secret": secret, "回复正文": reply, "回复摘录": reply[:24],
	}
	if pairingErr == nil {
		secrets["配对码"] = pairing.Code
	}
	private := map[string]string{"回答摘录": answer[:24], "打回摘录": feedback[:24]}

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
	if (replyErr == nil || got != "") && got != "'"+hex.EncodeToString(sum[:])+"'" {
		t.Errorf("Outbound 应只存回复正文的哈希：text_sha256=%q", got)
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
