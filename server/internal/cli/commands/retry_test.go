package commands

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/csh0101/loopback/server/internal/protocol"
)

// artifactServer 是一个记录 begin、按 commitFails 次数让 commit 返回 ARTIFACT_INVALID 的假服务端（AM-011）。
func artifactServer(t *testing.T, commitFails int, onFail func()) *fakeServer {
	commits := 0
	return newServer(t, func(r record) reply {
		switch r.req.Method {
		case protocol.MethodArtifactsBegin:
			return reply{result: protocol.ArtifactsBeginResult{UploadID: "up-" + r.requestID(), ChunkBytes: 4096}}
		case protocol.MethodArtifactsChunk:
			b, _ := base64.StdEncoding.DecodeString(param[string](t, r, "data"))
			return reply{result: protocol.ArtifactsChunkResult{Received: param[int64](t, r, "offset") + int64(len(b))}}
		case protocol.MethodArtifactsCommit:
			commits++
			if commits <= commitFails {
				if onFail != nil {
					onFail()
				}
				return reply{err: protocol.NewError(protocol.CodeArtifactInvalid, "sha256 不符")}
			}
			return reply{result: protocol.ArtifactsCommitResult{ArtifactID: "art-ok"}}
		case protocol.MethodTasksSubmit:
			return reply{result: protocol.TaskResult{Task: sampleTask("task_007", 1)}}
		}
		return reply{err: protocol.NewError(protocol.CodeInternal, "unexpected")}
	})
}

// TestAM011_CommitInvalidRetriedOnce 覆盖 AM-011：commit 返回 ARTIFACT_INVALID 时，重新读文件、重新计算 sha256，
// 用新的 begin（新的 request_id）从头重传一次；第二次成功则正常提交。
func TestAM011_CommitInvalidRetriedOnce(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(path, []byte("v1 content"), 0o644); err != nil {
		t.Fatal(err)
	}
	v2 := []byte("v2 content, longer")
	// 第一次 commit 失败时文件已被改成 v2：重传必须带 v2 的大小和 sha256。
	srv := artifactServer(t, 1, func() { _ = os.WriteFile(path, v2, 0o644) })
	exit, _, stderr := run(t, srv.env(t), "tasks", "submit", "7", "--lease", "L", "--summary", "s", "--artifact", path)
	if exit != 0 {
		t.Fatalf("exit=%d stderr=%s", exit, stderr)
	}
	begins := srv.methods(protocol.MethodArtifactsBegin)
	commits := srv.methods(protocol.MethodArtifactsCommit)
	if len(begins) != 2 || len(commits) != 2 {
		t.Fatalf("begin %d 次、commit %d 次，期望各 2 次", len(begins), len(commits))
	}
	sum := sha256.Sum256(v2)
	if param[string](t, begins[1], "sha256") != hex.EncodeToString(sum[:]) || param[int64](t, begins[1], "size") != int64(len(v2)) {
		t.Fatalf("重传的 begin = %v", begins[1].params)
	}
	ids := map[string]bool{}
	for _, r := range srv.requests() {
		if ids[r.requestID()] {
			t.Fatalf("request_id 重复：%s", r.requestID())
		}
		ids[r.requestID()] = true
	}
	op := begins[0].requestID()[:len(begins[0].requestID())-len("-b0")]
	if begins[1].requestID() != op+"-b0r1" || commits[1].requestID() != op+"-m0r1" {
		t.Fatalf("重传的 request_id：%s %s", begins[1].requestID(), commits[1].requestID())
	}
	if param[string](t, commits[1], "upload_id") != "up-"+op+"-b0r1" {
		t.Fatalf("第二次 commit 应提交新的 upload：%v", commits[1].params)
	}
	submits := srv.methods(protocol.MethodTasksSubmit)
	if len(submits) != 1 || !reflect.DeepEqual(param[[]string](t, submits[0], "artifact_ids"), []string{"art-ok"}) {
		t.Fatalf("submit = %v", submits)
	}
}

// TestAM011_CommitInvalidTwiceFails 覆盖 AM-011：第二次 commit 仍返回 ARTIFACT_INVALID 时按该错误退出（退出码 10），
// 不再重传，也不调用 tasks.submit。
func TestAM011_CommitInvalidTwiceFails(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(path, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := artifactServer(t, 2, nil)
	exit, stdout, stderr := run(t, srv.env(t), "tasks", "submit", "7", "--lease", "L", "--summary", "s", "--artifact", path)
	if exit != protocol.ExitOther || firstLine(stderr) != "error: ARTIFACT_INVALID" || stdout != "" {
		t.Fatalf("exit=%d stderr=%q", exit, stderr)
	}
	if b, c := len(srv.methods(protocol.MethodArtifactsBegin)), len(srv.methods(protocol.MethodArtifactsCommit)); b != 2 || c != 2 {
		t.Fatalf("begin %d 次、commit %d 次，期望各 2 次", b, c)
	}
	if n := len(srv.methods(protocol.MethodTasksSubmit)); n != 0 {
		t.Fatalf("不应调用 tasks.submit，实际 %d 次", n)
	}
	// 其他错误（如 ARTIFACT_TOO_LARGE）不重传。
	srv.setHandler(func(r record) reply { return reply{err: protocol.NewError(protocol.CodeArtifactTooLarge, "")} })
	before := len(srv.requests())
	if exit, _, _ := run(t, srv.env(t), "tasks", "submit", "7", "--lease", "L", "--summary", "s", "--artifact", path); exit != protocol.ExitOther {
		t.Fatal(exit)
	}
	if n := len(srv.requests()) - before; n != 1 {
		t.Fatalf("ARTIFACT_TOO_LARGE 发出了 %d 个请求，期望 1 个", n)
	}
}

func TestBeginAndChunkInvalidAreFinal(t *testing.T) {
	for _, method := range []protocol.Method{protocol.MethodArtifactsBegin, protocol.MethodArtifactsChunk} {
		t.Run(string(method), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "notes")
			if err := os.WriteFile(path, []byte("report"), 0600); err != nil {
				t.Fatal(err)
			}
			srv := newServer(t, func(r record) reply {
				if r.req.Method == method {
					return reply{err: protocol.NewError(protocol.CodeArtifactInvalid, "invalid")}
				}
				return reply{result: protocol.ArtifactsBeginResult{UploadID: "up", ChunkBytes: 4}}
			})
			exit, _, stderr := run(t, srv.env(t), "tasks", "submit", "1", "--lease=L", "--summary=--summary", "--artifact="+path)
			if exit != protocol.ExitOther || firstLine(stderr) != "error: ARTIFACT_INVALID" || len(srv.methods(protocol.MethodArtifactsBegin)) != 1 {
				t.Fatalf("exit=%d stderr=%s", exit, stderr)
			}
		})
	}
}

func TestRetryRejectsReplacedFile(t *testing.T) {
	dir := t.TempDir()
	path, replacement := filepath.Join(dir, "notes"), filepath.Join(dir, "new")
	for _, p := range []string{path, replacement} {
		if err := os.WriteFile(p, []byte(p), 0600); err != nil {
			t.Fatal(err)
		}
	}
	srv := artifactServer(t, 1, func() {
		if err := os.Rename(replacement, path); err != nil {
			t.Error(err)
		}
	})
	exit, _, stderr := run(t, srv.env(t), "tasks", "submit", "1", "--lease=L", "--summary=report", "--artifact="+path)
	if exit != protocol.ExitUsage || firstLine(stderr) != "error: BAD_REQUEST" || len(srv.methods(protocol.MethodArtifactsBegin)) != 1 {
		t.Fatalf("exit=%d stderr=%s", exit, stderr)
	}
}

func TestUploadHonorsFrameLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large")
	if err := os.WriteFile(path, make([]byte, maxChunkBytes+1), 0600); err != nil {
		t.Fatal(err)
	}
	srv := newServer(t, func(r record) reply {
		switch r.req.Method {
		case protocol.MethodArtifactsBegin:
			return reply{result: protocol.ArtifactsBeginResult{UploadID: "up", ChunkBytes: 2 * maxLineBytes}}
		case protocol.MethodArtifactsChunk:
			data, err := base64.StdEncoding.DecodeString(param[string](t, r, "data"))
			if err != nil {
				t.Error(err)
			}
			return reply{result: protocol.ArtifactsChunkResult{Received: param[int64](t, r, "offset") + int64(len(data))}}
		case protocol.MethodArtifactsCommit:
			return reply{result: protocol.ArtifactsCommitResult{ArtifactID: "art"}}
		default:
			return reply{result: protocol.TaskResult{Task: sampleTask("task_007", 1)}}
		}
	})
	exit, _, stderr := run(t, srv.env(t), "tasks", "submit", "7", "--lease=L", "--summary=test", "--artifact="+path)
	chunks := srv.methods(protocol.MethodArtifactsChunk)
	if exit != 0 || len(chunks) != 2 || param[int64](t, chunks[1], "offset") != maxChunkBytes {
		t.Fatalf("exit=%d chunks=%d stderr=%q", exit, len(chunks), stderr)
	}
}
