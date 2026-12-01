package e2e

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/csh0101/loopback/server/internal/protocol"
)

// TestE2E11ResumeLeadingDash 覆盖 §8.3（AM-025）：claude-code、codex 的 session_id 不能以 - 开头，
// 否则 App 执行 `claude --resume <id>`、`codex resume <id>` 时它会被当成命令行选项。
//
// CLI 在本地拒绝（用法错误，不发 RPC，§7.3）；绕过 CLI 直接调用时，服务端对 tasks.claim 与 tasks.track
// 都返回 BAD_REQUEST(field=resume)，事项保持 pending，也没有建出自登记事项。
// cindy 是会话链接，不受这条限制；不以 - 开头的会话 ID 照常成功。
func TestE2E11ResumeLeadingDash(t *testing.T) {
	s := i2Start(t)
	ui := s.ui()
	a := s.agent(ui, "worker")
	id := i2Assigned(ui, a, "回到会话")
	before := ui.status().Counts

	// CLI：next、claim、track 三条命令都在本地拒绝：退出码 1，stderr 首行 `error: BAD_REQUEST`，stdout 为空。
	// 以 - 开头的值用空格传入时被参数解析拒绝，用等号传入时由 resume 的本地校验拒绝。
	for _, args := range [][]string{
		{"tasks", "next", "--resume-template=claude-code", "--session-id=-abc", "--cwd=/tmp"},
		{"tasks", "next", "--resume-template=codex", "--session-id=-abc", "--cwd=/tmp"},
		{"tasks", "next", "--resume-template", "claude-code", "--session-id", "-abc", "--cwd", "/tmp"},
		{"tasks", "next", "--wait=5", "--resume-template=codex", "--session-id=-abc", "--cwd=/tmp"},
		{"tasks", "claim", id, "--resume-template=claude-code", "--session-id=-abc", "--cwd=/tmp"},
		{"tasks", "claim", id, "--resume-template=codex", "--session-id=-abc", "--cwd=/tmp"},
		{"tasks", "track", "--title=自登记", "--resume-template=claude-code", "--session-id=-abc", "--cwd=/tmp"},
		{"tasks", "track", "--title=自登记", "--summary=s", "--resume-template=codex", "--session-id=-abc", "--cwd=/tmp"},
	} {
		// 无服务监听的 socket 让本地用法错误与服务端 BAD_REQUEST 可区分。
		o := s.ctl(append([]string{"--socket", filepath.Join(s.d.Base, "unused.sock"), "--agent", "worker"}, args...)...)
		if o.Code != int(protocol.ExitUsage) || o.errCode() != string(protocol.CodeBadRequest) || o.Stdout != "" {
			t.Fatalf("%v：期望本地用法错误（退出码 1、error: BAD_REQUEST、stdout 为空），实际 %s", args, o)
		}
	}
	if v := i2Item(ui, id); v.State != protocol.StatePending || v.Holder != nil || v.Resume != nil {
		t.Fatalf("被拒绝的 CLI 命令不应改变事项：%+v", v)
	}
	if after := ui.status().Counts; !reflect.DeepEqual(before, after) {
		t.Fatalf("被拒绝的 CLI 命令不应发出 RPC：之前 %+v，之后 %+v", before, after)
	}

	// 服务端：绕过 CLI 也拒绝，tasks.claim 与 tasks.track 都校验。
	agent := s.raw()
	tok := s.credential("worker").Token
	for _, m := range []struct {
		method protocol.Method
		params any
	}{
		{protocol.MethodTasksClaim, protocol.TasksClaimParams{TaskID: protocol.Ptr(id), Resume: &protocol.Resume{Template: protocol.ResumeClaudeCode, SessionID: "-abc", Cwd: protocol.Ptr("/tmp")}}},
		{protocol.MethodTasksClaim, protocol.TasksClaimParams{TaskID: protocol.Ptr(id), Resume: &protocol.Resume{Template: protocol.ResumeCodex, SessionID: "-abc", Cwd: protocol.Ptr("/tmp")}}},
		{protocol.MethodTasksTrack, protocol.TasksTrackParams{Title: "自登记", Resume: &protocol.Resume{Template: protocol.ResumeClaudeCode, SessionID: "-abc", Cwd: protocol.Ptr("/tmp")}}},
		{protocol.MethodTasksTrack, protocol.TasksTrackParams{Title: "自登记", Resume: &protocol.Resume{Template: protocol.ResumeCodex, SessionID: "-abc", Cwd: protocol.Ptr("/tmp")}}},
	} {
		if e := agent.mustErr(tok, m.method, m.params, protocol.CodeBadRequest); e.Details[protocol.DetailField] != "resume" {
			t.Fatalf("%s：want BAD_REQUEST(field=resume)，实际 %+v", m.method, e)
		}
	}
	if v := i2Item(ui, id); v.State != protocol.StatePending || v.Holder != nil || v.Resume != nil {
		t.Fatalf("被拒绝的 claim 不应改变事项：%+v", v)
	}
	if after := ui.status().Counts; !reflect.DeepEqual(before, after) {
		t.Fatalf("被拒绝的 claim、track 不应改变计数：之前 %+v，之后 %+v", before, after)
	}

	// 合法对照：cindy 的 session_id 可以以 - 开头（CLI 与服务端都放行），服务端原样保存。
	var claimed protocol.TaskLeaseResult
	s.ctlJSON(&claimed, "--agent", "worker", "tasks", "claim", id, "--resume-template=cindy", "--session-id=-c1")
	if v := i2Item(ui, id); v.State != protocol.StateInProgress || !claimed.Task.HeldByMe || claimed.Lease == "" ||
		v.Resume == nil || v.Resume.Template != protocol.ResumeCindy || v.Resume.SessionID != "-c1" {
		t.Fatalf("cindy 的 resume：item=%+v claim=%+v", v.Resume, claimed.Task)
	}
	// claude-code、codex 用不以 - 开头的会话 ID 照常成功。
	var tracked protocol.TaskLeaseResult
	agent.mustOK(tok, protocol.MethodTasksTrack, protocol.TasksTrackParams{Title: "自登记", Resume: &protocol.Resume{Template: protocol.ResumeClaudeCode, SessionID: "abc-1", Cwd: protocol.Ptr("/tmp")}}, &tracked)
	if v := i2Item(ui, tracked.Task.ID); v.Resume == nil || v.Resume.Template != protocol.ResumeClaudeCode || v.Resume.SessionID != "abc-1" || v.Resume.Cwd == nil || *v.Resume.Cwd != "/tmp" {
		t.Fatalf("claude-code 的 track resume：%+v", v.Resume)
	}
	agent.mustOK(tok, protocol.MethodTasksTrack, protocol.TasksTrackParams{Title: "自登记二", Resume: &protocol.Resume{Template: protocol.ResumeCodex, SessionID: "abc-2", Cwd: protocol.Ptr("/tmp")}}, &tracked)
	if v := i2Item(ui, tracked.Task.ID); v.Resume == nil || v.Resume.Template != protocol.ResumeCodex || v.Resume.SessionID != "abc-2" {
		t.Fatalf("codex 的 track resume：%+v", v.Resume)
	}
	agent.mustOK(tok, protocol.MethodTasksTrack, protocol.TasksTrackParams{Title: "自登记三", Resume: &protocol.Resume{Template: protocol.ResumeCindy, SessionID: "-abc"}}, &tracked)
	if v := i2Item(ui, tracked.Task.ID); v.Resume == nil || v.Resume.SessionID != "-abc" {
		t.Fatalf("cindy 的 track resume：%+v", v.Resume)
	}
}
