package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// TestAM041RealFoloCandidateChain 是显式 opt-in 的真实链路验收：官方 folocli（只读）→ Real 适配器 →
// 研究同步 → 隔离实例 → 以 UI 身份经 RPC 读取 status.sources 与 research.list（候选计数）；
// 守护进程停止后再经 store 包只读核对 new 候选数与同步游标。
//
// 只有设置 LOOPBACK_FOLO_REAL_CHAIN=1 才运行。它使用真实 HOME 让官方 CLI 读取自己的登录配置（守护进程与测试都不读），
// 数据目录、socket、config、诊断目录全部隔离；测试只输出计数与布尔，不输出标题、作者、URL 或 ID，
// 并且无论 LOOPBACK_E2E_KEEP_DATA 如何都删除隔离目录，避免留存真实收藏内容。
// 可选 LOOPBACK_FOLO_REAL_CHAIN_EVIDENCE=<path> 写出只含计数与布尔的证据 JSON。
func TestAM041RealFoloCandidateChain(t *testing.T) {
	if os.Getenv("LOOPBACK_FOLO_REAL_CHAIN") != "1" {
		t.Skip("真实 Folo 链路：仅 LOOPBACK_FOLO_REAL_CHAIN=1 时运行")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Fatalf("无法确定 HOME：%v", err)
	}
	cfgPath := filepath.Join(home, ".folo", "config.json")
	if info, err := os.Stat(cfgPath); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("官方 CLI 登录配置不存在或权限不是 0600（未读取内容）：%v", err)
	}
	npx, err := exec.LookPath("npx")
	if err != nil || !strings.HasPrefix(npx, "/") {
		t.Fatalf("找不到 npx 的绝对路径：%v", err)
	}

	base, err := os.MkdirTemp("/tmp", "lbFolo-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = filepath.Walk(base, func(p string, info os.FileInfo, err error) error {
			if err == nil && info.IsDir() {
				_ = os.Chmod(p, 0o700)
			}
			return nil
		})
		_ = os.RemoveAll(base)
	})
	d := &daemonDirs{Base: base, Home: home, Data: filepath.Join(base, "data"), Socket: filepath.Join(base, "run", "d.sock"),
		Config: filepath.Join(base, "cfg"), Diag: filepath.Join(base, "diag"),
		Extra: []string{"LOOPBACK_FOLO_REAL=1", "LOOPBACK_FOLO_NPX=" + npx}}
	d.mkData(t)
	// 只读一页、每页一条，把真实请求压到最小；同步间隔拉满，测试期间不会再次访问网络。
	toml := "[ui]\nbundle_id = \"" + i2BundleID + "\"\n[folo]\nsync_page_size = 1\nmax_sync_pages = 1\n" +
		"sync_interval_seconds = 86400\nrequest_timeout_seconds = 60\n"
	if err := os.WriteFile(filepath.Join(d.Data, config.ConfigFile), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	s := &i2Sys{t: t, d: d}
	s.boot()
	b, err := os.ReadFile(filepath.Join(d.Data, config.UITokenFile))
	if err != nil {
		t.Fatal(err)
	}
	s.uiToken = strings.TrimSpace(string(b))
	ui := s.ui()
	// 连接需在 hello 中声明 research 能力，否则 research.* 按 METHOD_NOT_FOUND 隐藏（SPEC §6.5.5）。
	var hello protocol.HelloResult
	ui.mustOK("", protocol.MethodHello, protocol.HelloParams{Client: protocol.HelloClient{Kind: "app", Version: "e2e-AM041",
		Features: protocol.List[string]{protocol.FeatureResearch}}}, &hello)

	type snapshot struct {
		Status     string
		Candidates int
		Truncated  bool
	}
	read := func() snapshot {
		t.Helper()
		var out snapshot
		if st := ui.status(); st.Sources != nil {
			for _, src := range *st.Sources {
				if src.ID == protocol.SourceIDFolo {
					out.Status = string(src.Status)
				}
			}
		}
		var list protocol.ResearchListResult
		ui.mustOK("", protocol.MethodResearchList, protocol.ResearchListParams{}, &list)
		out.Candidates, out.Truncated = list.TotalCount, list.Truncated
		return out
	}

	deadline := time.Now().Add(90 * time.Second)
	var got snapshot
	for {
		got = read()
		switch got.Status {
		case string(protocol.SourceOK):
			if got.Candidates > 0 {
				s.p.stop()
				newCount, cursorPresent := foloChainStoreFacts(t, d.Data)
				evidence, _ := json.Marshal(map[string]any{
					"status": "PASS", "source_status": got.Status, "candidates": got.Candidates, "truncated": got.Truncated,
					"new_candidates": newCount, "cursor_present": cursorPresent, "elapsed_ms": time.Since(start).Milliseconds(),
					"page_size": 1, "max_pages": 1, "via": "rpc status.sources + research.list.total_count; store read after stop",
				})
				t.Logf("real folo chain: %s", evidence)
				if out := os.Getenv("LOOPBACK_FOLO_REAL_CHAIN_EVIDENCE"); out != "" {
					if err := os.WriteFile(out, append(evidence, '\n'), 0o600); err != nil {
						t.Fatalf("写证据文件失败：%v", err)
					}
				}
				return
			}
		case string(protocol.SourceError), string(protocol.SourceDisconnected), string(protocol.SourceAuthFailed), string(protocol.SourceSecretUnavailable):
			t.Fatalf("Folo 来源状态 %s（候选 %d）", got.Status, got.Candidates)
		}
		if time.Now().After(deadline) {
			t.Fatalf("90 秒内未完成真实链路：来源 %q，候选 %d", got.Status, got.Candidates)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// foloChainStoreFacts 在守护进程已停止后，经 store 包只读核对 new 候选数与同步游标；只返回计数与布尔。
func foloChainStoreFacts(t *testing.T, dataDir string) (int, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st, err := store.Open(ctx, store.Options{Path: filepath.Join(dataDir, config.DatabaseFile), BackupDir: filepath.Join(dataDir, "backups")})
	if err != nil {
		t.Fatalf("打开隔离数据库失败：%v", err)
	}
	defer st.Close()
	var newCount int
	var cursor string
	if err := st.Read(ctx, func(tx store.ReadTx) error {
		rt, ok := tx.(store.ResearchReader)
		if !ok {
			return fmt.Errorf("research reader unavailable")
		}
		var err error
		if newCount, err = rt.CountResearchCandidates(store.ResearchCandidateNew); err != nil {
			return err
		}
		cursor, _, _ = tx.Meta(store.ResearchMetaCursor)
		return nil
	}); err != nil {
		t.Fatalf("读取隔离数据库失败：%v", err)
	}
	return newCount, cursor != ""
}
