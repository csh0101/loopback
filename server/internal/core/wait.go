package core

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func init() { newWaits = func(c *Core) Waits { return newWaitHub(c) } }

// ErrWaitDeadline 由 WaitClaimable 在到达 deadline 时返回（SPEC §18.3：调用方随后做最后一次领取尝试）。
var ErrWaitDeadline = errors.New("core: wait deadline reached")

// waiter 是一个挂起的等待者（SPEC §18.4 register waiter）。itemSeq 为 0 表示等待“可领”（kind=claimable）。
type waiter struct {
	clientID         string
	watchIdempotency bool
	itemSeq          int64
	ch               chan struct{} // 容量 1：唤醒信号可合并
}

func (w *waiter) wake() {
	select {
	case w.ch <- struct{}{}:
	default:
	}
}

// waitHub 实现 Waits（SPEC §18.4、§6.7、§18.3 next --wait）。
//
// 不漏唤醒的做法（W-01）：判断与登记都在 mu 里完成；判断用独立的只读事务读取已提交的数据。
// store 先提交、再在写入通道内调用 OnCommit，OnCommit 也要取 mu。所以对任一提交 C：
// 要么 OnCommit(C) 先于判断取得 mu——那么判断时 C 已提交、读得到；要么判断与登记先完成——那么 OnCommit(C) 会唤醒它。
type waitHub struct {
	c *Core

	mu        sync.Mutex
	claimable map[*waiter]struct{}
	byItem    map[int64]map[*waiter]struct{}

	// afterCheck 是测试注入的调度点：在“判断之后、登记之前”调用（仍持有 mu，W-01）。生产为 nil。
	afterCheck func()
}

func newWaitHub(c *Core) *waitHub {
	return &waitHub{c: c, claimable: map[*waiter]struct{}{}, byItem: map[int64]map[*waiter]struct{}{}}
}

func (h *waitHub) register(w *waiter) {
	if w.itemSeq == 0 {
		h.claimable[w] = struct{}{}
		return
	}
	m := h.byItem[w.itemSeq]
	if m == nil {
		m = map[*waiter]struct{}{}
		h.byItem[w.itemSeq] = m
	}
	m[w] = struct{}{}
}

func (h *waitHub) unregister(w *waiter) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if w.itemSeq == 0 {
		delete(h.claimable, w)
		return
	}
	if m := h.byItem[w.itemSeq]; m != nil {
		delete(m, w)
		if len(m) == 0 {
			delete(h.byItem, w.itemSeq)
		}
	}
}

// waiterCount 返回当前登记的等待者数量（测试用）。
func (h *waitHub) waiterCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := len(h.claimable)
	for _, m := range h.byItem {
		n += len(m)
	}
	return n
}

// claimableChanged 报告这次提交是否可能让某件事项对某个智能体变得可领，或改变暂停状态（SPEC §5.8、§5.4、§10）：
// 事项、路由、客户端（批准、移除）、设置与服务状态的变化。
func claimableChanged(ch *store.ChangeSet) bool {
	return len(ch.Items) > 0 || len(ch.RemovedItems) > 0 || ch.Routes || ch.Settings || ch.Service ||
		len(ch.Clients) > 0 || len(ch.RemovedClients) > 0
}

// OnCommit 在每次提交后（写入通道内）唤醒条件可能已满足的等待者（SPEC §18.4 末段、§5 末段）。只发信号，不读库。
func (h *waitHub) OnCommit(c store.Commit) {
	h.mu.Lock()
	defer h.mu.Unlock()
	changed := claimableChanged(&c.Changes)
	for w := range h.claimable {
		// 仅写幂等记录的提交也可能结束同 key 的等待。
		if changed || w.watchIdempotency {
			w.wake()
		}
	}
	for _, ev := range c.Changes.AgentEvents {
		for w := range h.byItem[ev.ItemSeq] {
			if w.clientID == ev.ClientID {
				w.wake()
			}
		}
	}
	if len(c.Changes.Clients) > 0 || len(c.Changes.RemovedClients) > 0 {
		// 客户端被移除或拒绝时，结束它带 task_id 的等待（§16 F20）。
		for _, m := range h.byItem {
			for w := range m {
				if c.Changes.Clients[w.clientID] || c.Changes.RemovedClients[w.clientID] {
					w.wake()
				}
			}
		}
	}
}

// checkFunc 在只读事务里判断等待条件；done 为 true 时等待结束（返回 err）。
type checkFunc func(tx store.ReadTx) (done bool, err error)

// await 实现“判断与登记在同一临界区”的等待循环（SPEC §18.4、§6.7）：每次唤醒后重新判断；
// 计时器到期返回 ErrWaitDeadline；ctx 结束（连接关闭、服务关闭）返回 ctx.Err()。
func (h *waitHub) await(ctx context.Context, w *waiter, timeout time.Duration, check checkFunc) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	registered := false
	defer func() {
		if registered {
			h.unregister(w)
		}
	}()
	for {
		h.mu.Lock()
		var done bool
		err := h.c.Store.Read(ctx, func(tx store.ReadTx) error {
			var err error
			done, err = check(tx)
			return err
		})
		if err != nil || done {
			h.mu.Unlock()
			return err
		}
		if h.afterCheck != nil {
			h.afterCheck()
		}
		if !registered {
			h.register(w)
			registered = true
		}
		h.mu.Unlock()
		select {
		case <-w.ch:
		case <-timer.C:
			return ErrWaitDeadline
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// waitTimeout 返回 tasks.wait 的等待时长：timeout_s 缺省为 rpc.wait_max_seconds，且不超过它（SPEC §6.5.1、§14.1）。
func (h *waitHub) waitTimeout(timeoutS *int) time.Duration {
	max := h.c.Config.RPCWaitMaxSeconds
	if max <= 0 {
		max = 300
	}
	s := max
	if timeoutS != nil && *timeoutS < s {
		s = *timeoutS
	}
	return time.Duration(s) * time.Second
}

// ValidateWait 是 tasks.wait 的第 5 级字段校验（SPEC §6.5.1、§5.10）：task_id 写法；带 task_id 时必须带 lease 和
// after_cursor（AM-012）；after_cursor ≥ 0；timeout_s 在 1..300。供 rpc 的 Validate 与 Wait 复用。
func ValidateWait(in *protocol.TasksWaitParams) error {
	if in.TaskID != nil {
		if err := validateTaskID(*in.TaskID); err != nil {
			return err
		}
		if in.Lease == nil || *in.Lease == "" {
			return protocol.BadRequest("lease", "缺少 lease")
		}
		if in.AfterCursor == nil {
			return protocol.BadRequest("after_cursor", "缺少 after_cursor") // AM-012
		}
	}
	if in.AfterCursor != nil && *in.AfterCursor < 0 {
		return protocol.BadRequest("after_cursor", "after_cursor 不合法")
	}
	if in.TimeoutS != nil && (*in.TimeoutS < 1 || *in.TimeoutS > 300) {
		return protocol.BadRequest("timeout_s", "timeout_s 应为 1..300")
	}
	return nil
}

// ClaimableReason 返回不带 task_id 的 wait 的 reason（SPEC §6.5.1）：指派给 A 的返工为 rework，其余为 claimable。
func ClaimableReason(item *store.Item, agentID string) protocol.WaitReason {
	if item.Round > 1 && strEq(item.AssigneeClientID, agentID) {
		return protocol.WaitRework
	}
	return protocol.WaitClaimable
}

// Wait 实现 tasks.wait（SPEC §6.5.1、§18.4、§6.7、§5.4）：
//
//   - 不带 task_id：服务暂停时 SERVICE_PAUSED（等待途中暂停也一样）；有可领事项时立即返回第一件
//     （reason 为 claimable 或 rework），只通知不领取；否则挂起直到出现。
//   - 带 task_id：NOT_FOUND（第 7 级）→ lease 必须是有效的或以 submitted 结束的（TASK_NOT_HELD，第 10 级）；
//     after_cursor（必填，AM-012）之后已有与我有关的事件时立即返回第一条（reason、cursor 取该事件），否则挂起。
//     不受暂停影响（§5.4）。
//
// 超时返回 {task:null, reason:"timeout", cursor: 当前}。挂起期间保持在线（Presence.BeginWait）。
func (h *waitHub) Wait(ctx context.Context, p Principal, in *protocol.TasksWaitParams) (*protocol.TasksWaitResult, error) {
	if p.Role != protocol.RoleAgent || p.Client == nil {
		return nil, errForbidden()
	}
	if err := ValidateWait(in); err != nil {
		return nil, err
	}
	end := h.c.Presence.BeginWait(p.ClientID())
	defer end()
	var res *protocol.TasksWaitResult
	var check checkFunc
	w := &waiter{clientID: p.ClientID(), ch: make(chan struct{}, 1)}
	if in.TaskID == nil {
		check = func(tx store.ReadTx) (bool, error) {
			cur, err := CurrentAgent(tx, p)
			if err != nil {
				return true, err
			}
			acc, err := Accepting(tx)
			if err != nil {
				return true, err
			}
			if !acc {
				return true, protocol.NewError(protocol.CodeServicePaused, "")
			}
			items, err := OrderVisible(ctx, tx, h.c.Eligibility, cur, cur.Client, 1)
			if err != nil || len(items) == 0 {
				return false, err
			}
			tv, err := h.c.Views.TaskView(ctx, tx, items[0], cur)
			if err != nil {
				return true, err
			}
			res = &protocol.TasksWaitResult{Task: &tv, Reason: ClaimableReason(items[0], cur.ClientID()), Cursor: tx.Cursor()}
			return true, nil
		}
	} else {
		var seq, after int64
		lease := *in.Lease
		if err := h.c.Store.Read(ctx, func(tx store.ReadTx) error {
			cur, err := CurrentAgent(tx, p)
			if err != nil {
				return err
			}
			item, err := h.c.Visibility.GetVisible(ctx, tx, cur, *in.TaskID, lease)
			if err != nil {
				return err
			}
			if err := h.c.Leases.Check(ctx, tx, item, cur, lease, true); err != nil {
				return err
			}
			seq, after = item.Seq, *in.AfterCursor
			return nil
		}); err != nil {
			return nil, err
		}
		w.itemSeq = seq
		check = func(tx store.ReadTx) (bool, error) {
			cur, err := CurrentAgent(tx, p)
			if err != nil {
				return true, err // 等待途中被移除或拒绝：UNAUTHENTICATED（§16 F20）
			}
			evs, err := tx.AgentEvents(seq, p.ClientID(), after)
			if err != nil || len(evs) == 0 {
				return false, err
			}
			item, err := h.c.Visibility.GetVisible(ctx, tx, cur, *in.TaskID, lease)
			if err != nil {
				return true, err
			}
			tv, err := h.c.Views.TaskView(ctx, tx, item, cur)
			if err != nil {
				return true, err
			}
			res = &protocol.TasksWaitResult{Task: &tv, Reason: evs[0].Reason, Cursor: evs[0].Cursor}
			return true, nil
		}
	}
	err := h.await(ctx, w, h.waitTimeout(in.TimeoutS), check)
	if errors.Is(err, ErrWaitDeadline) {
		// 最后一次判断与超时游标取自同一快照，防止跳过同时提交的事件。
		if err := h.c.Store.Read(ctx, func(tx store.ReadTx) error {
			done, err := check(tx)
			if !done && err == nil {
				res = &protocol.TasksWaitResult{Reason: protocol.WaitTimeout, Cursor: tx.Cursor()}
			}
			return err
		}); err != nil {
			return nil, err
		}
		return res, nil
	}
	if err != nil {
		return nil, err
	}
	return res, nil
}

// WaitClaimable 阻塞到“可能出现 A 可领的事项”或 deadline（SPEC §18.3 claim next 带 wait_s 的循环）：
// 在与 OnCommit 互斥的临界区里判断“A 现在有可领事项，或服务已暂停”，
// 成立时返回 nil（调用方随后在写事务里重试领取，由它报告 SERVICE_PAUSED 等错误）；
// 凭据作废时直接返回身份错误，否则登记并挂起，被唤醒后重新判断。到达 deadline 返回 ErrWaitDeadline；ctx 结束返回 ctx.Err()。
func (h *waitHub) WaitClaimable(ctx context.Context, p Principal, deadline time.Time) error {
	return h.waitClaimable(ctx, p, "", deadline.Sub(h.c.Clock.Now()))
}

// WaitClaimableFor 与 Waits.WaitClaimable 相同（SPEC §18.3），另外在调用方 (client, requestID) 的幂等记录出现时立即返回
// （AM-012：原请求与断线重发同时 next --wait，一方领到后另一方不必等到截止时间）。deadline 使用 time.Now 的单调读数；w 不是本包的实现时
// 退回 w.WaitClaimable。
func WaitClaimableFor(ctx context.Context, w Waits, p Principal, requestID string, deadline time.Time) error {
	if h, ok := w.(*waitHub); ok {
		return h.waitClaimable(ctx, p, requestID, time.Until(deadline))
	}
	return w.WaitClaimable(ctx, p, deadline)
}

func (h *waitHub) waitClaimable(ctx context.Context, p Principal, requestID string, d time.Duration) error {
	if p.Role != protocol.RoleAgent || p.Client == nil {
		return errForbidden()
	}
	if d <= 0 {
		return ErrWaitDeadline
	}
	end := h.c.Presence.BeginWait(p.ClientID())
	defer end()
	w := &waiter{clientID: p.ClientID(), watchIdempotency: requestID != "", ch: make(chan struct{}, 1)}
	return h.await(ctx, w, d, func(tx store.ReadTx) (bool, error) {
		cur, err := CurrentAgent(tx, p)
		if err != nil {
			return true, err
		}
		if requestID != "" {
			// 同一 (client, request_id) 的另一次尝试已经写下幂等记录（原请求与断线重发同时在等，AM-012）：
			// 立即返回，让调用方重试，由 Mutator 重放该记录。
			_, err := tx.Idempotency(p.IdemKey(), requestID)
			if err == nil {
				return true, nil
			}
			if !errors.Is(err, store.ErrNotFound) {
				return true, err
			}
		}
		acc, err := Accepting(tx)
		if err != nil || !acc {
			return true, err
		}
		items, err := OrderVisible(ctx, tx, h.c.Eligibility, cur, cur.Client, 1)
		return len(items) > 0, err
	})
}

// WaiterCount 返回 w 当前登记的等待者数量（SPEC §18.4；测试与诊断用）。w 不是本包的实现时返回 -1。
func WaiterCount(w Waits) int {
	if h, ok := w.(*waitHub); ok {
		return h.waiterCount()
	}
	return -1
}
