package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	p "github.com/csh0101/loopback/server/internal/protocol"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestE2E06Notifications(t *testing.T) {
	s := i2Start(t)
	ui := s.ui()
	a := s.agent(ui, "worker")
	src := p.SourceIDCLIPrefix + s.source(ui, "bot")
	ui.mustOK("", p.MethodSettingsPatch, p.SettingsPatchParams{Changes: p.Settings{p.SettingNotifyDND: false}}, nil)
	sub := s.subscribe()
	review := func(title string) string {
		id := i2Assigned(ui, a, title)
		r := i2Next(s)
		i2Held(s, r, nil, "submit", "--summary", title)
		return id
	}
	ack := func(n p.Notify) { ui.mustOK("", p.MethodNotifyAck, p.NotifyAckParams{IDs: []string{n.ID}}, nil) }
	id := review("在线")
	sub.waitFor("review", func() bool {
		for _, n := range sub.notifies {
			if n.Category == p.NotifyReview && n.ItemID != nil && *n.ItemID == id {
				return true
			}
		}
		return false
	})
	for _, n := range sub.notifiesCopy() {
		ack(n)
	}
	sub.consistent(ui, id)
	sub.close()
	id1 := review("离开一")
	id2 := review("离开二")
	s.ctlJSON(nil, "--source", "bot", "sources", "report", "--status", "auth_failed")
	ui.mustOK("", p.MethodSourcesRemove, p.SourceIDParams{SourceID: src}, nil)
	sub = s.subscribe()
	sub.waitFor("离开期间汇总", func() bool { return len(sub.notifies) > 0 })
	ns := sub.notifiesCopy()
	if len(ns) != 1 || ns[0].Title != "离开期间：2 件事项需要你" || ns[0].Category != p.NotifySummary {
		t.Fatalf("unexpected notifications: %+v", ns)
	}
	ack(ns[0])
	sub.consistent(ui, id1, id2)
	id = review("重连后")
	sub.waitFor("reconnected review", func() bool {
		for _, n := range sub.notifies {
			if n.ItemID != nil && *n.ItemID == id {
				return true
			}
		}
		return false
	})
	if len(sub.notifiesCopy()) != 2 {
		t.Fatal("unexpected extra notifications")
	}
}
func i2Export(ui *conn) ([]byte, int) {
	ui.t.Helper()
	var b bytes.Buffer
	var cursor *string
	for i := 1; i <= 1000; i++ {
		var r p.DataExportResult
		ui.mustOK("", p.MethodDataExport, p.DataExportParams{Cursor: cursor}, &r)
		b.WriteString(r.Chunk)
		cursor = r.Next
		if cursor == nil {
			if !json.Valid(b.Bytes()) {
				ui.t.Fatal("invalid export")
			}
			return b.Bytes(), i
		}
	}
	ui.t.Fatal("export never ended")
	return nil, 0
}
func i2Backup(s *i2Sys) string {
	s.t.Helper()
	// 在隔离库上重建 v2 的 schema，让真实 loopbackd 在启动迁移中生成备份。
	s.p.stop()
	// AM-041 后当前库是 v4：先删掉 v4 的表和列，再删 v3 的 orphaned_at，才能真实模拟 v2。
	const v2 = "BEGIN; DROP TABLE folo_favorites; DROP TABLE research_candidates; " +
		"ALTER TABLE event_log DROP COLUMN research; ALTER TABLE items DROP COLUMN research_json; " +
		"ALTER TABLE artifacts DROP COLUMN orphaned_at; " +
		"UPDATE meta SET value='2' WHERE key='schema_version'; PRAGMA user_version=2; COMMIT;"
	cmd := exec.Command("/usr/bin/sqlite3", filepath.Join(s.d.Data, "loopback.db"), v2)
	cmd.Env = s.d.env()
	if b, err := cmd.CombinedOutput(); err != nil {
		s.t.Fatalf("prepare v2 fixture: %v %s", err, b)
	}
	s.boot()
	files, err := filepath.Glob(filepath.Join(s.d.Data, "backups", "loopback-v2-*.db"))
	if err != nil || len(files) != 1 {
		s.t.Fatalf("expected one migration backup, got %v (%v)", files, err)
	}
	return files[0]
}
func i2CheckExportFields(t *testing.T, v any) {
	t.Helper()
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			switch k {
			case "token", "token_hash", "lease", "lease_hash", "app_secret", "pairing_code", "reissue_code":
				t.Errorf("credential field in export: %s", k)
			}
			i2CheckExportFields(t, child)
		}
	case []any:
		for _, child := range x {
			i2CheckExportFields(t, child)
		}
	}
}
func TestE2E07ExportClear(t *testing.T) {
	s := i2Start(t)
	ui := s.ui()
	a := s.agent(ui, "worker")
	src := p.SourceIDCLIPrefix + s.source(ui, "bot")
	ui.mustOK("", p.MethodRoutesAdd, p.RouteParams{ClientID: a, SourceID: src}, nil)
	id := i2Assigned(ui, a, "导出")
	file := i2Artifact(s, ui, i2Next(s))
	for i := 0; i < 45; i++ {
		i2Create(ui, strings.Repeat("项", 100), p.AssignTo{Kind: p.AssignToSelf})
	}
	b, n := i2Export(ui)
	if n < 2 || !bytes.Contains(b, []byte(id)) {
		t.Fatal("expected multi-part export")
	}
	// The Feishu adapter is outside I2. Even on this fresh instance the export
	// must not define fields for storing credentials or pairing material.
	var document any
	if err := json.Unmarshal(b, &document); err != nil {
		t.Fatal(err)
	}
	i2CheckExportFields(t, document)
	for _, tok := range []string{s.uiToken, s.credential("worker").Token, s.credential("bot").Token} {
		if bytes.Contains(b, []byte(tok)) {
			t.Fatal("export contains credentials")
		}
	}
	backup := i2Backup(s)
	ui = s.ui()
	log := filepath.Join(s.d.Data, "logs", "loopbackd.log")
	f, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("i2-before-clear\n")
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	sub := s.subscribe()
	ui.mustOK("", p.MethodDataClear, p.DataClearParams{Confirm: p.DataClearConfirm}, nil)
	sub.waitClosed()
	mustNotExist(t, file)
	mustNotExist(t, backup)
	if b, err := os.ReadFile(log); err != nil || bytes.Contains(b, []byte("i2-before-clear")) {
		t.Fatal("log purge", err)
	}
	sub = s.subscribe()
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if len(sub.items) != 0 || len(sub.clients) != 2 || len(sub.routes) != 1 || sub.routes[0].SourceID != src || sub.routes[0].ClientID != a {
		t.Fatal("clear failed to preserve configuration")
	}
}

// Observe the real CLI request on its isolated Unix socket before restarting the daemon.
func i2Observe(s *i2Sys, method p.Method) (string, <-chan p.Request) {
	s.t.Helper()
	path := filepath.Join(s.d.Base, string(method)+".sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { l.Close() })
	seen := make(chan p.Request, 8)
	go func() {
		for {
			client, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer client.Close()
				srv, err := net.Dial("unix", s.d.Socket)
				if err != nil {
					return
				}
				defer srv.Close()
				go func() {
					defer srv.Close()
					r := bufio.NewReader(client)
					for {
						line, err := r.ReadBytes('\n')
						if err != nil {
							return
						}
						if _, err = srv.Write(line); err != nil {
							return
						}
						var req p.Request
						if json.Unmarshal(line, &req) == nil && req.Method == method {
							seen <- req
						}
					}
				}()
				_, _ = io.Copy(client, srv)
			}()
		}
	}()
	return path, seen
}
func i2Seen(t *testing.T, ch <-chan p.Request) p.Request {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(i2Deadline):
		t.Fatal("wait request absent")
		return p.Request{}
	}
}
func TestE2E08Restart(t *testing.T) {
	s := i2Start(t)
	ui := s.ui()
	a := s.agent(ui, "worker")
	path, ch := i2Observe(s, p.MethodTasksClaim)
	cli := s.ctlAsync("--json", "--socket", path, "--agent", "worker", "tasks", "next", "--wait", "25")
	before := i2Seen(t, ch)
	s.restart()
	after := i2Seen(t, ch)
	if !bytes.Equal(before.Params, after.Params) {
		t.Fatal("claim params changed on reconnect")
	}
	ui = s.ui()
	id := i2Assigned(ui, a, "重启")
	second := i2Assigned(ui, a, "下一件")
	o := cli.wait(t)
	if o.Code != 0 {
		t.Fatal(o.Stderr)
	}
	var r p.TaskLeaseResult
	i2DecodeOne(t, o, &r)
	var cp p.TasksClaimParams
	if err := json.Unmarshal(before.Params, &cp); err != nil || cp.RequestID == "" {
		t.Fatal("missing request id")
	}
	// 领取结果已经提交；在另一个进程重放，验证幂等结果已持久化。
	s.restart()
	ui = s.ui()
	var replay p.TaskLeaseResult
	s.raw().mustOK(s.credential("worker").Token, p.MethodTasksClaim, cp, &replay)
	if r.Task.ID != id || replay.Task.ID != id || replay.Lease == r.Lease || i2Item(ui, second).State != p.StatePending {
		t.Fatal("claim replay")
	}
	var ask p.TaskResult
	i2Held(s, replay, &ask, "ask", "--question", "继续？")
	path, ch = i2Observe(s, p.MethodTasksWait)
	cli = s.ctlAsync("--json", "--socket", path, "--agent", "worker", "tasks", "wait", "--task", id, "--lease", replay.Lease, "--after", fmt.Sprint(ask.Cursor), "--timeout", "25")
	for attempt := 0; attempt < 2; attempt++ {
		if attempt == 1 {
			s.restart()
		}
		req := i2Seen(t, ch)
		var wp p.TasksWaitParams
		if err := json.Unmarshal(req.Params, &wp); err != nil || wp.TaskID == nil || *wp.TaskID != id ||
			wp.Lease == nil || *wp.Lease != replay.Lease || wp.AfterCursor == nil || *wp.AfterCursor != ask.Cursor ||
			wp.TimeoutS == nil || *wp.TimeoutS < 1 || *wp.TimeoutS > 25 {
			t.Fatal("重连前后的 wait 必须继续等待同一事项、租约和游标")
		}
	}
	ui = s.ui()
	ui.mustOK("", p.MethodItemsAnswer, p.ItemsAnswerParams{ItemID: id, Text: "继续", ExpectedVersion: i2Version(ui, id)}, nil)
	o = cli.wait(t)
	if o.Code != 0 {
		t.Fatal(o.Stderr)
	}
	var wr p.TasksWaitResult
	i2DecodeOne(t, o, &wr)
	if wr.Reason != p.WaitAnswered {
		t.Fatal(wr.Reason)
	}
}

// AM-038（D-P21-3）：已知群的历史接口被拒（230027，应用没有「获取群组中所有消息」权限）时，重连后的补齐
// 只记 gap 与活动记录，来源回到 ok 且不再反复断开。真机上第一条群消息进入索引后的每次重连都会走到这里。
func TestE2E10FeishuHistoryDeniedKeepsConnection(t *testing.T) {
	fake := i2StartFakeFeishu(t)
	s := i2StartEnv(t, EnvFeishuBaseURL+"="+fake.URL())
	ui := s.ui()
	sub := s.subscribe()
	secret := fake.Secret
	ui.mustOK("", p.MethodFeishuConfigure, p.FeishuConfigureParams{AppID: fake.AppID, AppSecret: &secret, MutationParams: p.MutationParams{RequestID: "i2-configure"}}, nil)
	sub.waitFor("飞书来源 ok 且实时群消息建成事项", func() bool {
		if src, ok := sub.sources["src_feishu"]; !ok || src.Status != p.SourceOK {
			return false
		}
		for _, it := range sub.items {
			if it.Origin.SourceType == p.SourceTypeFeishu {
				return true
			}
		}
		return false
	})
	fake.denyHistory.Store(true)
	socketsBefore, _, historyBefore := fake.Counts()
	// 用同一 App ID 再保存一次（不带 Secret）会唤醒重连：状态短暂 disconnected 后必须回到 ok，补齐恰好一次。
	ui.mustOK("", p.MethodFeishuConfigure, p.FeishuConfigureParams{AppID: fake.AppID, MutationParams: p.MutationParams{RequestID: "i2-configure-again"}}, nil)
	sub.waitFor("历史被拒后重新进入 ok", func() bool {
		src, ok := sub.sources["src_feishu"]
		_, _, history := fake.Counts()
		return ok && src.Status == p.SourceOK && history == historyBefore+1
	})
	// 之后不再反复断开：3 秒内没有新的长连接、没有新的补齐请求，状态仍是 ok。
	time.Sleep(3 * time.Second)
	socketsAfter, _, historyAfter := fake.Counts()
	sub.mu.Lock()
	src, ok := sub.sources["src_feishu"]
	status := src.Status
	sub.mu.Unlock()
	if !ok || status != p.SourceOK || historyAfter != historyBefore+1 || socketsAfter != socketsBefore+1 {
		t.Fatalf("连接应保持：status=%+v sockets=%d→%d history=%d→%d", status, socketsBefore, socketsAfter, historyBefore, historyAfter)
	}
	if problems := fake.Problems(); len(problems) != 0 {
		t.Fatalf("假飞书收到不合规请求：%s", strings.Join(problems, "\n"))
	}
	db := filepath.Join(s.d.Data, "loopback.db")
	if n := strings.TrimSpace(string(i2Query(s, db, "select count(*) from event_log where text='飞书有群聊历史暂时无法读取'"))); n != "1" {
		t.Fatalf("活动记录应恰好一条，实际 %q", n)
	}
	// 水位不动：待补的 gap 正好落在水位处，水位消息仍是那条实时消息，没有因为补齐被拒而前进或倒退。
	if n := strings.TrimSpace(string(i2Query(s, db, "select (select value from meta where key='feishu.history_gap."+fake.chatID+"') = (select watermark_time from feishu_chats where chat_id='"+fake.chatID+"')"))); n != "1" {
		t.Fatalf("gap 应等于水位，实际比较结果 %q", n)
	}
	if n := strings.TrimSpace(string(i2Query(s, db, "select watermark_message_id from feishu_chats where chat_id='"+fake.chatID+"'"))); n != fake.eventID {
		t.Fatalf("水位消息应仍是实时那条 %s，实际 %q", fake.eventID, n)
	}
}
