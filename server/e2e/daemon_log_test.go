package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/platform"
	"github.com/csh0101/loopback/server/internal/protocol"
)

// TestI1_Log_FileAndRedaction：服务日志写到 <data_dir>/logs/loopbackd.log（JSON Lines，字段 ts、level、msg），
// 测试故意放进请求的 token、ui.token、参数里的秘密都不出现在日志里（§15、CR-3、L-01 抽查）。
func TestI1_Log_FileAndRedaction(t *testing.T) {
	d := newDaemonDirs(t)
	d.Extra = append(d.Extra, config.EnvLogLevel+"=debug") // 成功的请求也记一行
	p := startDaemon(t, d)
	c := p.waitDial(d.Socket)
	c.hello()
	ui := strings.TrimSpace(string(readFile(t, filepath.Join(d.Data, config.UITokenFile))))

	secrets := []string{
		"tok_I1SECRETenvelope0123456789abcdef",
		"lease_I1SECRETparam0123456789abcdef",
		"I1SECRET正文：请不要写进日志",
		"I1SECRETbadjson0123456789",
		ui,
		"I1SECRETfeishu-app-secret",
	}
	c.call(secrets[0], protocol.MethodStatus, protocol.StatusParams{}, nil)
	c.call(ui, protocol.MethodStatus, protocol.StatusParams{}, nil)
	c.call(secrets[0], protocol.MethodTasksList, map[string]any{}, nil)
	c.call(secrets[0], protocol.MethodItemsCreate, map[string]any{"title": "标题", "body": secrets[2], "lease": secrets[1],
		"token": secrets[0], "request_id": "rq-I1-1"}, nil)
	c.call(secrets[0], protocol.MethodTasksSubmit, map[string]any{"task_id": "task_001", "lease": secrets[1],
		"summary": secrets[2], "request_id": "rq-I1-2"}, nil)
	c.call(ui, protocol.MethodFeishuConfigure, map[string]any{"app_secret": secrets[5]}, nil)
	c.raw([]byte(`{"v":1,"id":"bad","method":"status","token":"` + secrets[3] + `",`)) // 信封不合法
	p.stop()

	logPath := filepath.Join(platform.LogDir(d.Data), platform.LogFileName)
	raw := readFile(t, logPath)
	if m := mode(t, logPath); m.Perm()&0o077 != 0 {
		t.Fatalf("日志文件权限 %v 对其他用户可读", m)
	}
	if m := mode(t, filepath.Dir(logPath)); m.Perm() != 0o700 {
		t.Fatalf("日志目录权限 %v", m)
	}
	for _, s := range secrets {
		if s != "" && bytes.Contains(raw, []byte(s)) {
			t.Fatalf("日志含有秘密 %q：\n%s", s, raw)
		}
	}
	var requests, lines int
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		lines++
		var rec map[string]any
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			t.Fatalf("不是 JSON Lines：%s", sc.Text())
		}
		for _, k := range []string{"ts", "level", "msg"} {
			if _, ok := rec[k]; !ok {
				t.Fatalf("缺少字段 %s：%s", k, sc.Text())
			}
		}
		if rec["msg"] == "request" {
			requests++
		}
	}
	if lines == 0 || requests < 5 {
		t.Fatalf("日志行数 %d，请求记录 %d：\n%s", lines, requests, raw)
	}
	if !bytes.Contains(raw, []byte("loopbackd 启动")) || !bytes.Contains(raw, []byte("loopbackd 已退出")) {
		t.Fatalf("缺少启动或退出记录：\n%s", raw)
	}
	// stderr 只在服务日志打开之前使用。
	for _, s := range secrets {
		if s != "" && strings.Contains(p.stderr.String(), s) {
			t.Fatalf("stderr 含有秘密 %q", s)
		}
	}
}
