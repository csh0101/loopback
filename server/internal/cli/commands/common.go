package commands

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/csh0101/loopback/server/internal/cli"
	"github.com/csh0101/loopback/server/internal/protocol"
)

// waitMargin 是阻塞调用在服务端等待时长之外多给的客户端超时（§7.1：wait 类调用用各自的总时长）。
const waitMargin = 10 * time.Second

// maxWaitSeconds 是 wait_s、timeout_s 的上限（§6.5.1、§14.1 rpc.wait_max_seconds 默认值）。
const maxWaitSeconds = 300

// reg 登记一条命令（§7.2）。
func reg(path string, summary string, run func(ctx context.Context, c *cli.Context, args []string) error) {
	cli.Register(cli.Command{Path: strings.Fields(path), Summary: summary, Run: run})
}

// session 是一条命令内的 RPC 会话：同一个连接、同一个操作 ID（§5.6、§7.1）。
type session struct {
	c   *cli.Context
	tr  cli.Transport
	op  string
	seq int
}

// open 按当前身份建立连接（§7.1）。调用方负责 close。
func open(ctx context.Context, c *cli.Context) (*session, error) {
	tr, err := c.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &session{c: c, tr: tr, op: c.NewOpID()}, nil
}

func (s *session) close() { _ = s.tr.Close() }

// nextID 返回本命令下一个 RPC 的 request_id：`<操作 ID>-<序号>`（§5.6）。
func (s *session) nextID() string {
	s.seq++
	return cli.OpRequestID(s.op, s.seq)
}

// query 发一个只读 RPC。
func (s *session) query(ctx context.Context, m protocol.Method, params, result any) error {
	return s.tr.Call(ctx, m, params, result, cli.CallOptions{Timeout: s.c.Timeout})
}

// mutate 发一个变更 RPC，request_id 用本命令的下一个序号（§5.6）。
func (s *session) mutate(ctx context.Context, m protocol.Method, params, result any) error {
	return s.mutateID(ctx, s.nextID(), m, params, result)
}

// mutateID 用指定的 request_id 发一个变更 RPC（§18.5 的 `<op>-b<i>` 等）。
func (s *session) mutateID(ctx context.Context, id string, m protocol.Method, params, result any) error {
	return s.tr.Call(ctx, m, params, result, cli.CallOptions{Timeout: s.c.Timeout, RequestID: id})
}

// requireLease 返回 --lease / LOOPBACK_LEASE；持有者命令缺少时是用法错误（§7.1、§5.9）。
func requireLease(c *cli.Context) (string, error) {
	if c.Lease == "" {
		return "", cli.UsageError("缺少 --lease（或 LOOPBACK_LEASE）")
	}
	return c.Lease, nil
}

// taskArg 读取并规范化唯一的事项编号参数（§4.2、C-05）。
func taskArg(p *parsedArgs) (protocol.Id, error) {
	raw, err := requireOne(p, "事项编号")
	if err != nil {
		return "", err
	}
	return cli.ParseTaskID(raw)
}

// resumeSpecs 是「回到 X」的三个参数（§7.2 `--resume-…`、§8.3）。
var resumeSpecs = []flagSpec{
	{"--resume-template", flagString},
	{"--session-id", flagString},
	{"--cwd", flagString},
}

var sessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// parseResume 组装 Resume（§8.3）。只做本地的格式检查，完整校验在服务端（BAD_REQUEST field=resume）。
// claude-code、codex 的 --session-id 不能以 - 开头：App 把它作为参数传给 claude、codex，前导短横线会被
// 当成选项。以 - 开头的值只能用 --session-id=… 传入，参数解析本身拦不住，所以这里必须拒绝。
func parseResume(p *parsedArgs) (*protocol.Resume, error) {
	tmpl, sid, cwd := p.str("--resume-template"), p.str("--session-id"), p.str("--cwd")
	if !p.has("--resume-template") {
		if p.has("--session-id") || p.has("--cwd") {
			return nil, cli.UsageError("--session-id、--cwd 需要与 --resume-template 一起使用")
		}
		return nil, nil
	}
	switch protocol.ResumeTemplate(tmpl) {
	case protocol.ResumeCindy, protocol.ResumeClaudeCode, protocol.ResumeCodex:
	default:
		return nil, cli.UsageErrorf("--resume-template 只接受 cindy、claude-code、codex：%q", tmpl)
	}
	if !sessionIDPattern.MatchString(sid) {
		return nil, cli.UsageError("--session-id 需要 1–128 个字母、数字或 ._:-")
	}
	if strings.IndexFunc(cwd, unicode.IsControl) >= 0 {
		return nil, cli.UsageError("--cwd 不允许控制字符")
	}
	if protocol.ResumeTemplate(tmpl) != protocol.ResumeCindy {
		if strings.HasPrefix(sid, "-") {
			return nil, cli.UsageError("claude-code、codex 的 --session-id 不能以 - 开头（会被当成命令行选项）")
		}
		if !filepath.IsAbs(cwd) {
			return nil, cli.UsageError("--cwd 需要绝对目录路径")
		}
		st, err := os.Stat(cwd)
		if err != nil || !st.IsDir() {
			return nil, cli.UsageError("--cwd 必须是已存在的目录")
		}
	}
	r := &protocol.Resume{Template: protocol.ResumeTemplate(tmpl), SessionID: sid}
	if p.has("--cwd") {
		r.Cwd = &cwd
	}
	return r, nil
}

// withSpecs 合并参数声明。
func withSpecs(groups ...[]flagSpec) []flagSpec {
	var out []flagSpec
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}

// strPtr 返回 s 的指针。
func strPtr(s string) *string { return &s }

// optStr 在参数出现时返回其值的指针，否则为 nil。
func optStr(p *parsedArgs, name string) *string {
	if !p.has(name) {
		return nil
	}
	return strPtr(p.str(name))
}

// clean 把自由文本压成一行再输出（§17.6）：换行、回车和其他控制字符转义成 `\n`、`\r`、`\xNN`，
// 这样标题、摘要等不可信字段无法伪造 `answer:`、`reason=`、`TASK=` 之类的输出行。
func clean(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == 0x2028 || r == 0x2029:
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// writeTask 输出一个事项的可读摘要（§7.2）。所有自由文本经 clean 转义。
func writeTask(w io.Writer, t protocol.TaskView) {
	fmt.Fprintf(w, "%s %s\n", t.ID, clean(t.Title))
	fmt.Fprintf(w, "state=%s round=%d\n", t.State, t.Round)
	if t.Summary != "" {
		fmt.Fprintf(w, "summary: %s\n", clean(t.Summary))
	}
	if r := t.Research; r != nil {
		fmt.Fprintf(w, "research_question=%s\n", clean(r.Question))
		fmt.Fprintf(w, "research_decision=%s\n", clean(r.Decision))
		fmt.Fprintf(w, "research_skill=%s\n", clean(r.Skill))
		fmt.Fprintf(w, "research_external=%t\n", r.ExternalSources)
		for _, source := range r.Sources {
			if source.URL != nil {
				fmt.Fprintf(w, "source %s %s %s\n", source.Key, clean(*source.URL), clean(source.Title))
			} else {
				fmt.Fprintf(w, "source %s (无链接) %s\n", source.Key, clean(source.Title))
			}
		}
	}
	if len(t.UntrustedFields) > 0 {
		fields := make([]string, len(t.UntrustedFields))
		for i, f := range t.UntrustedFields {
			fields[i] = string(f)
		}
		fmt.Fprintf(w, "untrusted_fields=%s\n", strings.Join(fields, ","))
	}
}

func emitTaskLease(c *cli.Context, res protocol.TaskLeaseResult) error {
	return c.Emit(res, func(w io.Writer) {
		writeTask(w, res.Task)
		fmt.Fprintf(w, "%s%d\n%s%s\n%s%s\n", CursorLinePrefix, res.Cursor, cli.TaskLinePrefix, res.Task.ID, cli.LeaseLinePrefix, res.Lease)
	})
}

// writeTaskDetail 输出 tasks get 的详细内容：计划、问答、返工意见、上一轮提交（§6.4 TaskView、§8.2 第 6 条）。
func writeTaskDetail(w io.Writer, t protocol.TaskView) {
	writeTask(w, t)
	fmt.Fprintf(w, "origin=%s %s", clean(t.Origin.SourceType), clean(t.Origin.ChannelLabel))
	if t.Origin.SenderLabel != nil {
		fmt.Fprintf(w, " sender=%s", clean(*t.Origin.SenderLabel))
	}
	if t.Origin.URL != nil {
		fmt.Fprintf(w, " url=%s", clean(*t.Origin.URL))
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "held_by_me=%t\n", t.HeldByMe)
	for _, st := range t.Plan {
		fmt.Fprintf(w, "step %d [%s] %s\n", st.Index, st.Status, clean(st.Title))
	}
	if t.ProgressText != "" {
		fmt.Fprintf(w, "progress: %s\n", clean(t.ProgressText))
	}
	for _, ex := range t.Exchanges {
		fmt.Fprintf(w, "question #%d: %s\n", ex.Seq, clean(ex.Question))
		for _, ch := range ex.Choices {
			fmt.Fprintf(w, "  choice: %s\n", clean(ch))
		}
		switch {
		case ex.Withdrawn:
			fmt.Fprintln(w, "  (withdrawn)")
		case ex.Answer != nil:
			fmt.Fprintf(w, "  answer: %s\n", clean(*ex.Answer))
		}
	}
	if t.ReworkFeedback != nil {
		fmt.Fprintf(w, "rework_feedback: %s\n", clean(*t.ReworkFeedback))
	}
	if ps := t.PreviousSubmission; ps != nil {
		fmt.Fprintf(w, "previous_submission round=%d: %s\n", ps.Round, clean(ps.Summary))
		for _, a := range ps.Artifacts {
			fmt.Fprintf(w, "  artifact %s %s (%d bytes)\n", a.ID, clean(a.Name), a.Size)
		}
	}
}
