package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/notify"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// subscribe（SPEC §6.6、§6.7、AM-002 P00-03、AM-006 P06-4）：服务先回 {ok:true,result:{}}，再推快照事件
// （snapshot.begin → snapshot.items* → snapshot.meta → snapshot.end，seq 都等于 rev），之后推 seq > rev 的增量。
// 增量由提交回调（core.CommitListener）在写入通道内按 cursor 顺序生成：回调内用独立读连接读出提交后的状态，
// 同一事务的所有增量共享该事务的 cursor 作为 seq。快照读取期间到达的增量先缓冲在订阅里，snapshot.end 之后
// 只放行 seq > rev 的部分。断线后 App 重新 subscribe，取得新的快照与 rev（“从 rev 续订”）。

func init() { RegisterStream(Default, protocol.MethodSubscribe, handleSubscribe) }

// RegisterSubscribe 把 subscribe 登记到 r（SPEC §6.6）。生产登记表在 init() 里登记；测试用的新登记表需要自行调用。
func RegisterSubscribe(r *Registry) { RegisterStream(r, protocol.MethodSubscribe, handleSubscribe) }

// ErrSubscriptionReset 表示服务主动结束了订阅（例如清除全部数据之后），App 应重新订阅取得新快照（SPEC §6.6）。
var ErrSubscriptionReset = errors.New("rpc: subscription reset")

// openItemStates 是快照里“未闭环”的状态（SPEC §6.6 第 2 步）：除 done 与 resolved 之外的全部状态。
var openItemStates = func() []protocol.State {
	var out []protocol.State
	for _, s := range protocol.AllStates {
		if s != protocol.StateDone && s != protocol.StateResolved {
			out = append(out, s)
		}
	}
	return out
}()

// NotifyPusher 返回 c 的订阅中心，供 notify.Policy.SetPusher 使用（SPEC §6.6：notify 只推给最近建立的 UI 订阅）。
func NotifyPusher(c *core.Core) notify.Pusher { return hubFor(c) }

var (
	hubsMu sync.Mutex
	hubs   = map[*core.Core]*hub{}
)

// hubFor 返回 c 的订阅中心；第一次调用时创建并注册为提交监听者。
func hubFor(c *core.Core) *hub {
	hubsMu.Lock()
	defer hubsMu.Unlock()
	if h := hubs[c]; h != nil {
		return h
	}
	h := &hub{c: c, subs: map[*subscription]struct{}{}}
	hubs[c] = h
	c.AddCommitListener(h)
	return h
}

// hub 是一个 Core 的订阅中心：把每次提交转换成增量事件，分发给全部订阅（SPEC §6.6）。
type hub struct {
	c *core.Core

	mu      sync.Mutex
	subs    map[*subscription]struct{}
	latest  *subscription
	counter uint64

	// 以下字段只在 OnCommit 内访问（写入通道串行调用），procMu 只作防御。
	procMu              sync.Mutex
	invalidate          atomic.Bool
	cacheValid          bool
	clientCache         map[string]string
	clientCacheFiltered map[string]string
	countsCache         protocol.Counts
	researchPresent     atomic.Bool
}

func (h *hub) add(ctx context.Context, s *subscription) error {
	h.procMu.Lock()
	defer h.procMu.Unlock()
	h.mu.Lock()
	first := len(h.subs) == 0
	h.mu.Unlock()
	// Seed membership before the first snapshot so that the very next commit
	// can evict an inactive client that was visible in that snapshot.
	if first {
		ids := map[string]string{}
		if err := h.c.Store.Read(ctx, func(tx store.ReadTx) error {
			clients, err := visibleClients(tx)
			if err != nil {
				return err
			}
			for _, cl := range clients {
				ids[cl.ID] = ""
			}
			return nil
		}); err != nil {
			return err
		}
		h.clientCache = ids
	}
	h.mu.Lock()
	h.counter++
	s.order = h.counter
	h.subs[s] = struct{}{}
	h.mu.Unlock()
	// 新订阅的快照可能读到与缓存不同的在线状态：下一次提交时全量重发客户端视图。
	h.invalidate.Store(true)
	return nil
}

func (h *hub) remove(s *subscription) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs, s)
	if h.latest == s {
		h.latest = nil
		for o := range h.subs {
			if o.isLive() && (h.latest == nil || o.order > h.latest.order) {
				h.latest = o
			}
		}
	}
}

func (h *hub) setLatest(s *subscription) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[s]; ok && (h.latest == nil || s.order > h.latest.order) {
		h.latest = s
	}
}

func (h *hub) snapshotSubs() []*subscription {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*subscription, 0, len(h.subs))
	for s := range h.subs {
		out = append(out, s)
	}
	return out
}

// resetAll 结束全部订阅（SPEC §13.4 清除全部数据之后），App 重连后重新获取快照。
func (h *hub) resetAll() {
	for _, s := range h.snapshotSubs() {
		s.fail(ErrSubscriptionReset)
	}
}

// SameTarget 报告普通意图与研究意图当前是否指向同一个 UI 订阅（AM-041）。
func (h *hub) SameTarget() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.latest == nil || !h.latest.isLive() {
		return false
	}
	var research *subscription
	for candidate := range h.subs {
		if candidate.isLive() && candidate.research && (research == nil || candidate.order > research.order) {
			research = candidate
		}
	}
	return research == h.latest
}

// 事件 seq 取 max(seq, 该订阅已发出的最大 seq, rev+1)：客户端会丢弃 seq ≤ rev 的事件（AM-002），
// 离开期间登记的通知在重连后补推时不能因此丢失。
func (h *hub) PushNotify(n protocol.Notify, seq int64) bool {
	return h.PushNotifyFor(n, seq, false)
}

// PushNotifyFor 按研究意图选择最近建立且声明 research 的订阅；普通意图仍走最新订阅。
func (h *hub) PushNotifyFor(n protocol.Notify, seq int64, research bool) bool {
	h.mu.Lock()
	s := h.latest
	if research {
		s = nil
		for candidate := range h.subs {
			if candidate.isLive() && candidate.research && (s == nil || candidate.order > s.order) {
				s = candidate
			}
		}
	}
	h.mu.Unlock()
	if s == nil {
		return false
	}
	return s.pushNotify(n, seq)
}

// OnCommit 实现 core.CommitListener（SPEC §6.6 第 5 步、§6.7）：在写入通道内同步执行，读出提交后的状态并生成增量。
// 没有订阅时立即返回。
func (h *hub) OnCommit(c store.Commit) {
	h.procMu.Lock()
	defer h.procMu.Unlock()
	subs := h.snapshotSubs()
	if len(subs) == 0 {
		h.cacheValid = false
		return
	}
	if h.invalidate.Swap(false) {
		h.cacheValid = false
	}
	if len(c.Changes.ResearchItems) > 0 || c.Changes.ResearchCandidates {
		h.researchPresent.Store(true)
	}
	var evs, filtered []protocol.Event
	err := h.c.Store.Read(context.Background(), func(tx store.ReadTx) error {
		var err error
		evs, err = h.buildDeltasForTx(context.Background(), tx, c, true)
		if err != nil {
			return err
		}
		filtered = evs
		if h.researchPresent.Load() {
			for _, s := range subs {
				if !s.research {
					filtered, err = h.buildDeltasForTx(context.Background(), tx, c, false)
					if err != nil {
						return err
					}
					break
				}
			}
		}
		return nil
	})
	if err != nil {
		// 读不出增量时无法保证衔接：断开全部订阅，让 App 重新取快照（§6.6）。
		h.cacheValid = false
		for _, s := range subs {
			s.fail(err)
		}
		return
	}
	if len(evs) == 0 {
		return
	}
	for _, s := range subs {
		if s.research {
			s.deliver(evs)
		} else {
			s.deliver(filtered)
		}
	}
}

// buildDeltas 按 SPEC §6.6 的增量事件表把一次提交的变更集转换为事件，seq 都等于 c.Cursor。
func (h *hub) buildDeltas(ctx context.Context, c store.Commit) ([]protocol.Event, error) {
	return h.buildDeltasFiltered(ctx, c, true)
}

func (h *hub) buildDeltasFiltered(ctx context.Context, c store.Commit, includeResearch bool) ([]protocol.Event, error) {
	var evs []protocol.Event
	err := h.c.Store.Read(ctx, func(tx store.ReadTx) error {
		var err error
		evs, err = h.buildDeltasForTx(ctx, tx, c, includeResearch)
		return err
	})
	return evs, err
}

func (h *hub) buildDeltasForTx(ctx context.Context, tx store.ReadTx, c store.Commit, includeResearch bool) ([]protocol.Event, error) {
	ch := c.Changes
	seq := c.Cursor
	var evs []protocol.Event
	add := func(name protocol.EventName, data any) error {
		ev, err := protocol.NewEvent(name, seq, data)
		if err != nil {
			return err
		}
		evs = append(evs, ev)
		return nil
	}
	itemsChanged := len(ch.Items) > 0 || len(ch.RemovedItems) > 0
	clientsChanged := len(ch.Clients) > 0 || len(ch.RemovedClients) > 0
	// 待领取行的 eligibility_label 取决于暂停状态、路由、已批准的智能体与来源（§5.8），这些变化时重发全部待领取事项。
	labelsAffected := ch.Service || ch.Settings || ch.Routes || clientsChanged || len(ch.Sources) > 0
	removed := sortedSeqs(ch.RemovedItems)
	for _, s := range removed {
		if !includeResearch && ch.ResearchItems[s] {
			continue
		}
		if err := add(protocol.EventItemRemoved, protocol.ItemRemovedData{ItemID: protocol.FormatItemID(s)}); err != nil {
			return nil, err
		}
	}
	upserts := map[int64]bool{}
	for s := range ch.Items {
		if !ch.RemovedItems[s] {
			upserts[s] = true
		}
	}
	if labelsAffected {
		pending, err := tx.ListItems(store.ItemQuery{States: []protocol.State{protocol.StatePending}})
		if err != nil {
			return nil, err
		}
		for _, it := range pending {
			upserts[it.Seq] = true
		}
	}
	// 客户端的显示名、是否已移除会出现在事项的 assignee、holder、executor 里（§6.4 ClientRef）。
	for _, id := range sortedKeys(ch.Clients, ch.RemovedClients) {
		for _, q := range []store.ItemQuery{{HolderClientID: id}, {AssigneeID: id}, {ExecutorID: id}} {
			its, err := tx.ListItems(q)
			if err != nil {
				return nil, err
			}
			for _, it := range its {
				upserts[it.Seq] = true
			}
		}
	}
	for _, s := range sortedSeqs(upserts) {
		item, err := tx.Item(s)
		if errors.Is(err, store.ErrNotFound) {
			if err := add(protocol.EventItemRemoved, protocol.ItemRemovedData{ItemID: protocol.FormatItemID(s)}); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		if !includeResearch && core.IsResearchItem(item) {
			continue
		}
		v, err := h.c.Views.ItemView(ctx, tx, item, false)
		if err != nil {
			return nil, err
		}
		if err := add(protocol.EventItemUpserted, protocol.ItemUpsertedData{Item: v}); err != nil {
			return nil, err
		}
	}
	if itemsChanged || !h.cacheValid {
		counts, err := tx.CountGroups()
		if err != nil {
			return nil, err
		}
		if !includeResearch {
			if counts, err = filteredCounts(tx); err != nil {
				return nil, err
			}
		}
		if !h.cacheValid || counts != h.countsCache || !includeResearch {
			if err := add(protocol.EventCountsChanged, protocol.CountsChangedData{Counts: counts}); err != nil {
				return nil, err
			}
		}
		h.countsCache = counts
	}
	// ClientView 的 held_count、tracked_open_count 随事项变化（§6.4），online 随在线状态变化：
	// 有事项或客户端变化时重算全部客户端，只发出与上次不同的视图。
	if itemsChanged || clientsChanged || !h.cacheValid {
		if err := h.clientDeltas(ctx, tx, ch, includeResearch, add); err != nil {
			return nil, err
		}
	}
	for _, id := range sortedKeys(ch.Sources) {
		if !includeResearch && id == protocol.SourceIDFolo {
			continue
		}
		src, err := tx.Source(id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		v, err := h.c.Views.SourceView(ctx, tx, src)
		if err != nil {
			return nil, err
		}
		if err := add(protocol.EventSourceUpserted, protocol.SourceUpsertedData{Source: v}); err != nil {
			return nil, err
		}
	}
	if ch.Routes {
		routes, err := tx.Routes()
		if err != nil {
			return nil, err
		}
		if err := add(protocol.EventRoutesChanged, protocol.RoutesChangedData{Routes: protocol.List[protocol.Route](routes)}); err != nil {
			return nil, err
		}
	}
	if ch.Settings {
		settings, err := core.EffectiveSettings(tx)
		if err != nil {
			return nil, err
		}
		if err := add(protocol.EventSettingsChanged, protocol.SettingsChangedData{Settings: settings}); err != nil {
			return nil, err
		}
	}
	if ch.Service || ch.Settings {
		sv, err := h.c.Views.ServiceView(ctx, tx)
		if err != nil {
			return nil, err
		}
		if err := add(protocol.EventServiceChanged, protocol.ServiceChangedData{Service: sv}); err != nil {
			return nil, err
		}
	}
	for _, e := range ch.Log {
		if !includeResearch && e.Research {
			continue
		}
		if err := add(protocol.EventLogAppended, protocol.LogAppendedData{Line: logLine(e)}); err != nil {
			return nil, err
		}
	}
	if includeResearch && ch.ResearchCandidates {
		snapshot, err := h.c.Research.Snapshot(ctx, tx)
		if err != nil {
			return nil, err
		}
		if err := add(protocol.EventResearchChanged, snapshot); err != nil {
			return nil, err
		}
	}
	h.cacheValid = true
	return evs, nil
}

// visibleClients uses the latest persisted activity and approval-alert transition
// available for each inactive client. Older databases do not store client.updated_at.
func visibleClients(tx store.ReadTx) ([]*store.Client, error) {
	clients, err := tx.ListClients(store.ClientQuery{})
	if err != nil {
		return nil, err
	}
	var active, inactive []*store.Client
	recent := map[string]time.Time{}
	for _, cl := range clients {
		switch cl.State {
		case protocol.ClientApproved, protocol.ClientPending:
			active = append(active, cl)
		case protocol.ClientExpired, protocol.ClientRejected:
			inactive = append(inactive, cl)
			at := cl.CreatedAt
			for _, d := range []*time.Time{cl.ApprovedAt, cl.LastSeenAt, cl.OfflineSince} {
				if d != nil && d.After(at) {
					at = *d
				}
			}
			recent[cl.ID] = at
		}
	}
	if len(inactive) > 50 {
		alerts, err := tx.ListItems(store.ItemQuery{States: []protocol.State{protocol.StateResolved}, Kinds: []protocol.Kind{protocol.KindAlert}})
		if err != nil {
			return nil, err
		}
		for _, item := range alerts {
			if item.Alert != nil && item.Alert.Code == protocol.AlertClientApproval && item.StateEnteredAt.After(recent[item.Alert.SubjectID]) {
				recent[item.Alert.SubjectID] = item.StateEnteredAt
			}
		}
		sort.SliceStable(inactive, func(i, j int) bool { return recent[inactive[i].ID].After(recent[inactive[j].ID]) })
		inactive = inactive[:50]
	}
	return append(active, inactive...), nil
}

// clientDeltas 发出与缓存不同的 client.upserted，以及从列表中消失的客户端的 client.removed（SPEC §6.6）。
func (h *hub) clientDeltas(ctx context.Context, tx store.ReadTx, ch store.ChangeSet, includeResearch bool, add func(protocol.EventName, any) error) error {
	clients, err := visibleClients(tx)
	if err != nil {
		return err
	}
	cache := h.clientCache
	if !includeResearch {
		cache = h.clientCacheFiltered
	}
	if cache == nil {
		cache = map[string]string{}
		if includeResearch {
			h.clientCache = cache
		} else {
			h.clientCacheFiltered = cache
		}
	}
	seen := map[string]bool{}
	sort.Slice(clients, func(i, j int) bool { return clients[i].ID < clients[j].ID })
	for _, cl := range clients {
		if cl.State == protocol.ClientRemoved {
			continue
		}
		seen[cl.ID] = true
		v, err := clientViewFor(ctx, h.c, tx, cl, includeResearch)
		if err != nil {
			return err
		}
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if prev, ok := cache[cl.ID]; ok && prev == string(b) && h.cacheValid && !ch.Clients[cl.ID] {
			continue
		}
		cache[cl.ID] = string(b)
		if err := add(protocol.EventClientUpserted, protocol.ClientUpsertedData{Client: v}); err != nil {
			return err
		}
	}
	gone := map[string]bool{}
	for id := range ch.RemovedClients {
		if !seen[id] {
			gone[id] = true
		}
	}
	for id := range cache {
		if !seen[id] {
			gone[id] = true
		}
	}
	for _, id := range sortedKeys(gone) {
		delete(cache, id)
		if err := add(protocol.EventClientRemoved, protocol.ClientRemovedData{ClientID: id}); err != nil {
			return err
		}
	}
	return nil
}

// clientViewFor 在未声明 research 的连接上重算持有与跟踪计数（AM-041）。
func clientViewFor(ctx context.Context, c *core.Core, tx store.ReadTx, cl *store.Client, includeResearch bool) (protocol.ClientView, error) {
	v, err := c.Views.ClientView(ctx, tx, cl)
	if err != nil || includeResearch {
		return v, err
	}
	v.HeldCount, v.TrackedOpenCount = 0, 0
	held, err := tx.ListItems(store.ItemQuery{HolderClientID: cl.ID})
	if err != nil {
		return v, err
	}
	for _, item := range held {
		if core.IsResearchItem(item) {
			continue
		}
		switch core.EffectiveState(item) {
		case protocol.StateInProgress, protocol.StateWaitingInput, protocol.StateAwaitingReview:
			v.HeldCount++
		}
	}
	tracked := true
	exec, err := tx.ListItems(store.ItemQuery{ExecutorID: cl.ID, Tracked: &tracked})
	if err != nil {
		return v, err
	}
	for _, item := range exec {
		if core.IsResearchItem(item) {
			continue
		}
		switch core.EffectiveState(item) {
		case protocol.StateInProgress, protocol.StateWaitingInput, protocol.StateAwaitingReview:
			v.TrackedOpenCount++
		}
	}
	return v, nil
}

func filteredCounts(tx store.ReadTx) (protocol.Counts, error) {
	// 旧测试替身只实现 CountGroups，且没有研究事项；真实 v4 读事务实现 ResearchReader。
	if _, ok := tx.(store.ResearchReader); !ok {
		return tx.CountGroups()
	}
	items, err := tx.ListItems(store.ItemQuery{States: openItemStates})
	if err != nil {
		return protocol.Counts{}, err
	}
	var counts protocol.Counts
	for _, item := range items {
		if core.IsResearchItem(item) {
			continue
		}
		switch protocol.GroupOf(item.State) {
		case protocol.GroupNeed:
			counts.Need++
		case protocol.GroupPending:
			counts.Pending++
		case protocol.GroupRunning:
			counts.Running++
		case protocol.GroupLater:
			counts.Later++
		}
	}
	return counts, nil
}

func sortedSeqs(m map[int64]bool) []int64 {
	out := make([]int64, 0, len(m))
	for s := range m {
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

func sortedKeys(ms ...map[string]bool) []string {
	set := map[string]bool{}
	for _, m := range ms {
		for k := range m {
			set[k] = true
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---- 订阅 ----

// subscription 是一个 UI 订阅。快照发送完毕之前，增量缓冲在 buf 里（最多 bufMax 条，溢出即断开）。
type subscription struct {
	sink     EventSink
	cancel   context.CancelFunc
	bufMax   int
	order    uint64
	research bool

	mu      sync.Mutex
	live    bool
	rev     int64
	lastSeq int64
	buf     []protocol.Event
	dead    bool
	err     error
}

func (s *subscription) isLive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.live && !s.dead
}

func (s *subscription) failLocked(err error) {
	if s.dead {
		return
	}
	s.dead, s.err, s.buf = true, err, nil
	s.cancel()
}

func (s *subscription) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failLocked(err)
}

// deliver 接收一次提交的增量：快照发送期间缓冲，之后只发 seq > rev 的事件（SPEC §6.6 第 5 步）。
func (s *subscription) deliver(evs []protocol.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dead {
		return
	}
	if !s.live {
		if len(s.buf)+len(evs) > s.bufMax {
			s.failLocked(ErrSubscriberOverflow)
			return
		}
		s.buf = append(s.buf, evs...)
		return
	}
	s.sendLocked(evs)
}

func (s *subscription) sendLocked(evs []protocol.Event) {
	for _, ev := range evs {
		if ev.Seq <= s.rev {
			continue
		}
		if err := s.sink.Send(ev); err != nil {
			s.failLocked(err)
			return
		}
		s.lastSeq = max(s.lastSeq, ev.Seq)
	}
}

// goLive 在 snapshot.end 之后放行缓冲的增量（只放行 seq > rev 的），之后的增量直接发送。
func (s *subscription) goLive(rev int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dead {
		return s.err
	}
	s.rev, s.lastSeq = rev, rev
	buf := s.buf
	s.buf = nil
	s.live = true
	s.sendLocked(buf)
	if s.dead {
		return s.err
	}
	return nil
}

func (s *subscription) pushNotify(n protocol.Notify, seq int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dead || !s.live {
		return false
	}
	seq = max(seq, s.lastSeq, s.rev+1)
	ev, err := protocol.NewEvent(protocol.EventNotify, seq, protocol.NotifyData{Notify: n})
	if err != nil {
		return false
	}
	if err := s.sink.Send(ev); err != nil {
		s.failLocked(err)
		return false
	}
	s.lastSeq = seq
	return true
}

// handleSubscribe 实现 subscribe（SPEC §6.6）。服务已回过成功信封；这里先登记订阅（之后的提交开始缓冲），
// 再在一个只读事务里读出快照并按 §14.1 的预算分片发送，然后放行缓冲的增量，直到连接断开、缓冲溢出或被重置。
func handleSubscribe(ctx context.Context, env *Env, in *protocol.SubscribeParams, sink EventSink) error {
	if err := needCore(env); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	bufMax := env.Config.RPCSubscriberBuffer
	if bufMax <= 0 {
		bufMax = 1000
	}
	h := hubFor(env.Core)
	effective := protocol.IntersectFeatures(env.Principal.Features, in.Features)
	sub := &subscription{sink: sink, cancel: cancel, bufMax: bufMax, research: slices.Contains(effective, protocol.FeatureResearch)}
	if err := h.add(ctx, sub); err != nil {
		return err
	}
	defer h.remove(sub)

	snap, err := BuildSnapshotForResearch(ctx, env.Core, core.OutLineLimit(env.Config), sub.research)
	if err != nil {
		return err
	}
	// 快照读到的在线状态可能晚于缓存：快照之后的第一次提交重新全量比较客户端视图。
	h.invalidate.Store(true)
	for _, ev := range snap.Events {
		if ctx.Err() != nil {
			return quietEnd(ctx.Err())
		}
		if err := sink.Send(ev); err != nil {
			return err
		}
	}
	if err := sub.goLive(snap.Rev); err != nil {
		return quietEnd(err)
	}
	if err := notifyUIConnected(ctx, env, func() bool {
		h.setLatest(sub)
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.latest == sub
	}); err != nil {
		slog.WarnContext(ctx, "订阅建立后补推通知失败", "err", err)
	}
	<-ctx.Done()
	sub.mu.Lock()
	err = sub.err
	sub.mu.Unlock()
	return quietEnd(err)
}

func quietEnd(err error) error {
	if errors.Is(err, ErrSubscriptionReset) {
		return nil
	}
	return err
}

// Snapshot 是一次快照的事件序列（SPEC §6.6 第 1–4 步）。
type Snapshot struct {
	Rev    int64
	Events []protocol.Event
}

// BuildSnapshot 在一个只读事务里读出快照，并编码为 snapshot.begin、snapshot.items*、snapshot.meta、snapshot.end
// （SPEC §6.6）。所有事件的 seq 等于 rev（AM-002 P00-03）。snapshot.items 每片不超过 200 条，整行序列化后不超过
// min(512 KiB, maxLine)；snapshot.meta 超过 maxLine 时从最旧的一条开始减少活动记录，仍放不下则返回错误
// （§6.1 MUST NOT 发出超限的行）。maxLine 是服务端发出的单行上限（core.OutLineLimit）。
func BuildSnapshot(ctx context.Context, c *core.Core, maxLine int) (*Snapshot, error) {
	return BuildSnapshotForResearch(ctx, c, maxLine, true)
}

// BuildSnapshotForResearch 按连接能力过滤研究来源、事项、计数、客户端计数、活动记录和候选摘要（AM-041）。
func BuildSnapshotForResearch(ctx context.Context, c *core.Core, maxLine int, includeResearch bool) (*Snapshot, error) {
	var (
		rev    int64
		counts protocol.Counts
		items  []json.RawMessage
		meta   protocol.SnapshotMetaData
	)
	err := c.Store.Read(ctx, func(tx store.ReadTx) error {
		rev = tx.Cursor()
		var err error
		if counts, err = tx.CountGroups(); err != nil {
			return err
		}
		if !includeResearch {
			if counts, err = filteredCounts(tx); err != nil {
				return err
			}
		}
		open, err := tx.ListItems(store.ItemQuery{States: openItemStates})
		if err != nil {
			return err
		}
		closed, err := tx.ListItems(store.ItemQuery{States: []protocol.State{protocol.StateDone}, OrderByClosedDesc: true,
			Limit: protocol.SnapshotRecentClosed})
		if err != nil {
			return err
		}
		for _, it := range append(open, closed...) {
			if !includeResearch && core.IsResearchItem(it) {
				hubFor(c).researchPresent.Store(true)
				continue
			}
			v, err := c.Views.ItemView(ctx, tx, it, false)
			if err != nil {
				return err
			}
			b, err := json.Marshal(v)
			if err != nil {
				return err
			}
			items = append(items, b)
		}
		clients, err := visibleClients(tx)
		if err != nil {
			return err
		}
		meta.Clients = protocol.List[protocol.ClientView]{}
		for _, cl := range clients {
			if cl.State == protocol.ClientRemoved {
				continue
			}
			v, err := clientViewFor(ctx, c, tx, cl, includeResearch)
			if err != nil {
				return err
			}
			meta.Clients = append(meta.Clients, v)
		}
		sources, err := tx.ListSources()
		if err != nil {
			return err
		}
		meta.Sources = protocol.List[protocol.SourceView]{}
		for _, s := range sources {
			if !includeResearch && s.ID == protocol.SourceIDFolo {
				continue
			}
			v, err := c.Views.SourceView(ctx, tx, s)
			if err != nil {
				return err
			}
			meta.Sources = append(meta.Sources, v)
		}
		routes, err := tx.Routes()
		if err != nil {
			return err
		}
		meta.Routes = protocol.List[protocol.Route](routes)
		if meta.Settings, err = core.EffectiveSettings(tx); err != nil {
			return err
		}
		if meta.Service, err = c.Views.ServiceView(ctx, tx); err != nil {
			return err
		}
		entries, err := tx.EventLog(protocol.SnapshotRecentLog)
		if err != nil {
			return err
		}
		if !includeResearch {
			if rt, ok := tx.(store.ResearchReader); ok {
				entries, err = rt.EventLogFiltered(protocol.SnapshotRecentLog, false)
				if err != nil {
					return err
				}
			}
		}
		meta.Log = protocol.List[protocol.LogLine]{}
		for _, e := range entries {
			if !includeResearch && e.Research {
				continue
			}
			meta.Log = append(meta.Log, logLine(e))
		}
		if includeResearch {
			snapshot, err := c.Research.Snapshot(ctx, tx)
			if err != nil {
				return err
			}
			meta.ResearchCandidates = snapshot
			if snapshot.TotalCount > 0 {
				hubFor(c).researchPresent.Store(true)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	snap := &Snapshot{Rev: rev}
	ev, err := protocol.NewEvent(protocol.EventSnapshotBegin, rev, protocol.SnapshotBeginData{Rev: rev, Counts: counts})
	if err != nil {
		return nil, err
	}
	snap.Events = append(snap.Events, ev)
	chunks, err := ChunkSnapshotItems(rev, items, min(protocol.SnapshotMaxChunkBytes, maxLine))
	if err != nil {
		return nil, err
	}
	snap.Events = append(snap.Events, chunks...)
	metaEv, err := fitMeta(rev, meta, maxLine)
	if err != nil {
		return nil, err
	}
	snap.Events = append(snap.Events, metaEv)
	if ev, err = protocol.NewEvent(protocol.EventSnapshotEnd, rev, protocol.SnapshotEndData{Rev: rev}); err != nil {
		return nil, err
	}
	snap.Events = append(snap.Events, ev)
	return snap, nil
}

// ErrSnapshotTooLarge 表示快照里有单个对象放不进一行（SPEC §6.1）。
var ErrSnapshotTooLarge = errors.New("rpc: snapshot object exceeds line limit")

// eventLineLen 返回事件信封序列化后的字节数（不含换行），与服务端发送时的编码一致。
func eventLineLen(ev protocol.Event) (int, error) {
	b, err := json.Marshal(ev)
	return len(b), err
}

// ChunkSnapshotItems 把已序列化的 ItemView 分成若干条 snapshot.items（SPEC §6.6 第 2 步）：每片不超过
// protocol.SnapshotMaxItemsPerChunk 条，整行（事件信封序列化后，不含换行）不超过 budget 字节。
// 单个事项放不进一片时返回 ErrSnapshotTooLarge。
func ChunkSnapshotItems(rev int64, items []json.RawMessage, budget int) ([]protocol.Event, error) {
	empty := protocol.Event{V: protocol.Version, Event: protocol.EventSnapshotItems, Seq: rev, Data: json.RawMessage(`{"items":[]}`)}
	overhead, err := eventLineLen(empty)
	if err != nil {
		return nil, err
	}
	var out []protocol.Event
	var cur []json.RawMessage
	size := overhead
	flush := func() {
		if len(cur) == 0 {
			return
		}
		data := make([]byte, 0, size)
		data = append(data, `{"items":[`...)
		for i, b := range cur {
			if i > 0 {
				data = append(data, ',')
			}
			data = append(data, b...)
		}
		data = append(data, `]}`...)
		out = append(out, protocol.Event{V: protocol.Version, Event: protocol.EventSnapshotItems, Seq: rev, Data: data})
		cur, size = nil, overhead
	}
	for _, b := range items {
		add := len(b)
		if len(cur) > 0 {
			add++ // 逗号
		}
		if len(cur) > 0 && (len(cur) >= protocol.SnapshotMaxItemsPerChunk || size+add > budget) {
			flush()
			add = len(b)
		}
		if size+add > budget {
			return nil, ErrSnapshotTooLarge
		}
		cur = append(cur, b)
		size += add
	}
	flush()
	return out, nil
}

// fitMeta 编码 snapshot.meta；超过 maxLine 时从最旧的一条开始减少活动记录（SPEC §6.6 第 3 步、§6.1）。
func fitMeta(rev int64, meta protocol.SnapshotMetaData, maxLine int) (protocol.Event, error) {
	for {
		ev, err := protocol.NewEvent(protocol.EventSnapshotMeta, rev, meta)
		if err != nil {
			return protocol.Event{}, err
		}
		n, err := eventLineLen(ev)
		if err != nil {
			return protocol.Event{}, err
		}
		if n <= maxLine {
			return ev, nil
		}
		if len(meta.Log) == 0 {
			if meta.ResearchCandidates != nil && len(meta.ResearchCandidates.Candidates) > 0 {
				meta.ResearchCandidates.Candidates = meta.ResearchCandidates.Candidates[1:]
				meta.ResearchCandidates.Truncated = true
				continue
			}
			return protocol.Event{}, ErrSnapshotTooLarge
		}
		// Keep the longest suffix that fits. Each dropped element also
		// removes one comma unless it was the only element.
		for n > maxLine && len(meta.Log) > 0 {
			entry, err := json.Marshal(meta.Log[0])
			if err != nil {
				return protocol.Event{}, err
			}
			n -= len(entry)
			if len(meta.Log) > 1 {
				n--
			}
			meta.Log = meta.Log[1:]
		}
	}
}
