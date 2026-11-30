package rpc

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/artifacts"
	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

type artEnv struct {
	t     *testing.T
	ctx   context.Context
	dir   string
	st    store.Store
	c     *core.Core
	svc   *artifacts.Service
	reg   *Registry
	agent core.Principal
	cfg   config.Static
}

func newArtEnv(t *testing.T) *artEnv {
	t.Helper()
	dir := t.TempDir()
	ctx := context.Background()
	st, err := store.Open(ctx, store.Options{Path: filepath.Join(dir, "loopback.db"), BackupDir: filepath.Join(dir, "backups")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := config.Defaults()
	cfg.Paths.DataDir = dir
	c := core.New(core.Deps{Store: st, Config: cfg, Clock: core.NewFakeClock(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), nil)})
	svc := artifacts.New(c, dir)
	c.Artifacts = svc
	reg := NewRegistry()
	RegisterArtifacts(reg)
	e := &artEnv{t: t, ctx: ctx, dir: dir, st: st, c: c, svc: svc, reg: reg, cfg: cfg}
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	cl := &store.Client{ID: "cli_A", Kind: protocol.ClientAgent, Name: "alpha", DisplayName: "Alpha", Letter: "A",
		State: protocol.ClientApproved, TokenHash: "h", CredentialGen: 1, CreatedAt: now, ApprovedAt: &now}
	if _, err := st.Write(ctx, func(tx store.WriteTx) error {
		if err := tx.InsertClient(cl); err != nil {
			return err
		}
		return tx.UpsertSource(&store.Source{ID: protocol.SourceIDManual, Type: protocol.SourceTypeManual,
			DisplayName: "手动记录", Letter: "M", Status: protocol.SourceOK, StatusSince: now})
	}); err != nil {
		t.Fatal(err)
	}
	e.agent = core.Principal{Role: protocol.RoleAgent, Client: cl}
	return e
}

func (e *artEnv) claim() (string, string) {
	e.t.Helper()
	var id, lease string
	if _, err := e.st.Write(e.ctx, func(tx store.WriteTx) error {
		it, err := e.c.Transitions.CreateManual(e.ctx, tx, core.Principal{Role: protocol.RoleUI},
			&protocol.ItemsCreateParams{Title: "整理文档", AssignTo: protocol.AssignTo{Kind: protocol.AssignToPool}})
		if err != nil {
			return err
		}
		id = it.ID()
		lease, err = e.c.ApplyClaim(e.ctx, tx, e.agent, it, nil)
		return err
	}); err != nil {
		e.t.Fatal(err)
	}
	return id, lease
}

// call 走与服务相同的路径：解析参数（第 5 级语法）→ Registry.Dispatch（Validate、Mutator 或 Call）。
func (e *artEnv) call(p core.Principal, m protocol.Method, params any, out any) error {
	e.t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		e.t.Fatal(err)
	}
	info := protocol.LookupMethod(m)
	decoded, reqID, err := DecodeParams(info, raw)
	if err != nil {
		return err
	}
	env := &Env{Core: e.c, Principal: p, Method: info, RequestID: reqID, Config: e.cfg,
		Services: &Services{Artifacts: e.svc}}
	res, err := e.reg.Dispatch(e.ctx, env, decoded, raw)
	if err != nil {
		return err
	}
	if out != nil {
		return json.Unmarshal(res, out)
	}
	return nil
}

func protoCode(err error) protocol.ErrorCode {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

func protoField(err error) string {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		f, _ := pe.Details[protocol.DetailField].(string)
		return f
	}
	return ""
}

// W-05、W-07、W-10 经 rpc 登记表的完整往返：begin、chunk、commit、submit、items.artifact_path。
func TestW05_HandlersArtifactsRoundTrip(t *testing.T) {
	for _, m := range []protocol.Method{protocol.MethodArtifactsBegin, protocol.MethodArtifactsChunk,
		protocol.MethodArtifactsCommit, protocol.MethodItemsArtifactPath} {
		if _, ok := Default.Lookup(m); !ok {
			t.Fatalf("%s 未登记到 Default", m)
		}
	}
	e := newArtEnv(t)
	taskID, lease := e.claim()
	data := []byte("# 周报\n本周完成了成果上传。\n")
	h := sha256.Sum256(data)
	var begin protocol.ArtifactsBeginResult
	if err := e.call(e.agent, protocol.MethodArtifactsBegin, map[string]any{"task_id": taskID, "lease": lease,
		"name": "../notes/report.md", "size": len(data), "sha256": hex.EncodeToString(h[:]), "exec_bit": false,
		"request_id": "op1-b0"}, &begin); err != nil {
		t.Fatal(err)
	}
	if begin.UploadID == "" || begin.ChunkBytes != e.cfg.ArtifactsChunkBytes || begin.Cursor == 0 {
		t.Fatalf("begin = %+v", begin)
	}
	var chunk protocol.ArtifactsChunkResult
	if err := e.call(e.agent, protocol.MethodArtifactsChunk, map[string]any{"upload_id": begin.UploadID, "lease": lease,
		"offset": 0, "data": base64.StdEncoding.EncodeToString(data), "request_id": "op1-c0-0"}, &chunk); err != nil {
		t.Fatal(err)
	}
	if chunk.Received != int64(len(data)) {
		t.Fatalf("received = %d", chunk.Received)
	}
	var commit protocol.ArtifactsCommitResult
	if err := e.call(e.agent, protocol.MethodArtifactsCommit, map[string]any{"upload_id": begin.UploadID, "lease": lease,
		"request_id": "op1-m0"}, &commit); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.Write(e.ctx, func(tx store.WriteTx) error {
		ids := protocol.List[string]{commit.ArtifactID}
		_, err := e.c.Transitions.Submit(e.ctx, tx, e.agent, &protocol.TasksSubmitParams{TaskID: taskID, Lease: lease,
			Summary: "完成", ArtifactIDs: &ids})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var path protocol.ItemsArtifactPathResult
	ui := core.Principal{Role: protocol.RoleUI}
	if err := e.call(ui, protocol.MethodItemsArtifactPath, map[string]any{"artifact_id": commit.ArtifactID}, &path); err != nil {
		t.Fatal(err)
	}
	if path.OpenPolicy != protocol.OpenPreview || filepath.Base(path.Path) != commit.ArtifactID+"-report.md" ||
		!filepath.IsAbs(path.Path) {
		t.Fatalf("path = %+v", path)
	}
	if rel, err := filepath.Rel(filepath.Join(e.dir, "artifacts"), path.Path); err != nil || strings.HasPrefix(rel, "..") {
		t.Fatalf("越出成果仓库：%s", path.Path)
	}
	if got, err := os.ReadFile(path.Path); err != nil || string(got) != string(data) {
		t.Fatalf("content = %q, %v", got, err)
	}
}

// W-05：字段级校验在 Mutator 之前执行（§5.10 第 5 级），返回 BAD_REQUEST 并指明字段。
func TestW05_HandlersArtifactsValidation(t *testing.T) {
	e := newArtEnv(t)
	taskID, lease := e.claim()
	good := hex.EncodeToString(make([]byte, 32))
	for _, tc := range []struct {
		m      protocol.Method
		params map[string]any
		field  string
	}{
		{protocol.MethodArtifactsBegin, map[string]any{"task_id": "bogus", "lease": lease, "name": "a", "size": 1, "sha256": good, "exec_bit": false}, "task_id"},
		{protocol.MethodArtifactsBegin, map[string]any{"task_id": taskID, "lease": "", "name": "a", "size": 1, "sha256": good, "exec_bit": false}, "lease"},
		{protocol.MethodArtifactsBegin, map[string]any{"task_id": taskID, "lease": lease, "name": "a", "size": -5, "sha256": good, "exec_bit": false}, "size"},
		{protocol.MethodArtifactsBegin, map[string]any{"task_id": taskID, "lease": lease, "name": "a", "size": 1, "sha256": "zz", "exec_bit": false}, "sha256"},
		{protocol.MethodArtifactsChunk, map[string]any{"upload_id": "u", "lease": lease, "offset": 0, "data": "%%%"}, "data"},
		{protocol.MethodArtifactsChunk, map[string]any{"upload_id": "u", "lease": lease, "offset": -1, "data": "YQ=="}, "offset"},
		{protocol.MethodArtifactsCommit, map[string]any{"upload_id": "", "lease": lease}, "upload_id"},
	} {
		err := e.call(e.agent, tc.m, tc.params, nil)
		if protoCode(err) != protocol.CodeBadRequest || protoField(err) != tc.field {
			t.Errorf("%s %v: err = %v, want BAD_REQUEST(%s)", tc.m, tc.params, err, tc.field)
		}
	}
	err := e.call(core.Principal{Role: protocol.RoleUI}, protocol.MethodItemsArtifactPath, map[string]any{"artifact_id": ""}, nil)
	if protoField(err) != "artifact_id" {
		t.Errorf("artifact_path: %v", err)
	}
	err = e.call(core.Principal{Role: protocol.RoleUI}, protocol.MethodItemsArtifactPath, map[string]any{"artifact_id": "art_x"}, nil)
	if protoCode(err) != protocol.CodeNotFound {
		t.Errorf("artifact_path 不存在：%v", err)
	}
	// 未注入成果仓库时返回 INTERNAL，不会空指针。
	info := protocol.LookupMethod(protocol.MethodArtifactsCommit)
	params, _, _ := DecodeParams(info, json.RawMessage(`{"upload_id":"u","lease":"l"}`))
	_, err = e.reg.Dispatch(e.ctx, &Env{Core: e.c, Principal: e.agent, Method: info, Config: e.cfg}, params, nil)
	if protoCode(err) != protocol.CodeInternal {
		t.Errorf("services nil: %v", err)
	}
}
