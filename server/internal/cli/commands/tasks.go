package commands

import (
	"context"
	"fmt"
	"io"

	"github.com/csh0101/loopback/server/internal/cli"
	"github.com/csh0101/loopback/server/internal/protocol"
)

func init() {
	reg("tasks list", "列出事项：[--scope claimable|mine|all]", runTasksList)
	reg("tasks claim", "领取指定事项：ID [--takeover] [--resume-template T --session-id ID [--cwd D]]", runTasksClaim)
	reg("tasks get", "查看事项：ID", runTasksGet)
	reg("tasks plan", "报计划：ID --lease L --step S [--step S]…", runTasksPlan)
	reg("tasks progress", "报进度：ID --lease L [--text S] [--step N | --done]（N 从 0 开始）", runTasksProgress)
	reg("tasks update", "修改标题或摘要：ID --lease L [--title S] [--summary S]", runTasksUpdate)
	reg("tasks ask", "向用户提问：ID --lease L --question S [--choice S]…", runTasksAsk)
	reg("tasks release", "放弃事项：ID --lease L [--reason S]", runTasksRelease)
	reg("tasks track", "自登记交付型任务：--title S [--summary S] [--resume-…]", runTasksTrack)
}

// CursorLinePrefix 是 `tasks ask` 输出的最后一行前缀（§7.2「打印 cursor」）：`CURSOR=<n>`，供随后的 `tasks wait --after` 使用。
const CursorLinePrefix = "CURSOR="

// runTasksList 实现 `tasks list`（SPEC §7.2、§6.5.1 tasks.list）。
func runTasksList(ctx context.Context, c *cli.Context, args []string) error {
	p, err := parseArgs(args, []flagSpec{{"--scope", flagString}}, 0)
	if err != nil {
		return err
	}
	params := protocol.TasksListParams{}
	if p.has("--scope") {
		switch sc := protocol.TaskScope(p.str("--scope")); sc {
		case protocol.ScopeClaimable, protocol.ScopeMine, protocol.ScopeAll:
			params.Scope = sc
		default:
			return cli.UsageErrorf("--scope 只接受 claimable、mine、all：%q", sc)
		}
	}
	s, err := open(ctx, c)
	if err != nil {
		return err
	}
	defer s.close()
	var res protocol.TasksListResult
	if err := s.query(ctx, protocol.MethodTasksList, params, &res); err != nil {
		return err
	}
	return c.Emit(res, func(w io.Writer) {
		if len(res.Tasks) == 0 {
			fmt.Fprintln(w, "没有事项")
			return
		}
		for _, t := range res.Tasks {
			mine := ""
			if t.HeldByMe {
				mine = " held_by_me"
			}
			fmt.Fprintf(w, "%s state=%s round=%d%s %s\n", t.ID, t.State, t.Round, mine, clean(t.Title))
		}
	})
}

// runTasksClaim 实现 `tasks claim ID`（SPEC §7.2、§6.5.1 tasks.claim、§18.3）。
// 带着 --lease 时一并发送：它与当前有效租约匹配时服务原样返回（AM-002 P00-01）。
func runTasksClaim(ctx context.Context, c *cli.Context, args []string) error {
	p, err := parseArgs(args, withSpecs([]flagSpec{{"--takeover", flagBool}}, resumeSpecs), 1)
	if err != nil {
		return err
	}
	id, err := taskArg(p)
	if err != nil {
		return err
	}
	resume, err := parseResume(p)
	if err != nil {
		return err
	}
	params := protocol.TasksClaimParams{TaskID: strPtr(id), Resume: resume}
	if p.flag("--takeover") {
		params.Takeover = new(bool)
		*params.Takeover = true
	}
	if c.Lease != "" {
		params.Lease = strPtr(c.Lease)
	}
	s, err := open(ctx, c)
	if err != nil {
		return err
	}
	defer s.close()
	var res protocol.TaskLeaseResult
	if err := s.mutate(ctx, protocol.MethodTasksClaim, params, &res); err != nil {
		return err
	}
	return emitTaskLease(c, res)
}

// runTasksGet 实现 `tasks get ID`（SPEC §7.2、§6.5.1 tasks.get）。
func runTasksGet(ctx context.Context, c *cli.Context, args []string) error {
	p, err := parseArgs(args, nil, 1)
	if err != nil {
		return err
	}
	id, err := taskArg(p)
	if err != nil {
		return err
	}
	s, err := open(ctx, c)
	if err != nil {
		return err
	}
	defer s.close()
	var res protocol.TasksGetResult
	if err := s.query(ctx, protocol.MethodTasksGet, protocol.TasksGetParams{TaskID: id}, &res); err != nil {
		return err
	}
	return c.Emit(res, func(w io.Writer) { writeTaskDetail(w, res.Task) })
}

// holderCall 发一个持有者变更 RPC 并输出事项（SPEC §5.9、§6.5.1 `→ {task}`）。
func holderCall(ctx context.Context, c *cli.Context, method protocol.Method, params any) error {
	s, err := open(ctx, c)
	if err != nil {
		return err
	}
	defer s.close()
	var res protocol.TaskResult
	if err := s.mutate(ctx, method, params, &res); err != nil {
		return err
	}
	return c.Emit(res, func(w io.Writer) { writeTask(w, res.Task) })
}

// holderArgs 解析持有者命令的编号和租约（SPEC §5.9）。
func holderArgs(c *cli.Context, args []string, specs []flagSpec) (*parsedArgs, protocol.Id, string, error) {
	p, err := parseArgs(args, specs, 1)
	if err != nil {
		return nil, "", "", err
	}
	id, err := taskArg(p)
	if err != nil {
		return nil, "", "", err
	}
	lease, err := requireLease(c)
	if err != nil {
		return nil, "", "", err
	}
	return p, id, lease, nil
}

// runTasksPlan 实现 `tasks plan ID --lease L --step S…`（SPEC §7.2、§6.5.1 tasks.plan：1–20 步）。
func runTasksPlan(ctx context.Context, c *cli.Context, args []string) error {
	p, id, lease, err := holderArgs(c, args, []flagSpec{{"--step", flagList}})
	if err != nil {
		return err
	}
	if err := p.validateText("--step", 1, 80, false); err != nil {
		return err
	}
	steps := p.list("--step")
	if len(steps) < 1 || len(steps) > 20 {
		return cli.UsageErrorf("计划需要 1–20 个 --step，实际 %d 个", len(steps))
	}
	return holderCall(ctx, c, protocol.MethodTasksPlan, protocol.TasksPlanParams{TaskID: id, Lease: lease, Steps: steps})
}

// runTasksProgress 实现 `tasks progress`（SPEC §7.2、§6.5.1 tasks.progress）。
// `--step N` 的 N 取 Step.index，从 0 开始（AM-008）；`--step` 与 `--done` 不能同时使用。
func runTasksProgress(ctx context.Context, c *cli.Context, args []string) error {
	p, id, lease, err := holderArgs(c, args, []flagSpec{{"--text", flagString}, {"--step", flagString}, {"--done", flagBool}})
	if err != nil {
		return err
	}
	if err := p.validateText("--text", 0, 200, false); err != nil {
		return err
	}
	params := protocol.TasksProgressParams{TaskID: id, Lease: lease, Text: optStr(p, "--text")}
	if p.has("--step") {
		n, err := parseNonNegInt("--step", p.str("--step"))
		if err != nil {
			return err
		}
		if n >= 20 {
			return cli.UsageError("--step 的范围是 0–19")
		}
		step := int(n)
		params.Step = &step
	}
	if p.flag("--done") {
		if params.Step != nil {
			return cli.UsageError("--step 和 --done 不能同时使用")
		}
		params.Done = new(bool)
		*params.Done = true
	}
	if params.Text == nil && params.Step == nil && params.Done == nil {
		return cli.UsageError("需要 --text、--step 或 --done 之一")
	}
	return holderCall(ctx, c, protocol.MethodTasksProgress, params)
}

// runTasksUpdate 实现 `tasks update`（SPEC §7.2、§6.5.1 tasks.update）。
func runTasksUpdate(ctx context.Context, c *cli.Context, args []string) error {
	p, id, lease, err := holderArgs(c, args, []flagSpec{{"--title", flagString}, {"--summary", flagString}})
	if err != nil {
		return err
	}
	if err := p.validateText("--title", 1, 120, false); err != nil {
		return err
	}
	if err := p.validateText("--summary", 0, 500, false); err != nil {
		return err
	}
	params := protocol.TasksUpdateParams{TaskID: id, Lease: lease, Title: optStr(p, "--title"), Summary: optStr(p, "--summary")}
	if params.Title == nil && params.Summary == nil {
		return cli.UsageError("需要 --title 或 --summary")
	}
	return holderCall(ctx, c, protocol.MethodTasksUpdate, params)
}

// runTasksAsk 实现 `tasks ask`（SPEC §7.2、§6.5.1 tasks.ask：最多 4 个选项）。
// 人类可读输出的最后一行是 `CURSOR=<cursor>`，用于随后的 `tasks wait --task ID --after <cursor>`。
func runTasksAsk(ctx context.Context, c *cli.Context, args []string) error {
	p, id, lease, err := holderArgs(c, args, []flagSpec{{"--question", flagString}, {"--choice", flagList}})
	if err != nil {
		return err
	}
	if p.str("--question") == "" {
		return cli.UsageError("需要 --question")
	}
	if err := p.validateText("--question", 1, 1000, true); err != nil {
		return err
	}
	if err := p.validateText("--choice", 1, 40, false); err != nil {
		return err
	}
	params := protocol.TasksAskParams{TaskID: id, Lease: lease, Question: p.str("--question")}
	if choices := p.list("--choice"); len(choices) > 0 {
		if len(choices) > 4 {
			return cli.UsageErrorf("最多 4 个 --choice，实际 %d 个", len(choices))
		}
		l := protocol.List[string](choices)
		params.Choices = &l
	}
	s, err := open(ctx, c)
	if err != nil {
		return err
	}
	defer s.close()
	var res protocol.TaskResult
	if err := s.mutate(ctx, protocol.MethodTasksAsk, params, &res); err != nil {
		return err
	}
	return c.Emit(res, func(w io.Writer) {
		writeTask(w, res.Task)
		fmt.Fprintf(w, "%s%d\n", CursorLinePrefix, res.Cursor)
	})
}

// runTasksRelease 实现 `tasks release`（SPEC §7.2、§6.5.1 tasks.release：reason ≤200 字符）。
func runTasksRelease(ctx context.Context, c *cli.Context, args []string) error {
	p, id, lease, err := holderArgs(c, args, []flagSpec{{"--reason", flagString}})
	if err != nil {
		return err
	}
	if err := p.validateText("--reason", 0, 200, false); err != nil {
		return err
	}
	return holderCall(ctx, c, protocol.MethodTasksRelease, protocol.TasksReleaseParams{TaskID: id, Lease: lease, Reason: optStr(p, "--reason")})
}

// runTasksTrack 实现 `tasks track`（SPEC §7.2、§6.5.1 tasks.track、§8.4）：成功时最后两行是 TASK= 与 LEASE=。
func runTasksTrack(ctx context.Context, c *cli.Context, args []string) error {
	p, err := parseArgs(args, withSpecs([]flagSpec{{"--title", flagString}, {"--summary", flagString}}, resumeSpecs), 0)
	if err != nil {
		return err
	}
	if err := p.validateText("--title", 1, 120, false); err != nil {
		return err
	}
	if err := p.validateText("--summary", 0, 500, false); err != nil {
		return err
	}
	if p.str("--title") == "" {
		return cli.UsageError("需要 --title")
	}
	resume, err := parseResume(p)
	if err != nil {
		return err
	}
	s, err := open(ctx, c)
	if err != nil {
		return err
	}
	defer s.close()
	var res protocol.TaskLeaseResult
	params := protocol.TasksTrackParams{Title: p.str("--title"), Summary: optStr(p, "--summary"), Resume: resume}
	if err := s.mutate(ctx, protocol.MethodTasksTrack, params, &res); err != nil {
		return err
	}
	return emitTaskLease(c, res)
}
