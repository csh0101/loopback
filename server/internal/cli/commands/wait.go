package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"github.com/csh0101/loopback/server/internal/cli"
	"github.com/csh0101/loopback/server/internal/protocol"
)

func init() {
	reg("tasks next", "等待并领取下一个可领的事项：[--wait S] [--resume-template T --session-id ID [--cwd D]]", runTasksNext)
	reg("tasks wait", "等待事件：[--timeout S] [--task ID --lease L --after CURSOR]", runTasksWait)
}

// defaultWaitSeconds 是 `tasks wait` 缺省的总等待时长（§6.5.1 timeout_s 上限）。
const defaultWaitSeconds = maxWaitSeconds

// ReconnectDelay 是 wait 类命令断线后两次重连之间的间隔（SPEC §7.1）。
// 单次重连本身还有 transport 的 0.5、1、2 秒退避。测试可以调小。
var ReconnectDelay = 500 * time.Millisecond

// now 是时钟，测试不替换。
var now = time.Now

// secondsDuration 把秒数换成 Duration。
func secondsDuration(s int) time.Duration { return time.Duration(s) * time.Second }

// runTasksNext 实现 `tasks next`（SPEC §7.2、§6.5.1 tasks.claim next=true wait_s=S、§18.3）。
//
// 带 --wait 时，等待期间断线会自动重连并继续等待，直到总时长用完（§7.1）。tasks.claim 是变更方法：
// 整条命令只用一个 request_id，重连后用同一个 request_id 和完全相同的参数重发。
// 服务端若已领取成功，幂等记录给出原结果（租约按 AM-002 轮换）；若没有，重发就是一次新的等待。
// 因此不会出现“领到了但租约丢失”的事项，也不会用新的 request_id 盲目重试（§5.6、§7.1）。
// 总时长用完仍没有确定的回复时：请求曾经发出过，按「结果未知」结束（CLI_OUTCOME_UNKNOWN，退出码 2，
// 可用 tasks list --scope mine 核对、tasks claim --takeover 接手）；否则按连不上服务结束。
func runTasksNext(ctx context.Context, c *cli.Context, args []string) error {
	p, err := parseArgs(args, withSpecs([]flagSpec{{"--wait", flagString}}, resumeSpecs), 0)
	if err != nil {
		return err
	}
	wait := 0
	if p.has("--wait") {
		if wait, err = parseSeconds("--wait", p.str("--wait"), 0, maxWaitSeconds); err != nil {
			return err
		}
	}
	resume, err := parseResume(p)
	if err != nil {
		return err
	}
	next := true
	params := protocol.TasksClaimParams{Next: &next, Resume: resume}
	if wait > 0 {
		params.WaitS = &wait
	}

	s, err := open(ctx, c)
	if err != nil {
		return err
	}
	defer s.close()
	var res protocol.TaskLeaseResult
	if wait == 0 {
		if err := s.mutate(ctx, protocol.MethodTasksClaim, params, &res); err != nil {
			return err
		}
		return emitTaskLease(c, res)
	}

	id := s.nextID()
	deadline := now().Add(secondsDuration(wait))
	var unknown error
	for {
		// 每次调用的客户端超时都按剩余总时长加余量计算，整条命令最长约 wait + waitMargin（再加重连退避）。
		// 重发时服务端会重新开始一次 wait 秒的等待；客户端到点先断开时，服务端随连接关闭结束等待，
		// 这次重发是否已领取无法确认，按「结果未知」结束（§7.1）。
		opt := cli.CallOptions{Timeout: remainingOrZero(deadline) + waitMargin, RequestID: id}
		err := s.tr.Call(ctx, protocol.MethodTasksClaim, params, &res, opt)
		if err == nil {
			return emitTaskLease(c, res)
		}
		var perr *protocol.Error
		if errors.As(err, &perr) {
			// 收到确定的业务结果（含 NO_TASK_AVAILABLE），不重试（§7.1）。
			return err
		}
		if cli.IsOutcomeUnknown(err) {
			unknown = err
		}
		if !cli.IsDisconnected(err) && !cli.IsOutcomeUnknown(err) {
			// 降级、实例更换、身份异常等无法继续重连；但之前的请求可能已经执行，仍按结果未知报告。
			if unknown != nil {
				return unknown
			}
			return err
		}
		if stop := reconnectPause(ctx, deadline); stop {
			if unknown != nil {
				return unknown
			}
			return err
		}
	}
}

// remainingOrZero 返回距 deadline 的剩余时长，已过期时为 0。
func remainingOrZero(deadline time.Time) time.Duration {
	if d := deadline.Sub(now()); d > 0 {
		return d
	}
	return 0
}

// reconnectPause 在下一次重连前等一会儿；总时长已用完或命令被取消时返回 true（SPEC §7.1）。
func reconnectPause(ctx context.Context, deadline time.Time) bool {
	if ctx.Err() != nil {
		return true
	}
	remaining := deadline.Sub(now())
	if remaining <= 0 {
		return true
	}
	d := ReconnectDelay
	if d > remaining {
		d = remaining
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return true
	case <-t.C:
		return !now().Before(deadline)
	}
}

// runTasksWait 实现 `tasks wait`（SPEC §7.2、§6.5.1 tasks.wait、§18.4）。
//
// 不带 --task：等到出现可领事项（只通知不领取）。带 --task：需要 --lease 和 --after（§7.2 的参数组），
// 等 --after 之后与我有关的事件；固定的 after_cursor 让重连后不漏也不重复。
// tasks.wait 不是变更方法；等待期间断线时自动重连，用剩余时长和同一个 after_cursor 继续等待，
// 直到总时长用完（§7.1）。正常返回（包括超时）退出码 0；超时输出 `reason=timeout`（§7.3）。
// 人类可读输出的最后一行是 `CURSOR=<cursor>`。
func runTasksWait(ctx context.Context, c *cli.Context, args []string) error {
	p, err := parseArgs(args, []flagSpec{{"--timeout", flagString}, {"--task", flagString}, {"--after", flagString}}, 0)
	if err != nil {
		return err
	}
	total := defaultWaitSeconds
	if p.has("--timeout") {
		if total, err = parseSeconds("--timeout", p.str("--timeout"), 1, maxWaitSeconds); err != nil {
			return err
		}
	}
	var params protocol.TasksWaitParams
	if p.has("--task") {
		id, err := cli.ParseTaskID(p.str("--task"))
		if err != nil {
			return err
		}
		lease, err := requireLease(c)
		if err != nil {
			return err
		}
		params.TaskID, params.Lease = strPtr(id), strPtr(lease)
		if !p.has("--after") {
			return cli.UsageError("--task 需要 --after CURSOR（取领取、提问或提交时输出的 CURSOR=）")
		}
		after, err := parseNonNegInt("--after", p.str("--after"))
		if err != nil {
			return err
		}
		params.AfterCursor = &after
	} else if p.has("--after") {
		return cli.UsageError("--after 需要与 --task 一起使用")
	}

	s, err := open(ctx, c)
	if err != nil {
		return err
	}
	defer s.close()
	deadline := now().Add(secondsDuration(total))
	var res protocol.TasksWaitResult
	for {
		remaining := int(math.Ceil(deadline.Sub(now()).Seconds()))
		if remaining < 1 {
			remaining = 1
		}
		params.TimeoutS = &remaining
		err := s.tr.Call(ctx, protocol.MethodTasksWait, params, &res,
			cli.CallOptions{Timeout: secondsDuration(remaining) + waitMargin})
		if err == nil {
			return c.Emit(res, func(w io.Writer) { writeWaitResult(w, res) })
		}
		if !cli.IsDisconnected(err) {
			return err
		}
		if stop := reconnectPause(ctx, deadline); stop {
			return err
		}
	}
}

// writeWaitResult 输出 tasks.wait 的结果（§7.2、§7.3）：事项详情（含回答）、`reason=<reason>`、`CURSOR=<cursor>`。
func writeWaitResult(w io.Writer, r protocol.TasksWaitResult) {
	if r.Task != nil {
		writeTaskDetail(w, *r.Task)
	}
	fmt.Fprintf(w, "reason=%s\n", r.Reason)
	fmt.Fprintf(w, "%s%d\n", CursorLinePrefix, r.Cursor)
}
