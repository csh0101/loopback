package notify

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
	"github.com/csh0101/loopback/server/internal/timers"
)

// Implementation-defined 常量（SPEC §12）。
const (
	// IntentIDPrefix 是通知意图编号的前缀：ntf_ + ULID。
	IntentIDPrefix = "ntf_"
	// MetaDigestFreq 是计算当前 next_digest_at 时使用的摘要频率（§12.3、AM-017：频率变更时重新计算下一期）。
	MetaDigestFreq = "notify_digest_freq"

	// 汇总种类，用在 collapse_key「summary:<种类>:<时刻>」（§12.2、AM-002 P00-06）。
	SummaryDND    = "dnd"    // 免打扰结束汇总（§12.3）
	SummaryDigest = "digest" // 合并摘要（§12.3）
	SummaryAway   = "away"   // 离开期间汇总（§12.4）

	// maxQueuedBatches 是推送队列的上限；溢出时丢弃最旧的批次，那些意图保持 pending，App 下次连上时汇总（§12.4）。
	maxQueuedBatches = 1024
)

// pushBatch 是一次提交里新出现的待推送意图（§18.10 after commit）。cursor 是该事务的 event_cursor，作为意图的 seq。
type pushBatch struct {
	cursor int64
	ids    []string
}

// errNothing 让没有任何改动的写事务回滚，避免空推进 event_cursor。
var errNothing = errors.New("notify: nothing to do")

// SetLogger 设置推送失败时使用的日志（§15）；nil 时用 slog.Default()。
func (p *Policy) SetLogger(l *slog.Logger) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.log = l
}

func (p *Policy) logger() *slog.Logger {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.log != nil {
		return p.log
	}
	return slog.Default()
}

func (p *Policy) currentPusher() Pusher {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pusher
}

// now 返回墙钟时间，截到毫秒（与存储精度一致，汇总与它覆盖的意图按时刻关联）。
func (p *Policy) now() time.Time { return stamp(p.core.Clock.Now()) }

func stamp(t time.Time) time.Time { return t.UTC().Truncate(time.Millisecond) }

func (p *Policy) location() *time.Location {
	if l := p.core.Clock.Location(); l != nil {
		return l
	}
	return time.Local
}

func (p *Policy) newID(now time.Time) (string, error) {
	id, err := ulid.New(ulid.Timestamp(now), p.core.Rand)
	if err != nil {
		return "", fmt.Errorf("notify: 生成意图编号失败: %w", err)
	}
	return IntentIDPrefix + id.String(), nil
}

// ---- 登记意图（§12.1、§18.10 前半） ----

func (p *Policy) intent(_ context.Context, tx store.WriteTx, in core.Intent) error {
	if in.CollapseKey == "" {
		return errors.New("notify: 意图缺少 collapse_key")
	}
	set, err := loadSettings(tx)
	if err != nil {
		return err
	}
	switch in.Category {
	case protocol.NotifyApproval, protocol.NotifySummary:
		// 没有开关：approval 总是通知，summary 跟随所汇总的类别（§12.2）。
	default:
		key := SettingKeyFor(in.Category)
		if key == "" {
			return fmt.Errorf("notify: 未知的通知类别 %q", in.Category)
		}
		if !set.boolean(key) {
			return nil
		}
	}
	now := p.now()
	state := store.IntentPending
	switch {
	case set.dnd().contains(now, p.location()):
		state = store.IntentHeldDND // approval 也不例外（§12.3）
	case in.Category == protocol.NotifyReview && set.boolean(protocol.SettingNotifyDigest):
		state = store.IntentHeldDigest
	}
	id, err := p.newID(now)
	if err != nil {
		return err
	}
	_, err = tx.InsertNotifyIntent(&store.NotifyIntent{ID: id, Category: in.Category, ItemSeq: in.ItemSeq,
		CollapseKey: in.CollapseKey, Title: in.Title, Body: in.Body, State: state, CreatedAt: now})
	return err
}

// ---- 提交后推送（§18.10 after commit、§6.6） ----

func (p *Policy) enqueue(c store.Commit) {
	if len(c.Changes.Notifies) == 0 {
		return
	}
	b := pushBatch{cursor: c.Cursor, ids: append([]string(nil), c.Changes.Notifies...)}
	p.qmu.Lock()
	if len(p.queue) >= maxQueuedBatches {
		p.queue = p.queue[1:]
	}
	p.queue = append(p.queue, b)
	p.qmu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Run 运行推送队列的消费方，直到 ctx 结束（SPEC §18.10 after commit：把新的 pending 意图推给最近的 UI 订阅，
// 另起写事务标记 pushed）。返回 ctx.Err()。没有运行 Run 时意图保持 pending，App 连上时由 OnUIConnect 汇总（§12.4）。
func (p *Policy) Run(ctx context.Context) error {
	for {
		p.drain(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.wake:
		}
	}
}

func (p *Policy) drain(ctx context.Context) {
	for ctx.Err() == nil {
		p.qmu.Lock()
		if len(p.queue) == 0 {
			p.queue = nil
			p.qmu.Unlock()
			return
		}
		b := p.queue[0]
		p.queue = p.queue[1:]
		p.qmu.Unlock()
		if err := p.deliver(ctx, b); err != nil && ctx.Err() == nil {
			p.logger().Warn("推送通知失败，意图保持 pending，App 下次连上时汇总", "err", err)
		}
	}
}

func (p *Policy) deliver(ctx context.Context, b pushBatch) error {
	p.deliverMu.Lock()
	defer p.deliverMu.Unlock()
	return p.deliverLocked(ctx, b)
}

// deliverLocked 推送 b 中仍为 pending 的意图。调用方持有 deliverMu，且不在写入通道内。
func (p *Policy) deliverLocked(ctx context.Context, b pushBatch) error {
	pu := p.currentPusher()
	if pu == nil {
		return nil
	}
	var due []*store.NotifyIntent
	var set settings
	research := map[string]bool{}
	if err := p.core.Store.Read(ctx, func(tx store.ReadTx) error {
		due = nil
		var err error
		if set, err = loadSettings(tx); err != nil {
			return err
		}
		for _, id := range b.ids {
			n, err := tx.NotifyIntent(id)
			if errors.Is(err, store.ErrNotFound) {
				continue // 已被保留期清理或清除全部数据删掉
			}
			if err != nil {
				return err
			}
			if n.State == store.IntentPending {
				due = append(due, n)
				research[n.ID], err = isResearchIntent(tx, n)
				if err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if len(due) == 0 {
		return nil
	}
	var sent []*store.NotifyIntent
	var held []*store.NotifyIntent
	var skippedResearchSummaries []*store.NotifyIntent
	window := set.dnd()
	loc := p.location()
	for i, n := range due {
		if window.contains(p.now(), loc) {
			held = due[i:]
			break
		}
		researchIntent := research[n.ID]
		if rp, ok := pu.(ResearchPusher); ok {
			if !rp.PushNotifyFor(toNotify(n), b.cursor, researchIntent) {
				if researchIntent && n.Category == protocol.NotifySummary {
					skippedResearchSummaries = append(skippedResearchSummaries, n)
				}
				break
			}
		} else {
			if researchIntent {
				if n.Category == protocol.NotifySummary {
					skippedResearchSummaries = append(skippedResearchSummaries, n)
				}
				continue
			}
			if !pu.PushNotify(toNotify(n), b.cursor) {
				break
			}
		}
		sent = append(sent, n)
	}
	if len(sent) > 0 {
		if err := p.mark(ctx, sent, store.IntentPushed, true); err != nil {
			return err
		}
	}
	if len(skippedResearchSummaries) > 0 {
		if err := p.uncoverResearchSummaries(ctx, skippedResearchSummaries); err != nil {
			return err
		}
	}
	if len(held) > 0 {
		return p.holdForDND(ctx, held)
	}
	return nil
}

// mark 另起写事务，把仍为 pending 的意图改为 to（§18.10 mark pushed）。pushed 时记录推送时刻。
func (p *Policy) mark(ctx context.Context, ns []*store.NotifyIntent, to store.IntentState, pushed bool) error {
	_, err := p.core.Write(ctx, func(tx store.WriteTx) error {
		var at time.Time
		if pushed {
			var err error
			if at, err = freeStamp(tx, p.now()); err != nil {
				return err
			}
		}
		changed := false
		for _, n := range ns {
			cur, err := tx.NotifyIntent(n.ID)
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if cur.State != store.IntentPending {
				continue // 期间已被 ack、汇总或重判
			}
			cur.State = to
			cur.PushedAt = nil
			if pushed {
				t := at
				if cur.Category == protocol.NotifySummary {
					// Coverage uses CreatedAt. Start the summary's ack timeout at delivery.
					t = p.now()
				}
				cur.PushedAt = &t
			}
			if err := tx.UpdateNotifyIntent(cur); err != nil {
				return err
			}
			changed = true
		}
		if !changed {
			return errNothing
		}
		return nil
	})
	if errors.Is(err, errNothing) {
		return nil
	}
	return err
}

// holdForDND 另起写事务，把仍为 pending 的意图改为 held_dnd。其中的汇总不扣住：标为 dropped，
// 它代为投递的意图改为 held_dnd，免打扰结束时一起重新汇总（与 rejudge 的处理一致）。
func (p *Policy) holdForDND(ctx context.Context, ns []*store.NotifyIntent) error {
	_, err := p.core.Write(ctx, func(tx store.WriteTx) error {
		var pushed []*store.NotifyIntent
		loaded, changed := false, false
		for _, n := range ns {
			cur, err := tx.NotifyIntent(n.ID)
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if cur.State != store.IntentPending {
				continue
			}
			changed = true
			if cur.Category != protocol.NotifySummary {
				if err := setState(tx, cur, store.IntentHeldDND, nil); err != nil {
					return err
				}
				continue
			}
			if !loaded {
				if pushed, err = tx.ListNotifyIntents(store.NotifyQuery{States: []store.IntentState{store.IntentPushed}}); err != nil {
					return err
				}
				loaded = true
			}
			for _, m := range pushed {
				if m.State == store.IntentPushed && coveredBy(m, cur) {
					if err := setState(tx, m, store.IntentHeldDND, nil); err != nil {
						return err
					}
				}
			}
			if err := setState(tx, cur, store.IntentDropped, nil); err != nil {
				return err
			}
		}
		if !changed {
			return errNothing
		}
		return nil
	})
	if errors.Is(err, errNothing) {
		return nil
	}
	return err
}

// toNotify 把意图转成推给 App 的通知（§6.4 Notify）。
func toNotify(n *store.NotifyIntent) protocol.Notify {
	out := protocol.Notify{ID: n.ID, Category: n.Category, Title: n.Title, Body: n.Body}
	if n.ItemSeq != nil {
		id := protocol.FormatItemID(*n.ItemSeq)
		out.ItemID = &id
	}
	return out
}

// ---- ack（§6.5.4、§12.4） ----

// AckWithResearch 在未声明 research 的连接上把研究意图的 ack 作为 no-op（AM-041）。
func (p *Policy) AckWithResearch(ctx context.Context, tx store.WriteTx, ids []string, includeResearch bool) error {
	return p.ack(ctx, tx, ids, includeResearch)
}

func (p *Policy) ack(_ context.Context, tx store.WriteTx, ids []string, includeResearch bool) error {
	seen := map[string]bool{}
	var pushed []*store.NotifyIntent
	loaded := false
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		n, err := tx.NotifyIntent(id)
		if errors.Is(err, store.ErrNotFound) {
			continue // 未知或已清理的编号忽略：ack 可以重复调用
		}
		if err != nil {
			return err
		}
		if !includeResearch {
			research, err := isResearchIntent(tx, n)
			if err != nil {
				return err
			}
			if research {
				continue
			}
		}
		switch n.State {
		case store.IntentAcked, store.IntentDropped, store.IntentHeldDND, store.IntentHeldDigest:
			continue // 被扣住的意图从没送到 App，不能被确认
		}
		n.State = store.IntentAcked
		if err := tx.UpdateNotifyIntent(n); err != nil {
			return err
		}
		if n.Category != protocol.NotifySummary {
			continue
		}
		// 确认汇总即确认它覆盖的意图。
		if !loaded {
			if pushed, err = tx.ListNotifyIntents(store.NotifyQuery{States: []store.IntentState{store.IntentPushed}}); err != nil {
				return err
			}
			loaded = true
		}
		for _, m := range pushed {
			if m.State != store.IntentPushed || !coveredBy(m, n) {
				continue
			}
			m.State = store.IntentAcked
			if err := tx.UpdateNotifyIntent(m); err != nil {
				return err
			}
		}
	}
	return nil
}

// isResearchIntent 判断通知是否属于研究事项或 src_folo（AM-041）。
func isResearchIntent(tx store.ReadTx, n *store.NotifyIntent) (bool, error) {
	if strings.Contains(n.CollapseKey, ":research:") || strings.HasPrefix(n.CollapseKey, "source:"+protocol.SourceIDFolo+":") {
		return true, nil
	}
	if n.ItemSeq == nil {
		return false, nil
	}
	item, err := tx.Item(*n.ItemSeq)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return core.IsResearchItem(item), nil
}

// uncoverResearchSummaries 撤销“由未投递的研究汇总代为投递”的 pushed 标记，等待下次合格连接。
func (p *Policy) uncoverResearchSummaries(ctx context.Context, summaries []*store.NotifyIntent) error {
	_, err := p.core.Write(ctx, func(tx store.WriteTx) error {
		pushed, err := tx.ListNotifyIntents(store.NotifyQuery{States: []store.IntentState{store.IntentPushed}})
		if err != nil {
			return err
		}
		changed := false
		for _, summary := range summaries {
			for _, n := range pushed {
				if n.State == store.IntentPushed && coveredBy(n, summary) {
					if err := setState(tx, n, store.IntentPending, nil); err != nil {
						return err
					}
					changed = true
				}
			}
		}
		if !changed {
			return errNothing
		}
		return nil
	})
	if errors.Is(err, errNothing) {
		return nil
	}
	return err
}

// coveredBy 报告意图 m 是否由汇总 s 代为投递：汇总覆盖的意图记为 pushed，推送时刻等于汇总的创建时刻。
// 每个汇总与每次单独推送的时刻都由 freeStamp 挑选，互不相同。
func coveredBy(m, s *store.NotifyIntent) bool {
	return m.Category != protocol.NotifySummary && m.PushedAt != nil && m.PushedAt.Equal(s.CreatedAt)
}

// ---- App 连上后的汇总（§12.4） ----

// ActivateUI publishes a ready subscription under the delivery lock. A subscription
// superseded while taking its snapshot returns false and skips reconciliation.
func (p *Policy) ActivateUI(ctx context.Context, activate func() bool) error {
	p.deliverMu.Lock()
	defer p.deliverMu.Unlock()
	if activate != nil && !activate() {
		return nil
	}
	var ids []string
	c, err := p.core.Write(ctx, func(tx store.WriteTx) error {
		var changed bool
		var err error
		ids, changed, err = p.rejudge(tx, p.now())
		if err != nil {
			return err
		}
		if !changed {
			return errNothing
		}
		return nil
	})
	cursor := c.Cursor
	if errors.Is(err, errNothing) {
		if len(ids) == 0 {
			return nil
		}
		if err = p.core.Store.Read(ctx, func(tx store.ReadTx) error { cursor = tx.Cursor(); return nil }); err != nil {
			return err
		}
	}
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	return p.deliverLocked(ctx, pushBatch{cursor: cursor, ids: ids})
}

// rejudge 按 §12.4 重新判断离开期间未送达（pending）与推送后 60 秒未确认（pushed）的意图：
// 仍然相关的超过 1 条时投一条「离开期间：N 件事项需要你」，只有 1 条时原样投递，其余标为 dropped。
// 过期或未送达的汇总不重放，标为 dropped，它覆盖的意图一起重新判断。免打扰期间改为 held_dnd，结束时汇总。
// 返回需要立即推送的意图编号。
func (p *Policy) rejudge(tx store.WriteTx, now time.Time) (push []string, changed bool, err error) {
	set, err := loadSettings(tx)
	if err != nil {
		return nil, false, err
	}
	pending, err := tx.ListNotifyIntents(store.NotifyQuery{States: []store.IntentState{store.IntentPending}})
	if err != nil {
		return nil, false, err
	}
	pushed, err := tx.ListNotifyIntents(store.NotifyQuery{States: []store.IntentState{store.IntentPushed}})
	if err != nil {
		return nil, false, err
	}
	var cand []*store.NotifyIntent
	in := map[string]bool{}
	add := func(n *store.NotifyIntent) {
		if !in[n.ID] {
			in[n.ID] = true
			cand = append(cand, n)
		}
	}
	for _, n := range pending {
		add(n)
	}
	stale := now.Add(-AckTimeout)
	isStale := func(n *store.NotifyIntent) bool { return n.PushedAt == nil || !n.PushedAt.After(stale) }
	// 还在等确认的汇总（推送不到 60 秒）代为投递的意图不重判，即使汇总创建得更早。
	var live []*store.NotifyIntent
	for _, n := range pushed {
		if n.Category == protocol.NotifySummary && !isStale(n) {
			live = append(live, n)
		}
	}
	for _, n := range pushed {
		if !isStale(n) || slices.ContainsFunc(live, func(s *store.NotifyIntent) bool { return coveredBy(n, s) }) {
			continue
		}
		add(n)
	}
	if len(cand) == 0 {
		return nil, false, nil
	}
	var items []*store.NotifyIntent
	dropped := false
	for i := 0; i < len(cand); i++ {
		n := cand[i]
		if n.Category != protocol.NotifySummary {
			items = append(items, n)
			continue
		}
		dropped = true
		for _, m := range pushed {
			if coveredBy(m, n) && !in[m.ID] {
				in[m.ID] = true
				items = append(items, m)
			}
		}
		if err := setState(tx, n, store.IntentDropped, nil); err != nil {
			return nil, false, err
		}
	}
	if set.dnd().contains(now, p.location()) {
		for _, n := range items {
			if err := setState(tx, n, store.IntentHeldDND, nil); err != nil {
				return nil, false, err
			}
		}
		return nil, true, nil
	}
	rel, err := p.settle(tx, items, newJudge(tx))
	if len(rel) < len(items) {
		dropped = true
	}
	if err != nil {
		return nil, true, err
	}
	ordinary, researchIntents, err := splitResearchIntents(tx, rel)
	if err != nil {
		return nil, true, err
	}
	ids, changed, err := p.routeAwayGroups(tx, ordinary, researchIntents, now)
	return ids, dropped || changed, err
}

func sameSummaryTarget(pu Pusher) bool {
	st, ok := pu.(SummaryTargeter)
	return ok && st.SameTarget()
}

// routeAwayGroups 分别路由普通与研究意图；同一目标连接只生成一条汇总（AM-041）。
func (p *Policy) routeAwayGroups(tx store.WriteTx, ordinary, research []*store.NotifyIntent, now time.Time) ([]string, bool, error) {
	var ids []string
	changed := false
	if len(ordinary) > 0 && len(research) > 0 && sameSummaryTarget(p.currentPusher()) {
		combined := append(slices.Clone(ordinary), research...)
		s, err := p.summarize(tx, SummaryAway, now, combined, func(n int) string { return fmt.Sprintf("离开期间：%d 件事项需要你", n) }, true)
		if err != nil {
			return nil, false, err
		}
		return []string{s.ID}, true, nil
	}
	for _, group := range []struct {
		items    []*store.NotifyIntent
		research bool
	}{{ordinary, false}, {research, true}} {
		if len(group.items) == 0 {
			continue
		}
		if len(group.items) == 1 {
			if group.items[0].State != store.IntentPending {
				changed = true
			}
			if err := setState(tx, group.items[0], store.IntentPending, nil); err != nil {
				return nil, false, err
			}
			ids = append(ids, group.items[0].ID)
			continue
		}
		s, err := p.summarize(tx, SummaryAway, now, group.items, func(n int) string { return fmt.Sprintf("离开期间：%d 件事项需要你", n) }, group.research)
		if err != nil {
			return nil, false, err
		}
		ids = append(ids, s.ID)
		changed = true
	}
	return ids, changed, nil
}

func splitResearchIntents(tx store.ReadTx, ns []*store.NotifyIntent) (ordinary, research []*store.NotifyIntent, err error) {
	for _, n := range ns {
		is, err := isResearchIntent(tx, n)
		if err != nil {
			return nil, nil, err
		}
		if is {
			research = append(research, n)
		} else {
			ordinary = append(ordinary, n)
		}
	}
	return ordinary, research, nil
}

// ---- 计时器入口（§12.3、§18.7） ----

func (p *Policy) tick(_ context.Context, tx store.WriteTx, now time.Time) error {
	now = stamp(now)
	set, err := loadSettings(tx)
	if err != nil {
		return err
	}
	loc := p.location()
	inDND := set.dnd().contains(now, loc)
	if err := p.tickDigest(tx, set, now, loc, inDND); err != nil {
		return err
	}
	if inDND {
		return nil
	}
	return p.endDND(tx, now)
}

// tickDigest 处理合并摘要（§12.3）：到期判断与推进用持久化的 next_digest_at（timers.DigestSchedule，AM-013）；
// 需要补做（repair）时只推进不投递；频率变更时按新频率重新计算下一期（AM-017）。
// 到点时如果正处于免打扰，或刚结束的免打扰还没汇总，摘要并入免打扰汇总（§12.3 最后一条）。
// 摘要关闭后，仍被合并的验收意图立即作为一条摘要投递，不再等下一期（Implementation-defined）。
func (p *Policy) tickDigest(tx store.WriteTx, set settings, now time.Time, loc *time.Location, inDND bool) error {
	freq := set.digestFreq()
	sched := timers.DigestSchedule(loc, freq)
	stored, ok, err := tx.Meta(MetaDigestFreq)
	if err != nil {
		return err
	}
	if !ok || stored != freq {
		if err := tx.SetMeta(MetaDigestFreq, freq); err != nil {
			return err
		}
		if ok {
			if err := sched.Advance(tx, now); err != nil {
				return err
			}
		}
	}
	due, repair, err := sched.Due(tx, now)
	if err != nil {
		return err
	}
	slot := now
	if due {
		if next, ok, err := sched.NextAt(tx); err != nil {
			return err
		} else if ok {
			slot = next
		}
	}
	if !due && !repair {
		// 下次时间比“下一期之后的一期”还晚：系统时间曾被拨到未来又改回，按当前时间重新计算，
		// 否则摘要会一直停到墙钟追上为止（§16 F16、AM-017 补做）。小幅回拨不在此列，同一期不会重复。
		if next, ok, err := sched.NextAt(tx); err != nil {
			return err
		} else if ok && next.After(sched.Next(sched.Next(now))) {
			repair = true
		}
	}
	if due || repair {
		if err := sched.Advance(tx, now); err != nil {
			return err
		}
	}
	if !set.boolean(protocol.SettingNotifyDigest) {
		due, slot = true, now
	}
	if !due {
		return nil
	}
	held, err := tx.ListNotifyIntents(store.NotifyQuery{States: []store.IntentState{store.IntentHeldDigest}})
	if err != nil || len(held) == 0 {
		return err
	}
	merge := inDND || set.dnd().contains(slot, loc)
	if !merge {
		dnd, err := tx.ListNotifyIntents(store.NotifyQuery{States: []store.IntentState{store.IntentHeldDND}, Limit: 1})
		if err != nil {
			return err
		}
		merge = len(dnd) > 0
	}
	if merge {
		for _, n := range held {
			if err := setState(tx, n, store.IntentHeldDND, nil); err != nil {
				return err
			}
		}
		return nil
	}
	return p.emitDigest(tx, held, slot, now)
}

// emitDigest 投递一条「N 件成果等待验收」，正文列出最多 3 个标题（§12.3）。collapse_key 用这一期的时刻，
// 同一期不会发两次（插入被忽略时意图保持 held_digest，等下一期）。
func (p *Policy) emitDigest(tx store.WriteTx, held []*store.NotifyIntent, slot, now time.Time) error {
	rel, err := p.settle(tx, held, newJudge(tx))
	if err != nil || len(rel) == 0 {
		return err
	}
	ordinary, research, err := splitResearchIntents(tx, rel)
	if err != nil {
		return err
	}
	if len(ordinary) > 0 && len(research) > 0 && sameSummaryTarget(p.currentPusher()) {
		return p.emitDigestGroup(tx, append(slices.Clone(ordinary), research...), slot, now, true)
	}
	for _, group := range []struct {
		items    []*store.NotifyIntent
		research bool
	}{{ordinary, false}, {research, true}} {
		if len(group.items) == 0 {
			continue
		}
		if err := p.emitDigestGroup(tx, group.items, slot, now, group.research); err != nil {
			return err
		}
	}
	return nil
}

func (p *Policy) emitDigestGroup(tx store.WriteTx, rel []*store.NotifyIntent, slot, now time.Time, research bool) error {
	items, err := distinctItems(tx, rel)
	if err != nil {
		return err
	}
	at, err := freeStamp(tx, now)
	if err != nil {
		return err
	}
	s := &store.NotifyIntent{Category: protocol.NotifySummary,
		CollapseKey: summaryKeyFor(SummaryDigest, slot, research), Title: fmt.Sprintf("%d 件成果等待验收", len(items)),
		Body: titleList(items), State: store.IntentPending, CreatedAt: at}
	if len(items) == 1 {
		s.ItemSeq = &items[0].Seq
	}
	if s.ID, err = p.newID(at); err != nil {
		return err
	}
	ok, err := tx.InsertNotifyIntent(s)
	if err != nil || !ok {
		return err
	}
	return cover(tx, rel, s)
}

// endDND 在免打扰结束后汇总期间扣住的意图（§12.3）：统计仍需处理的事项数 N，N > 0 时投递一条
// 「免打扰期间：N 件事项需要你」，并把这些意图标为已投递（由汇总代为投递）；其余标为 dropped。
func (p *Policy) endDND(tx store.WriteTx, now time.Time) error {
	held, err := tx.ListNotifyIntents(store.NotifyQuery{States: []store.IntentState{store.IntentHeldDND}})
	if err != nil || len(held) == 0 {
		return err
	}
	if err := tx.SetMeta(store.MetaDNDLastEndedAt, protocol.NewTime(now).String()); err != nil {
		return err
	}
	rel, err := p.settle(tx, held, newJudge(tx))
	if err != nil || len(rel) == 0 {
		return err
	}
	ordinary, research, err := splitResearchIntents(tx, rel)
	if err != nil {
		return err
	}
	if len(ordinary) > 0 && len(research) > 0 && sameSummaryTarget(p.currentPusher()) {
		_, err := p.summarize(tx, SummaryDND, now, append(slices.Clone(ordinary), research...), func(n int) string {
			return fmt.Sprintf("免打扰期间：%d 件事项需要你", n)
		}, true)
		return err
	}
	for _, group := range []struct {
		items    []*store.NotifyIntent
		research bool
	}{{ordinary, false}, {research, true}} {
		if len(group.items) == 0 {
			continue
		}
		if _, err := p.summarize(tx, SummaryDND, now, group.items, func(n int) string {
			return fmt.Sprintf("免打扰期间：%d 件事项需要你", n)
		}, group.research); err != nil {
			return err
		}
	}
	return nil
}

// ---- 汇总工具 ----

// settle 把不再相关的意图标为 dropped，返回仍然相关的意图（保持原顺序）。
func (p *Policy) settle(tx store.WriteTx, ns []*store.NotifyIntent, j *judge) ([]*store.NotifyIntent, error) {
	var rel []*store.NotifyIntent
	for _, n := range ns {
		ok, err := j.relevant(n)
		if err != nil {
			return nil, err
		}
		if ok {
			rel = append(rel, n)
			continue
		}
		if err := setState(tx, n, store.IntentDropped, nil); err != nil {
			return nil, err
		}
	}
	return rel, nil
}

// summarize 插入一条 summary 意图（collapse_key「summary:<种类>:<时刻>」），并把 rel 标为由它代为投递。
func (p *Policy) summarize(tx store.WriteTx, kind string, now time.Time, rel []*store.NotifyIntent,
	title func(n int) string, research bool) (*store.NotifyIntent, error) {
	items, err := distinctItems(tx, rel)
	if err != nil {
		return nil, err
	}
	at, err := freeStamp(tx, now)
	if err != nil {
		return nil, err
	}
	n := len(items) // 按事项计数；没有对应事项的意图各算一件
	for _, m := range rel {
		if m.ItemSeq == nil {
			n++
		}
	}
	s := &store.NotifyIntent{Category: protocol.NotifySummary, Title: title(n), Body: titleList(items),
		State: store.IntentPending, CreatedAt: at}
	if len(items) == 1 {
		s.ItemSeq = &items[0].Seq
	}
	if s.ID, err = p.newID(at); err != nil {
		return nil, err
	}
	for i := 0; ; i++ {
		s.CollapseKey = summaryKeyFor(kind, at.Add(time.Duration(i)*time.Millisecond), research)
		ok, err := tx.InsertNotifyIntent(s)
		if err != nil {
			return nil, err
		}
		if ok {
			return s, cover(tx, rel, s)
		}
	}
}

func summaryKey(kind string, at time.Time) string {
	return summaryKeyFor(kind, at, false)
}

func summaryKeyFor(kind string, at time.Time, research bool) string {
	if research {
		return "summary:" + kind + ":research:" + protocol.NewTime(at).String()
	}
	return "summary:" + kind + ":" + protocol.NewTime(at).String()
}

// cover 把 rel 标为 pushed，推送时刻等于汇总 s 的创建时刻：确认 s 时一并确认（ack），s 没送达或超时未确认时
// 在 App 下次连上时重新判断（§12.4）。
func cover(tx store.WriteTx, rel []*store.NotifyIntent, s *store.NotifyIntent) error {
	at := s.CreatedAt
	for _, n := range rel {
		if err := setState(tx, n, store.IntentPushed, &at); err != nil {
			return err
		}
	}
	return nil
}

func setState(tx store.WriteTx, n *store.NotifyIntent, st store.IntentState, pushedAt *time.Time) error {
	if n.State == st && (pushedAt == nil) == (n.PushedAt == nil) && (pushedAt == nil || pushedAt.Equal(*n.PushedAt)) {
		return nil
	}
	n.State = st
	n.PushedAt = nil
	if pushedAt != nil {
		t := *pushedAt
		n.PushedAt = &t
	}
	return tx.UpdateNotifyIntent(n)
}

// freeStamp 返回不早于 now、且与现存汇总的创建时刻和已推送意图的推送时刻都不相同的毫秒时刻，
// 保证“汇总覆盖哪些意图”可以按时刻唯一判断（见 coveredBy）。
func freeStamp(tx store.ReadTx, now time.Time) (time.Time, error) {
	live, err := tx.ListNotifyIntents(store.NotifyQuery{})
	if err != nil {
		return time.Time{}, err
	}
	used := map[int64]bool{}
	for _, n := range live {
		if n.State == store.IntentPushed && n.PushedAt != nil {
			used[n.PushedAt.UnixMilli()] = true
		}
		if n.Category == protocol.NotifySummary {
			used[n.CreatedAt.UnixMilli()] = true
		}
	}
	at := stamp(now)
	for used[at.UnixMilli()] {
		at = at.Add(time.Millisecond)
	}
	return at, nil
}

// distinctItems 返回意图对应的事项（去重，按意图登记时刻、再按事项序号），找不到的跳过。
func distinctItems(tx store.ReadTx, ns []*store.NotifyIntent) ([]*store.Item, error) {
	ns = slices.Clone(ns)
	slices.SortStableFunc(ns, func(a, b *store.NotifyIntent) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(seqOf(a), seqOf(b))
	})
	seen := map[int64]bool{}
	var out []*store.Item
	for _, n := range ns {
		if n.ItemSeq == nil || seen[*n.ItemSeq] {
			continue
		}
		seen[*n.ItemSeq] = true
		it, err := tx.Item(*n.ItemSeq)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, nil
}

func seqOf(n *store.NotifyIntent) int64 {
	if n.ItemSeq == nil {
		return 0
	}
	return *n.ItemSeq
}

// titleList 列出最多 DigestMaxTitles 个标题，用「、」分隔，超出加「等」（§12.3）。
func titleList(items []*store.Item) string {
	var titles []string
	for i, it := range items {
		if i == DigestMaxTitles {
			break
		}
		titles = append(titles, it.Title)
	}
	s := strings.Join(titles, "、")
	if len(items) > DigestMaxTitles {
		s += "等"
	}
	return s
}

// judge 判断意图对应的事项是否仍需处理（§12.3「仍在需要你里」、§12.4「仍然相关」），同一事务内缓存事项。
type judge struct {
	tx    store.ReadTx
	items map[int64]*store.Item
}

func newJudge(tx store.ReadTx) *judge { return &judge{tx: tx, items: map[int64]*store.Item{}} }

func (j *judge) relevant(n *store.NotifyIntent) (bool, error) {
	if n.ItemSeq == nil {
		return n.Category != protocol.NotifySummary, nil
	}
	it, ok := j.items[*n.ItemSeq]
	if !ok {
		var err error
		it, err = j.tx.Item(*n.ItemSeq)
		if errors.Is(err, store.ErrNotFound) {
			it, err = nil, nil
		}
		if err != nil {
			return false, err
		}
		j.items[*n.ItemSeq] = it
	}
	if it == nil {
		return false, nil
	}
	return StillNeeded(n.Category, it.State), nil
}

// StillNeeded 报告某类意图在事项处于 state 时是否仍需用户处理（SPEC §12.3、§12.4）：
// 验收与 24 小时提醒要求仍在 awaiting_review；补充信息要求仍在 waiting_input；接入请求要求提醒仍未解决；
// 失败阻塞与搁置到点要求事项还没闭环、也没有再次搁置（「需要你」「待领取」「进行中」）；其他类别要求仍在「需要你」。
func StillNeeded(category protocol.NotifyCategory, state protocol.State) bool {
	switch category {
	case protocol.NotifyReview, protocol.NotifyRemind24:
		return state == protocol.StateAwaitingReview
	case protocol.NotifyInput:
		return state == protocol.StateWaitingInput
	case protocol.NotifyApproval:
		return state == protocol.StateAlertOpen
	case protocol.NotifyBlocked, protocol.NotifySnoozeDue:
		switch protocol.GroupOf(state) {
		case protocol.GroupNeed, protocol.GroupPending, protocol.GroupRunning:
			return true
		}
		return false
	default:
		return protocol.GroupOf(state) == protocol.GroupNeed
	}
}
