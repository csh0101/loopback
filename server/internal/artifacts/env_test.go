package artifacts

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// env 是 P09 测试环境：真实 SQLite、真实 core（P03 状态机与租约）、FakeClock、临时数据目录。
// 同一波的 P07（领取）、P08（撤销）尚未实现，测试用 core.ApplyClaim 与手写的恢复步骤替代。
type env struct {
	t       testing.TB
	ctx     context.Context
	dir     string // 数据目录
	dbPath  string
	cfg     config.Static
	st      store.Store
	c       *core.Core
	svc     *Service
	clk     *core.FakeClock
	ids     map[string]string
	failing atomic.Bool // 为 true 时写事务在 COMMIT 之前失败（模拟进程终止，D-07）
}

func newEnv(t testing.TB, tweak func(*config.Static)) *env {
	t.Helper()
	e := &env{t: t, ctx: context.Background(), dir: t.TempDir(), cfg: config.Defaults(), ids: map[string]string{},
		clk: core.NewFakeClock(t0, nil)}
	e.cfg.Paths.DataDir = e.dir
	if tweak != nil {
		tweak(&e.cfg)
	}
	e.dbPath = filepath.Join(e.dir, "loopback.db")
	e.open()
	e.write(func(tx store.WriteTx) error {
		for _, n := range []string{"alpha", "beta"} {
			id := "cli_" + strings.ToUpper(n)
			e.ids[n] = id
			now := t0
			if err := tx.InsertClient(&store.Client{ID: id, Kind: protocol.ClientAgent, Name: n,
				DisplayName: strings.ToUpper(n[:1]) + n[1:], Letter: strings.ToUpper(n[:1]), State: protocol.ClientApproved,
				TokenHash: "h-" + n, CredentialGen: 1, CreatedAt: now, ApprovedAt: &now}); err != nil {
				return err
			}
		}
		for _, s := range []*store.Source{
			{ID: protocol.SourceIDFeishu, Type: protocol.SourceTypeFeishu, DisplayName: "飞书", Letter: "飞", Status: protocol.SourceUnconfigured, StatusSince: t0},
			{ID: protocol.SourceIDManual, Type: protocol.SourceTypeManual, DisplayName: "手动记录", Letter: "M", Status: protocol.SourceOK, StatusSince: t0},
		} {
			if err := tx.UpsertSource(s); err != nil {
				return err
			}
		}
		return nil
	})
	return e
}

// open 打开（或重新打开）数据库并构造 core 与成果仓库，模拟一次服务启动。
func (e *env) open() {
	e.t.Helper()
	st, err := store.Open(e.ctx, store.Options{Path: e.dbPath, BackupDir: filepath.Join(e.dir, "backups"),
		BeforeCommit: func() error {
			if e.failing.Load() {
				return errors.New("模拟进程在提交前终止")
			}
			return nil
		}})
	if err != nil {
		e.t.Fatalf("store.Open: %v", err)
	}
	e.t.Cleanup(func() { st.Close() })
	e.st = st
	e.c = core.New(core.Deps{Store: st, Config: e.cfg, Clock: e.clk, Version: "test"})
	e.svc = New(e.c, e.dir)
	e.c.Artifacts = e.svc
}

// restart 关闭数据库后重新打开（进程重启）。
func (e *env) restart() {
	e.t.Helper()
	if err := e.st.Close(); err != nil {
		e.t.Fatalf("close: %v", err)
	}
	e.failing.Store(false)
	e.open()
}

func (e *env) write(fn func(tx store.WriteTx) error) {
	e.t.Helper()
	if _, err := e.st.Write(e.ctx, fn); err != nil {
		e.t.Fatalf("write: %v", err)
	}
}

func (e *env) try(fn func(tx store.WriteTx) error) error {
	_, err := e.st.Write(e.ctx, fn)
	return err
}

func (e *env) read(fn func(tx store.ReadTx) error) {
	e.t.Helper()
	if err := e.st.Read(e.ctx, fn); err != nil {
		e.t.Fatalf("read: %v", err)
	}
}

func (e *env) item(seq int64) *store.Item {
	e.t.Helper()
	var it *store.Item
	e.read(func(tx store.ReadTx) error { var err error; it, err = tx.Item(seq); return err })
	return it
}

func (e *env) artifact(id string) *store.Artifact {
	e.t.Helper()
	var a *store.Artifact
	e.read(func(tx store.ReadTx) error { var err error; a, err = tx.Artifact(id); return err })
	return a
}

func (e *env) artifactOrNil(id string) *store.Artifact {
	e.t.Helper()
	var a *store.Artifact
	e.read(func(tx store.ReadTx) error {
		var err error
		a, err = tx.Artifact(id)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	})
	return a
}

func (e *env) agent(n string) core.Principal {
	e.t.Helper()
	var cl *store.Client
	e.read(func(tx store.ReadTx) error { var err error; cl, err = tx.Client(e.ids[n]); return err })
	return core.Principal{Role: protocol.RoleAgent, Client: cl}
}

func ui() core.Principal { return core.Principal{Role: protocol.RoleUI} }

func taskID(seq int64) string { return protocol.FormatItemID(seq) }

// create 新建一个交给任意智能体的事项（T3b）。
func (e *env) create() int64 {
	e.t.Helper()
	var seq int64
	e.write(func(tx store.WriteTx) error {
		it, err := e.c.Transitions.CreateManual(e.ctx, tx, ui(), &protocol.ItemsCreateParams{Title: "写周报",
			AssignTo: protocol.AssignTo{Kind: protocol.AssignToPool}})
		if err != nil {
			return err
		}
		seq = it.Seq
		return nil
	})
	return seq
}

// claim 模拟 P07 的领取：可见性 → 资格 → ApplyClaim（claim_gen 加 1）。
func (e *env) claim(seq int64, who string) string {
	e.t.Helper()
	var lease string
	e.write(func(tx store.WriteTx) error {
		p := e.agent(who)
		it, err := e.c.Visibility.GetVisible(e.ctx, tx, p, taskID(seq), "")
		if err != nil {
			return err
		}
		ok, err := core.EligibleByRule(tx, it, p.Client)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("not eligible")
		}
		lease, err = e.c.ApplyClaim(e.ctx, tx, p, it, nil)
		return err
	})
	return lease
}

func sum(data []byte) string { h := sha256.Sum256(data); return hex.EncodeToString(h[:]) }

func (e *env) begin(seq int64, who, lease, name string, size int64, sha string, exec bool) (string, error) {
	var id string
	err := e.try(func(tx store.WriteTx) error {
		res, err := e.svc.Begin(e.ctx, tx, e.agent(who), &protocol.ArtifactsBeginParams{TaskID: taskID(seq), Lease: lease,
			Name: name, Size: size, SHA256: sha, ExecBit: exec})
		if err != nil {
			return err
		}
		id = res.UploadID
		if res.ChunkBytes != e.cfg.ArtifactsChunkBytes {
			e.t.Errorf("chunk_bytes = %d, want %d", res.ChunkBytes, e.cfg.ArtifactsChunkBytes)
		}
		return nil
	})
	return id, err
}

func (e *env) chunk(who, lease, upload string, offset int64, data []byte) (int64, error) {
	var got int64
	err := e.try(func(tx store.WriteTx) error {
		res, err := e.svc.Chunk(e.ctx, tx, e.agent(who), &protocol.ArtifactsChunkParams{UploadID: upload, Lease: lease,
			Offset: offset, Data: base64.StdEncoding.EncodeToString(data)})
		if err != nil {
			return err
		}
		got = res.Received
		return nil
	})
	return got, err
}

func (e *env) commit(who, lease, upload string) (string, error) {
	var id string
	err := e.try(func(tx store.WriteTx) error {
		res, err := e.svc.Commit(e.ctx, tx, e.agent(who), &protocol.ArtifactsCommitParams{UploadID: upload, Lease: lease})
		if err != nil {
			return err
		}
		id = res.ArtifactID
		return nil
	})
	return id, err
}

// upload 完整走一遍 begin、chunk、commit，返回 artifact_id。
func (e *env) upload(seq int64, who, lease, name string, data []byte, exec bool) string {
	e.t.Helper()
	up, err := e.begin(seq, who, lease, name, int64(len(data)), sum(data), exec)
	if err != nil {
		e.t.Fatalf("begin %s: %v", name, err)
	}
	step := e.cfg.ArtifactsChunkBytes
	for off := 0; off < len(data); off += step {
		end := min(off+step, len(data))
		if _, err := e.chunk(who, lease, up, int64(off), data[off:end]); err != nil {
			e.t.Fatalf("chunk %s@%d: %v", name, off, err)
		}
	}
	id, err := e.commit(who, lease, up)
	if err != nil {
		e.t.Fatalf("commit %s: %v", name, err)
	}
	return id
}

func (e *env) submit(seq int64, who, lease string, ids ...string) error {
	return e.try(func(tx store.WriteTx) error {
		list := protocol.List[string](ids)
		_, err := e.c.Transitions.Submit(e.ctx, tx, e.agent(who), &protocol.TasksSubmitParams{TaskID: taskID(seq),
			Lease: lease, Summary: "完成", ArtifactIDs: &list})
		return err
	})
}

func (e *env) expire() {
	e.t.Helper()
	e.write(func(tx store.WriteTx) error { return e.svc.ExpireUploads(e.ctx, tx, e.clk.Now()) })
	if err := e.svc.DeletePendingFiles(e.ctx); err != nil {
		e.t.Fatal(err)
	}
}

func codeOf(err error) protocol.ErrorCode {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	if err == nil {
		return ""
	}
	return protocol.ErrorCode("GO:" + err.Error())
}

func wantCode(t testing.TB, err error, want protocol.ErrorCode) {
	t.Helper()
	if codeOf(err) != want {
		t.Fatalf("err = %v, want %s", err, want)
	}
}

func fieldOf(err error) string {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		f, _ := pe.Details[protocol.DetailField].(string)
		return f
	}
	return ""
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

type contextT = context.Context

func mkfile(p string) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, []byte("x"), 0o600)
}
