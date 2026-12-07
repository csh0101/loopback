package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// 智能体方法 tasks.*、agents.heartbeat（SPEC §6.5.1、§18.3、§18.4、§5.4、§5.9、§5.10、§5.11）。

func init() { RegisterTasks(Default) }

// RegisterTasks 把 §6.5.1 的全部智能体方法登记到 r（Owners 表里归 P07 的方法）。
// 每个方法的 Validate 是 §5.10 第 5 级字段校验，在幂等重放（第 6 级）之前执行。
func RegisterTasks(r *Registry) {
	RegisterCall(r, protocol.MethodTasksList, handleTasksList, validateTasksList)
	r.Register(protocol.MethodTasksClaim, Handler{Call: handleTasksClaim, Validate: validateTransition})
	RegisterCall(r, protocol.MethodTasksWait, handleTasksWait, validateTasksWait)
	RegisterCall(r, protocol.MethodTasksGet, handleTasksGet, validateTasksGet)
	RegisterTx(r, protocol.MethodTasksPlan, handleTasksPlan, validateParams[protocol.TasksPlanParams])
	RegisterTx(r, protocol.MethodTasksProgress, handleTasksProgress, validateParams[protocol.TasksProgressParams])
	RegisterTx(r, protocol.MethodTasksUpdate, handleTasksUpdate, validateParams[protocol.TasksUpdateParams])
	RegisterTx(r, protocol.MethodTasksAsk, handleTasksAsk, validateParams[protocol.TasksAskParams])
	RegisterTx(r, protocol.MethodTasksSubmit, handleTasksSubmit, validateParams[protocol.TasksSubmitParams])
	RegisterTx(r, protocol.MethodTasksRelease, handleTasksRelease, validateParams[protocol.TasksReleaseParams])
	RegisterTx(r, protocol.MethodTasksTrack, handleTasksTrack, validateParams[protocol.TasksTrackParams])
	RegisterCall(r, protocol.MethodAgentsHeartbeat, handleHeartbeat)
}

// ---- 第 5 级校验 ----

func validateTransition(_ *Env, params any) error { return core.ValidateTransitionParams(params) }

func validateParams[P any](_ *Env, p *P) error { return core.ValidateTransitionParams(p) }

func validateTasksList(_ *Env, p *protocol.TasksListParams) error {
	switch p.Scope {
	case "", protocol.ScopeClaimable, protocol.ScopeMine, protocol.ScopeAll:
		return nil
	}
	return protocol.BadRequest("scope", "scope 应为 claimable、mine 或 all")
}

func validateTasksWait(_ *Env, p *protocol.TasksWaitParams) error { return core.ValidateWait(p) }

func validateTasksGet(_ *Env, p *protocol.TasksGetParams) error {
	if _, err := protocol.ParseItemID(p.TaskID); err != nil {
		return protocol.BadRequest("task_id", "任务编号不合法")
	}
	return nil
}

// ---- 只读方法 ----

// handleTasksList 实现 tasks.list（SPEC §6.5.1、§5.11）：claimable（缺省）按 §5.8 排序；mine 为我持有的（seq 升序）；
// all 为我能看到的全部（seq 降序，新的在前）；最多 200 条。
func handleTasksList(ctx context.Context, env *Env, p *protocol.TasksListParams) (*protocol.TasksListResult, error) {
	c := env.Core
	res := &protocol.TasksListResult{Tasks: protocol.List[protocol.TaskView]{}}
	err := c.Store.Read(ctx, func(tx store.ReadTx) error {
		a, err := core.CurrentAgent(tx, env.Principal)
		if err != nil {
			return err
		}
		var items []*store.Item
		switch p.Scope {
		case protocol.ScopeMine:
			items, err = tx.ListItems(store.ItemQuery{HolderClientID: a.ClientID(), Kinds: []protocol.Kind{protocol.KindTask}})
		case protocol.ScopeAll:
			items, err = visibleItems(ctx, c, tx, a)
		default:
			items, err = core.OrderVisible(ctx, tx, c.Eligibility, a, a.Client, protocol.TasksListMax)
		}
		if err != nil {
			return err
		}
		visible := items[:0]
		for _, item := range items {
			ok, err := c.Visibility.CanSee(ctx, tx, a, item, "")
			if err != nil {
				return err
			}
			if ok {
				visible = append(visible, item)
			}
		}
		items = visible
		if len(items) > protocol.TasksListMax {
			items = items[:protocol.TasksListMax]
		}
		for _, it := range items {
			tv, err := c.Views.TaskView(ctx, tx, it, a)
			if err != nil {
				return err
			}
			res.Tasks = append(res.Tasks, tv)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// visibleItems 返回智能体能看到的全部任务（SPEC §5.11，不带 lease）：有资格的、它持有的、指派给它的、
// 它执行过且处于 awaiting_review 或 done 的。按 seq 降序。
func visibleItems(ctx context.Context, c *core.Core, tx store.ReadTx, a core.Principal) ([]*store.Item, error) {
	task := []protocol.Kind{protocol.KindTask}
	seen := map[int64]*store.Item{}
	for _, q := range []store.ItemQuery{
		{Kinds: task, States: []protocol.State{protocol.StatePending}},
		{Kinds: task, HolderClientID: a.ClientID()},
		{Kinds: task, AssigneeID: a.ClientID()},
		{Kinds: task, ExecutorID: a.ClientID()},
	} {
		items, err := tx.ListItems(q)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			seen[it.Seq] = it
		}
	}
	out := make([]*store.Item, 0, len(seen))
	for _, it := range seen {
		ok, err := c.Visibility.CanSee(ctx, tx, a, it, "")
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, it)
		}
	}
	slices.SortFunc(out, func(x, y *store.Item) int {
		switch {
		case x.Seq > y.Seq:
			return -1
		case x.Seq < y.Seq:
			return 1
		}
		return 0
	})
	return out, nil
}

// handleTasksGet 实现 tasks.get（SPEC §6.5.1、§5.11）：看不到或不存在一律 NOT_FOUND。
func handleTasksGet(ctx context.Context, env *Env, p *protocol.TasksGetParams) (*protocol.TasksGetResult, error) {
	c := env.Core
	var res protocol.TasksGetResult
	err := c.Store.Read(ctx, func(tx store.ReadTx) error {
		a, err := core.CurrentAgent(tx, env.Principal)
		if err != nil {
			return err
		}
		item, err := c.Visibility.GetVisible(ctx, tx, a, p.TaskID, "")
		if err != nil {
			return err
		}
		res.Task, err = c.Views.TaskView(ctx, tx, item, a)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// handleTasksWait 实现 tasks.wait（SPEC §6.5.1、§18.4）。
func handleTasksWait(ctx context.Context, env *Env, p *protocol.TasksWaitParams) (*protocol.TasksWaitResult, error) {
	return env.Core.Waits.Wait(ctx, env.Principal, p)
}

// handleHeartbeat 实现 agents.heartbeat（SPEC §6.5.1、§6.3）：只更新客户端活跃时间（节流落库由 Presence 负责，
// 不推进 event_cursor，AM-002 P00-05），不改任何事项的 progress_at。
func handleHeartbeat(_ context.Context, env *Env, _ *protocol.EmptyParams) (*protocol.AgentsHeartbeatResult, error) {
	c := env.Core
	if id := env.Principal.ClientID(); id != "" {
		c.Presence.Touch(id)
	}
	return &protocol.AgentsHeartbeatResult{ServerTime: protocol.NewTime(c.Clock.Now())}, nil
}

// ---- tasks.claim（SPEC §18.3） ----

// handleTasksClaim 实现 tasks.claim：每次尝试都经 Mutator 在一个写事务里调用 Claims.ClaimOnce（同事务幂等，§5.6）。
// next 且 wait_s>0 时：NO_TASK_AVAILABLE 以 Uncached 回滚、不缓存，随后 Waits.WaitClaimable 挂起到“可能有可领事项”，
// 再重试；到达截止时间后做最后一次尝试，其结果（包括 NO_TASK_AVAILABLE）按 §5.6 照常返回。领取在写事务里原子完成，
// 两个智能体不会领到同一件（E-05）。等待在写事务之外进行，每次尝试单独 Mutate（同一 request_id、同样的原始参数）：
// 原请求与断线重发同时在等时，后到的那次在事务内查到幂等记录，拿到同一件事项（AM-012）。
func handleTasksClaim(ctx context.Context, env *Env, params any) (any, error) {
	p := params.(*protocol.TasksClaimParams)
	c := env.Core
	waitS := 0
	if p.Next != nil && *p.Next && p.WaitS != nil {
		waitS = *p.WaitS
	}
	// 截止时间按单调时钟计（不受墙钟跳变影响，§18.7）。
	until := time.Now().Add(time.Duration(waitS) * time.Second)
	final := waitS <= 0
	for {
		last := final
		raw, err := c.Mutator.Mutate(ctx, env.Principal, env.Method, env.RequestID, env.RawParams,
			func(ctx context.Context, tx store.WriteTx) (any, error) {
				item, lease, err := c.Claims.ClaimOnce(ctx, tx, env.Principal, p)
				if err != nil {
					var pe *protocol.Error
					if !last && core.IsNoTask(err) && errors.As(err, &pe) {
						return nil, core.Uncached(pe)
					}
					return nil, err
				}
				a, err := core.CurrentAgent(tx, env.Principal)
				if err != nil {
					return nil, err
				}
				tv, err := c.Views.TaskView(ctx, tx, item, a)
				if err != nil {
					return nil, err
				}
				return &protocol.TaskLeaseResult{Task: tv, Lease: lease}, nil
			})
		if err == nil {
			return json.RawMessage(raw), nil
		}
		// 只有本次真正执行、以 Uncached 返回的“暂时没有可领的”才继续等；幂等重放出的最终 NO_TASK_AVAILABLE
		// 不是 Uncached，原样返回（§5.6）。
		if last || !core.IsUncached(err) || !core.IsNoTask(err) {
			return nil, unwrapUncached(err)
		}
		switch werr := core.WaitClaimableFor(ctx, c.Waits, env.Principal, env.RequestID, until); {
		case errors.Is(werr, core.ErrWaitDeadline):
			final = true
		case werr != nil:
			return nil, werr
		}
	}
}

// unwrapUncached 把 Uncached 包装的错误还原为协议错误（线上表现相同，§5.6）。
func unwrapUncached(err error) error {
	var pe *protocol.Error
	if core.IsUncached(err) && errors.As(err, &pe) {
		return pe
	}
	return err
}

// ---- 持有者方法（SPEC §5.3 T7–T13，写入由 P03 的 Transitions 完成） ----

func taskResult(ctx context.Context, env *Env, tx store.WriteTx, item *store.Item) (*protocol.TaskResult, error) {
	tv, err := env.Core.Views.TaskView(ctx, tx, item, env.Principal)
	if err != nil {
		return nil, err
	}
	return &protocol.TaskResult{Task: tv}, nil
}

// handleTasksPlan 实现 tasks.plan（SPEC §5.3 T8）。
func handleTasksPlan(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.TasksPlanParams) (*protocol.TaskResult, error) {
	item, err := env.Core.Transitions.Plan(ctx, tx, env.Principal, p)
	if err != nil {
		return nil, err
	}
	return taskResult(ctx, env, tx, item)
}

// handleTasksProgress 实现 tasks.progress（SPEC §5.3 T8；step 取 Step.index，从 0 开始，AM-008）。
func handleTasksProgress(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.TasksProgressParams) (*protocol.TaskResult, error) {
	item, err := env.Core.Transitions.Progress(ctx, tx, env.Principal, p)
	if err != nil {
		return nil, err
	}
	return taskResult(ctx, env, tx, item)
}

// handleTasksUpdate 实现 tasks.update（SPEC §5.3 T9）。
func handleTasksUpdate(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.TasksUpdateParams) (*protocol.TaskResult, error) {
	item, err := env.Core.Transitions.Update(ctx, tx, env.Principal, p)
	if err != nil {
		return nil, err
	}
	return taskResult(ctx, env, tx, item)
}

// handleTasksAsk 实现 tasks.ask（SPEC §5.3 T10）：结果的 cursor 用于随后的 tasks.wait --task（§6.5.1）。
func handleTasksAsk(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.TasksAskParams) (*protocol.TaskResult, error) {
	item, err := env.Core.Transitions.Ask(ctx, tx, env.Principal, p)
	if err != nil {
		return nil, err
	}
	return taskResult(ctx, env, tx, item)
}

// handleTasksSubmit 实现 tasks.submit（SPEC §5.3 T12、§18.5）。
func handleTasksSubmit(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.TasksSubmitParams) (*protocol.TaskResult, error) {
	item, err := env.Core.Transitions.Submit(ctx, tx, env.Principal, p)
	if err != nil {
		return nil, err
	}
	return taskResult(ctx, env, tx, item)
}

// handleTasksRelease 实现 tasks.release（SPEC §5.3 T13）。
func handleTasksRelease(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.TasksReleaseParams) (*protocol.TaskResult, error) {
	item, err := env.Core.Transitions.AgentRelease(ctx, tx, env.Principal, p)
	if err != nil {
		return nil, err
	}
	return taskResult(ctx, env, tx, item)
}

// handleTasksTrack 实现 tasks.track（SPEC §5.3 T7、§8.4）：SERVICE_PAUSED、RULE_DISABLED 由 Transitions.Track 判断。
func handleTasksTrack(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.TasksTrackParams) (*protocol.TaskLeaseResult, error) {
	item, lease, err := env.Core.Transitions.Track(ctx, tx, env.Principal, p)
	if err != nil {
		return nil, err
	}
	tv, err := env.Core.Views.TaskView(ctx, tx, item, env.Principal)
	if err != nil {
		return nil, err
	}
	return &protocol.TaskLeaseResult{Task: tv, Lease: lease}, nil
}
