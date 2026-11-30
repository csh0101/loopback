package commands

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/skilltext"
)

// TestC07_SkillPrintMatchesSource 覆盖 §19.9 C-07：`skill print` 与 skill/loopback-tasks/SKILL.md 逐字节相同，且不连接服务。
func TestC07_SkillPrintMatchesSource(t *testing.T) {
	src, err := os.ReadFile("../../../../skill/loopback-tasks/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	// socket 指向不存在的路径：skill print 不连接服务。
	e := env{"LOOPBACK_SOCKET": filepath.Join(shortDir(t), "none.sock"), "LOOPBACK_DATA_DIR": t.TempDir(), "LOOPBACK_CONFIG_DIR": t.TempDir()}
	exit, stdout, stderr := run(t, e, "skill", "print")
	if exit != 0 || stderr != "" {
		t.Fatalf("exit=%d stderr=%q", exit, stderr)
	}
	if !bytes.Equal([]byte(stdout), src) {
		t.Fatal("skill print 的输出与 SKILL.md 不一致")
	}
	if !bytes.Equal(skilltext.Markdown(), src) {
		t.Fatal("内嵌副本与 SKILL.md 不一致")
	}
	exit, stdout, _ = run(t, e, "--json", "skill", "print")
	var s string
	if exit != 0 || json.Unmarshal([]byte(stdout), &s) != nil || s != string(src) {
		t.Fatalf("--json skill print：exit=%d", exit)
	}
}

// TestC08_ArtifactMustBeRegularFile 覆盖 §19.9 C-08：--artifact 指向目录、FIFO、悬空链接时退出码为 1，且不发出任何上传请求；
// 指向符号链接时解析到最终目标。
func TestC08_ArtifactMustBeRegularFile(t *testing.T) {
	srv := newServer(t, nil)
	dir := shortDir(t)
	fifo := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	dangling := filepath.Join(dir, "dangling")
	if err := os.Symlink(filepath.Join(dir, "missing"), dangling); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	linkToDir := filepath.Join(dir, "linkdir")
	if err := os.Symlink(sub, linkToDir); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"目录": sub, "FIFO": fifo, "悬空链接": dangling, "指向目录的链接": linkToDir, "不存在": filepath.Join(dir, "nope")} {
		t.Run(name, func(t *testing.T) {
			exit, stdout, stderr := run(t, srv.env(t), "tasks", "submit", "7", "--lease", "L", "--summary", "s", "--artifact", path)
			if exit != protocol.ExitUsage || firstLine(stderr) != "error: BAD_REQUEST" || stdout != "" {
				t.Fatalf("exit=%d stderr=%q stdout=%q", exit, stderr, stdout)
			}
		})
	}
	if n := len(srv.requests()); n != 0 {
		t.Fatalf("本地文件不合格时不应发出 RPC，实际 %d 个", n)
	}

	// 符号链接（两级）解析到最终目标：大小、sha256、执行位都取目标文件。
	content := []byte("hello loopback artifact\n")
	target := filepath.Join(dir, "real.sh")
	if err := os.WriteFile(target, content, 0o755); err != nil {
		t.Fatal(err)
	}
	mid := filepath.Join(dir, "mid")
	if err := os.Symlink(target, mid); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "report.sh")
	if err := os.Symlink(mid, link); err != nil {
		t.Fatal(err)
	}
	a, err := InspectArtifact(link)
	sum := sha256.Sum256(content)
	if err != nil || a.Resolved != target && !strings.HasSuffix(a.Resolved, "/real.sh") || a.Size != int64(len(content)) ||
		a.SHA256 != hex.EncodeToString(sum[:]) || !a.ExecBit || a.Name != "report.sh" {
		t.Fatalf("InspectArtifact = %+v, %v", a, err)
	}
}

// TestSubmitChunkedUpload 覆盖 §6.5.2、§18.5：每个文件依次 begin、chunk（offset 连续）、commit，最后 submit；
// request_id 形如 `<op>-b<i>`、`<op>-c<i>-<offset>`、`<op>-m<i>`、`<op>-s`，互不相同。
func TestSubmitChunkedUpload(t *testing.T) {
	dir := shortDir(t)
	files := map[string][]byte{"a.txt": []byte("0123456789"), "empty.bin": nil}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	received := map[string][]byte{}
	uploadName := map[string]string{}
	srv := newServer(t, func(r record) reply {
		switch r.req.Method {
		case protocol.MethodArtifactsBegin:
			id := "up" + param[string](t, r, "name")
			uploadName[id] = param[string](t, r, "name")
			return reply{result: protocol.ArtifactsBeginResult{UploadID: id, ChunkBytes: 4}}
		case protocol.MethodArtifactsChunk:
			id := param[string](t, r, "upload_id")
			if off := param[int64](t, r, "offset"); off != int64(len(received[id])) {
				return reply{err: protocol.NewError(protocol.CodeArtifactInvalid, "offset")}
			}
			b, _ := base64.StdEncoding.DecodeString(param[string](t, r, "data"))
			received[id] = append(received[id], b...)
			return reply{result: protocol.ArtifactsChunkResult{Received: int64(len(received[id]))}}
		case protocol.MethodArtifactsCommit:
			return reply{result: protocol.ArtifactsCommitResult{ArtifactID: "art-" + uploadName[param[string](t, r, "upload_id")]}}
		case protocol.MethodTasksSubmit:
			task := sampleTask("task_007", 1)
			task.State = "awaiting_review"
			return reply{result: protocol.TaskResult{Task: task, MutationResult: protocol.MutationResult{Cursor: 42}}}
		}
		return reply{err: protocol.NewError(protocol.CodeInternal, "unexpected")}
	})
	exit, stdout, stderr := run(t, srv.env(t), "tasks", "submit", "task_007", "--lease", "L1", "--summary", "完成",
		"--artifact", filepath.Join(dir, "a.txt"), "--artifact", filepath.Join(dir, "empty.bin"))
	if exit != 0 {
		t.Fatalf("exit=%d stderr=%s", exit, stderr)
	}
	if got := lastLines(stdout, 1)[0]; got != "CURSOR=42" {
		t.Fatalf("最后一行 = %q", got)
	}
	if !bytes.Equal(received["upa.txt"], files["a.txt"]) {
		t.Fatalf("服务端拼出的内容 = %q", received["upa.txt"])
	}
	reqs := srv.requests()
	var methods []string
	ids := map[string]bool{}
	for _, r := range reqs {
		methods = append(methods, string(r.req.Method))
		id := r.requestID()
		if id == "" || ids[id] {
			t.Fatalf("request_id 为空或重复：%q", id)
		}
		ids[id] = true
		if lease := param[string](t, r, "lease"); lease != "L1" {
			t.Fatalf("%s 的 lease = %q", r.req.Method, lease)
		}
	}
	want := "artifacts.begin artifacts.chunk artifacts.chunk artifacts.chunk artifacts.commit artifacts.begin artifacts.commit tasks.submit"
	if strings.Join(methods, " ") != want {
		t.Fatalf("调用顺序 = %v", methods)
	}
	op := strings.TrimSuffix(reqs[0].requestID(), "-b0")
	wantIDs := []string{op + "-b0", op + "-c0-0", op + "-c0-4", op + "-c0-8", op + "-m0", op + "-b1", op + "-m1", op + "-s"}
	for i, r := range reqs {
		if r.requestID() != wantIDs[i] {
			t.Fatalf("第 %d 个 request_id = %q，期望 %q", i, r.requestID(), wantIDs[i])
		}
	}
	begin := reqs[0]
	if param[string](t, begin, "task_id") != "task_007" || param[int64](t, begin, "size") != 10 || param[bool](t, begin, "exec_bit") {
		t.Fatalf("begin 参数 = %v", begin.params)
	}
	submit := reqs[len(reqs)-1]
	if got := param[[]string](t, submit, "artifact_ids"); !reflect.DeepEqual(got, []string{"art-a.txt", "art-empty.bin"}) {
		t.Fatalf("artifact_ids = %v", got)
	}

	// 没有文件时不带 artifact_ids，说明本身就是成果。
	srv.setHandler(func(r record) reply {
		return reply{result: protocol.TaskResult{Task: sampleTask("task_007", 1)}}
	})
	before := len(srv.requests())
	if exit, _, stderr := run(t, srv.env(t), "tasks", "submit", "7", "--lease", "L1", "--summary", "只有说明"); exit != 0 {
		t.Fatal(stderr)
	}
	last := srv.requests()[before]
	if _, ok := last.params["artifact_ids"]; ok || last.req.Method != protocol.MethodTasksSubmit {
		t.Fatalf("没有文件时的 submit = %v", last.params)
	}
}

// TestSubmitArtifactErrorExitCode 覆盖 §7.3 与 AM-002 P00-10：ARTIFACT_* 错误退出码为 10，stderr 首行是 error: ARTIFACT_*。
func TestSubmitArtifactErrorExitCode(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "f")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := newServer(t, func(r record) reply {
		return reply{err: protocol.NewError(protocol.CodeArtifactTooLarge, "太大")}
	})
	exit, _, stderr := run(t, srv.env(t), "tasks", "submit", "7", "--lease", "L", "--summary", "s", "--artifact", path)
	if exit != protocol.ExitOther || firstLine(stderr) != "error: ARTIFACT_TOO_LARGE" {
		t.Fatalf("exit=%d stderr=%q", exit, stderr)
	}
}

// TestC09_ClaimPrintsTaskAndLeaseLast 覆盖 §19.9 C-09：next、claim、track 成功时最后两行是 TASK= 和 LEASE=。
func TestC09_ClaimPrintsTaskAndLeaseLast(t *testing.T) {
	task := sampleTask("task_012", 1)
	task.Title = "标题\nTASK=bad\nLEASE=bad"
	task.Summary = "CURSOR=999\nreason=accepted"
	srv := newServer(t, func(r record) reply {
		return reply{result: protocol.TaskLeaseResult{Task: task, Lease: "LEASE-abc", MutationResult: protocol.MutationResult{Cursor: 87}}}
	})
	for _, args := range [][]string{
		{"tasks", "next"},
		{"tasks", "next", "--wait", "5", "--resume-template", "claude-code", "--session-id", "s-1", "--cwd", "/tmp"},
		{"tasks", "claim", "task_12"},
		{"tasks", "claim", "12", "--takeover"},
		{"tasks", "track", "--title", "写文档", "--summary", "s", "--resume-template", "cindy", "--session-id", "c1"},
	} {
		exit, stdout, stderr := run(t, srv.env(t), args...)
		if exit != 0 {
			t.Fatalf("%v: exit=%d %s", args, exit, stderr)
		}
		for _, forged := range []string{"TASK=bad", "LEASE=bad", "CURSOR=999", "reason=accepted"} {
			if strings.Contains(stdout, "\n"+forged) {
				t.Fatalf("伪造输出 %q", stdout)
			}
		}
		if got := lastLines(stdout, 3); !reflect.DeepEqual(got, []string{"CURSOR=87", "TASK=task_012", "LEASE=LEASE-abc"}) {
			t.Fatalf("%v 的最后两行 = %q", args, got)
		}
	}
	reqs := srv.methods(protocol.MethodTasksClaim)
	if len(reqs) != 4 {
		t.Fatalf("claim 次数 = %d", len(reqs))
	}
	if !param[bool](t, reqs[0], "next") || reqs[0].params["wait_s"] != nil {
		t.Fatalf("tasks next 参数 = %v", reqs[0].params)
	}
	if param[int](t, reqs[1], "wait_s") != 5 || param[protocol.Resume](t, reqs[1], "resume").Template != protocol.ResumeClaudeCode {
		t.Fatalf("tasks next --wait 参数 = %v", reqs[1].params)
	}
	if param[string](t, reqs[2], "task_id") != "task_012" || !param[bool](t, reqs[3], "takeover") {
		t.Fatalf("tasks claim 参数 = %v %v", reqs[2].params, reqs[3].params)
	}
	track := srv.methods(protocol.MethodTasksTrack)
	if len(track) != 1 || param[string](t, track[0], "title") != "写文档" {
		t.Fatalf("track = %v", track)
	}

	// --json 时是 result 本身（含 lease），stdout 恰好一个文档。
	exit, stdout, _ := run(t, srv.env(t), "--json", "tasks", "next")
	var res protocol.TaskLeaseResult
	if exit != 0 || json.Unmarshal([]byte(stdout), &res) != nil || res.Cursor != 87 || res.Task.Summary != task.Summary || res.Lease != "LEASE-abc" || res.Task.ID != "task_012" {
		t.Fatalf("--json：%q", stdout)
	}
}

// TestC10_WaitReconnectsAfterRestart 覆盖 §19.9 C-10 的 `tasks wait`：等待中服务重启后自动重连，
// 用剩余时长和同一个 after_cursor 继续等待（§7.1）。
func TestC10_WaitReconnectsAfterRestart(t *testing.T) {
	fastReconnect(t)
	calls := 0
	var srv *fakeServer
	srv = newServer(t, func(r record) reply {
		calls++
		if calls == 1 {
			// Let part of the server-side wait elapse before losing the reply.
			time.Sleep(1100 * time.Millisecond)
			return reply{down: true, restartAfter: 300 * time.Millisecond}
		}
		task := sampleTask("task_003", 1)
		answer := "用方案 A"
		task.Exchanges = protocol.List[protocol.Exchange]{{Round: 1, Seq: 1, Question: "A 还是 B？", Answer: &answer, AskedAt: task.CreatedAt}}
		return reply{result: protocol.TasksWaitResult{Task: &task, Reason: protocol.WaitAnswered, Cursor: 77}}
	})
	exit, stdout, stderr := run(t, srv.env(t), "tasks", "wait", "--task", "3", "--lease", "L3", "--after", "70", "--timeout", "30")
	if exit != 0 {
		t.Fatalf("exit=%d stderr=%s", exit, stderr)
	}
	if got := lastLines(stdout, 2); !reflect.DeepEqual(got, []string{"reason=answered", "CURSOR=77"}) || !strings.Contains(stdout, "answer: 用方案 A") {
		t.Fatalf("stdout = %q", stdout)
	}
	reqs := srv.methods(protocol.MethodTasksWait)
	if len(reqs) != 2 {
		t.Fatalf("wait 次数 = %d", len(reqs))
	}
	for _, r := range reqs {
		if param[string](t, r, "task_id") != "task_003" || param[string](t, r, "lease") != "L3" || param[int64](t, r, "after_cursor") != 70 {
			t.Fatalf("wait 参数 = %v", r.params)
		}
	}
	first, second := param[int](t, reqs[0], "timeout_s"), param[int](t, reqs[1], "timeout_s")
	if first != 30 || second >= first || second < 1 {
		t.Fatalf("timeout_s：%d → %d", first, second)
	}

	// 不带 --task 的等待同样重连；超时正常返回 reason=timeout，退出码 0（§7.3）。
	calls = 0
	srv.setHandler(func(r record) reply {
		calls++
		if calls == 1 {
			return reply{down: true, restartAfter: 200 * time.Millisecond}
		}
		return reply{result: protocol.TasksWaitResult{Reason: protocol.WaitTimeout, Cursor: 80}}
	})
	exit, stdout, stderr = run(t, srv.env(t), "tasks", "wait", "--timeout", "20")
	if exit != 0 || !reflect.DeepEqual(lastLines(stdout, 2), []string{"reason=timeout", "CURSOR=80"}) {
		t.Fatalf("exit=%d stdout=%q stderr=%q", exit, stdout, stderr)
	}
}

// TestC10_NextWaitReconnectsAfterRestart 覆盖 §19.9 C-10 的 `tasks next --wait`：tasks.claim 是变更方法，
// 重启后用同一个 request_id 和完全相同的参数重发（§5.6、§7.1），服务的幂等记录给出原结果。
func TestC10_NextWaitReconnectsAfterRestart(t *testing.T) {
	fastReconnect(t)
	calls := 0
	srv := newServer(t, func(r record) reply {
		calls++
		if calls == 1 {
			return reply{down: true, restartAfter: 600 * time.Millisecond}
		}
		return reply{result: protocol.TaskLeaseResult{Task: sampleTask("task_009", 1), Lease: "L-new"}}
	})
	exit, stdout, stderr := run(t, srv.env(t), "tasks", "next", "--wait", "30")
	if exit != 0 {
		t.Fatalf("exit=%d stderr=%s", exit, stderr)
	}
	if got := lastLines(stdout, 2); !reflect.DeepEqual(got, []string{"TASK=task_009", "LEASE=L-new"}) {
		t.Fatalf("最后两行 = %q", got)
	}
	reqs := srv.methods(protocol.MethodTasksClaim)
	if len(reqs) < 2 {
		t.Fatalf("claim 次数 = %d", len(reqs))
	}
	for _, r := range reqs[1:] {
		if r.requestID() != reqs[0].requestID() || !bytes.Equal(r.req.Params, reqs[0].req.Params) {
			t.Fatalf("重发必须用同一个 request_id 和相同的参数：%s vs %s", r.req.Params, reqs[0].req.Params)
		}
	}
	if param[int](t, reqs[0], "wait_s") != 30 || !param[bool](t, reqs[0], "next") {
		t.Fatalf("claim 参数 = %s", reqs[0].req.Params)
	}
}

// TestNextWaitOutcomeUnknownWhenServiceStaysDown 覆盖 §7.1：请求发出后服务一直没回来，总时长用完时按「结果未知」结束
// （CLI_OUTCOME_UNKNOWN，退出码 2），不换新的 request_id 重试。
func TestNextWaitOutcomeUnknownWhenServiceStaysDown(t *testing.T) {
	fastReconnect(t)
	srv := newServer(t, func(r record) reply { return reply{down: true} })
	exit, stdout, stderr := run(t, srv.env(t), "tasks", "next", "--wait", "1")
	if exit != protocol.ExitUnavailable || firstLine(stderr) != "error: CLI_OUTCOME_UNKNOWN" || stdout != "" {
		t.Fatalf("exit=%d stderr=%q", exit, stderr)
	}
	if n := len(srv.methods(protocol.MethodTasksClaim)); n != 1 {
		t.Fatalf("claim 次数 = %d", n)
	}
}

// TestMutationOutcomeUnknownNotRetried 覆盖 §7.1、AM-004：普通变更命令丢了响应时只由 transport 用同一个 request_id 重发一次，
// 再失败就报 CLI_OUTCOME_UNKNOWN（退出码 2），命令层不再重试。
func TestMutationOutcomeUnknownNotRetried(t *testing.T) {
	srv := newServer(t, func(r record) reply { return reply{down: true, restartAfter: time.Millisecond} })
	exit, _, stderr := run(t, srv.env(t), "tasks", "plan", "7", "--lease", "L", "--step", "a")
	if exit != protocol.ExitUnavailable || firstLine(stderr) != "error: CLI_OUTCOME_UNKNOWN" {
		t.Fatalf("exit=%d stderr=%q", exit, stderr)
	}
	reqs := srv.methods(protocol.MethodTasksPlan)
	if len(reqs) > 2 || reqs[0].requestID() == "" || (len(reqs) == 2 && reqs[1].requestID() != reqs[0].requestID()) {
		t.Fatalf("plan 请求 = %d 个", len(reqs))
	}
}

// TestWaitReturnsBusinessErrors 覆盖 §7.1：收到 ok:false 不重试；SERVICE_PAUSED 退出码 5。
func TestWaitReturnsBusinessErrors(t *testing.T) {
	srv := newServer(t, func(r record) reply { return reply{err: protocol.NewError(protocol.CodeServicePaused, "")} })
	for _, args := range [][]string{{"tasks", "wait", "--timeout", "5"}, {"tasks", "next", "--wait", "5"}} {
		exit, _, stderr := run(t, srv.env(t), args...)
		if exit != protocol.ExitRetryLater || firstLine(stderr) != "error: SERVICE_PAUSED" {
			t.Fatalf("%v: exit=%d stderr=%q", args, exit, stderr)
		}
	}
	if n := len(srv.requests()); n != 2 {
		t.Fatalf("请求次数 = %d", n)
	}
	srv.setHandler(func(r record) reply { return reply{err: protocol.NewError(protocol.CodeNoTaskAvailable, "")} })
	if exit, _, stderr := run(t, srv.env(t), "tasks", "next", "--wait", "1"); exit != protocol.ExitNoTask || firstLine(stderr) != "error: NO_TASK_AVAILABLE" {
		t.Fatalf("exit=%d stderr=%q", exit, stderr)
	}
}

// TestNextWaitKeepsOutcomeUnknown 覆盖 §7.1：请求发出后断线，重连时服务回来却处于降级模式；
// 之前的领取可能已经执行，仍按 CLI_OUTCOME_UNKNOWN 报告，而不是 CLI_SERVICE_DEGRADED。
func TestNextWaitKeepsOutcomeUnknown(t *testing.T) {
	fastReconnect(t)
	var srv *fakeServer
	srv = newServer(t, func(r record) reply {
		srv.mu.Lock()
		srv.instance = ""
		srv.mu.Unlock()
		return reply{down: true, restartAfter: 200 * time.Millisecond}
	})
	exit, _, stderr := run(t, srv.env(t), "tasks", "next", "--wait", "20")
	if exit != protocol.ExitUnavailable || firstLine(stderr) != "error: CLI_OUTCOME_UNKNOWN" {
		t.Fatalf("exit=%d stderr=%q", exit, stderr)
	}
}
