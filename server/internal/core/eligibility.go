package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func init() { newEligibility = func(c *Core) Eligibility { return &eligibility{c} } }

// eligibility 实现 Eligibility（SPEC §5.8、I-3、I-11、§10、M-31）。
type eligibility struct{ c *Core }

// eligibility_label 的七种文案（SPEC §5.8 表格，按顺序取第一个成立的）。X、Y 为智能体显示名。
const (
	LabelPaused     = "服务已暂停领取"
	LabelReworkFmt  = "等待 %s 返工"
	LabelAssignFmt  = "等待 %s 领取"
	LabelRoutesFmt  = "等待 %s 领取" // 路由里的智能体用「、」连接
	LabelNeedAssign = "等待你指派"
	LabelOpen       = "等待领取"
	LabelNoAgent    = "暂无可领取的智能体"
)

// debug.test_item 的三种提示文字（SPEC §10「发一条测试事项」）。
const (
	TestLabelRoutesPrefix = "新消息会路由给 "
	TestLabelOwner        = "这个来源没有指定路由，任一智能体都可领取"
	TestLabelThirdParty   = "这个来源没有指定路由，消息会等你指派"
)

// NameSep 是名单的分隔符（SPEC §5.8「等待 X、Y 领取」）。
const NameSep = "、"

// routeCache 在一次计算里缓存 routes(source_id)（SPEC §5.8；资格在领取时实时计算，§10）。
type routeCache struct {
	tx store.ReadTx
	m  map[string][]string
}

func newRouteCache(tx store.ReadTx) *routeCache { return &routeCache{tx: tx, m: map[string][]string{}} }

func (r *routeCache) agents(item *store.Item) ([]string, error) {
	if item.Origin.SourceID == nil || *item.Origin.SourceID == "" {
		return nil, nil // 自登记事项不参与路由（§8.4）
	}
	sid := *item.Origin.SourceID
	if v, ok := r.m[sid]; ok {
		return v, nil
	}
	v, err := r.tx.RouteAgents(sid)
	if err != nil {
		return nil, err
	}
	r.m[sid] = v
	return v, nil
}

// eligibleWith 是 SPEC §5.8 的 eligible(item, A) 公式（不含 item.test，AM-002 P00-11），带路由缓存。
// 不考虑服务暂停：暂停只拦截领取入口（§5.4）并影响 eligibility_label。
func eligibleWith(rc *routeCache, item *store.Item, a *store.Client) (bool, error) {
	if item.State != protocol.StatePending || item.Kind != protocol.KindTask || a == nil ||
		a.Kind != protocol.ClientAgent || a.State != protocol.ClientApproved {
		return false, nil
	}
	if item.AssigneeClientID != nil {
		return *item.AssigneeClientID == a.ID, nil // I-3；指派优先于路由（§10）
	}
	routes, err := rc.agents(item)
	if err != nil {
		return false, err
	}
	if len(routes) > 0 {
		return slices.Contains(routes, a.ID), nil
	}
	return item.Origin.Trust != protocol.TrustThirdParty, nil // I-11、D-38
}

// Eligible 判断智能体 agent 能否领取 item（SPEC §5.8 eligible 公式、I-3、I-11、D-38）。
func (e *eligibility) Eligible(_ context.Context, tx store.ReadTx, item *store.Item, agent *store.Client) (bool, error) {
	return eligibleWith(newRouteCache(tx), item, agent)
}

// orderTier 返回 SPEC §5.8 领取顺序的档位：0 为指派给 A 的返工，1 为指派给 A 的其余事项，2 为其他。
func orderTier(item *store.Item, a *store.Client) int {
	if strEq(item.AssigneeClientID, a.ID) {
		if item.Round > 1 {
			return 0
		}
		return 1
	}
	return 2
}

// lessForAgent 是 SPEC §5.8 的领取顺序：返工 > 指派 > 先来先领（created_at）> seq。
func lessForAgent(a *store.Client) func(x, y *store.Item) int {
	return func(x, y *store.Item) int {
		tx, ty := orderTier(x, a), orderTier(y, a)
		if tx != ty {
			return tx - ty
		}
		var c int
		if tx == 2 {
			c = x.CreatedAt.Compare(y.CreatedAt)
		} else {
			c = x.StateEnteredAt.Compare(y.StateEnteredAt)
		}
		if c != 0 {
			return c
		}
		switch {
		case x.Seq < y.Seq:
			return -1
		case x.Seq > y.Seq:
			return 1
		}
		return 0
	}
}

// Order 按 SPEC §5.8 的顺序返回 agent 可领的事项（最多 limit 条，limit<=0 不限）。
// 用于 tasks.claim next、不带 task_id 的 tasks.wait、tasks.list scope=claimable（§6.5.1、§18.3、§18.4）。
// 不检查服务暂停（由调用方按 §5.4 检查）。
func (e *eligibility) Order(_ context.Context, tx store.ReadTx, agent *store.Client, limit int) ([]*store.Item, error) {
	if agent == nil {
		return nil, nil
	}
	items, err := tx.ListItems(store.ItemQuery{States: []protocol.State{protocol.StatePending}, Kinds: []protocol.Kind{protocol.KindTask}})
	if err != nil {
		return nil, err
	}
	rc := newRouteCache(tx)
	out := make([]*store.Item, 0, len(items))
	for _, it := range items {
		ok, err := eligibleWith(rc, it, agent)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, it)
		}
	}
	slices.SortStableFunc(out, lessForAgent(agent))
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// OrderVisible 与 Order 相同，但额外过滤未声明 research 的连接（AM-041）。
func (e *eligibility) OrderVisible(_ context.Context, tx store.ReadTx, p Principal, agent *store.Client, limit int) ([]*store.Item, error) {
	if agent == nil {
		return nil, nil
	}
	items, err := tx.ListItems(store.ItemQuery{States: []protocol.State{protocol.StatePending}, Kinds: []protocol.Kind{protocol.KindTask}})
	if err != nil {
		return nil, err
	}
	rc := newRouteCache(tx)
	out := make([]*store.Item, 0, len(items))
	for _, it := range items {
		if IsResearchItem(it) && !p.HasFeature(protocol.FeatureResearch) {
			continue
		}
		ok, err := eligibleWith(rc, it, agent)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, it)
		}
	}
	slices.SortStableFunc(out, lessForAgent(agent))
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// OrderVisible 使用能力感知顺序；未实现该可选方法时退回原 Order（AM-041）。
func OrderVisible(ctx context.Context, tx store.ReadTx, e Eligibility, p Principal, agent *store.Client, limit int) ([]*store.Item, error) {
	if vo, ok := e.(interface {
		OrderVisible(context.Context, store.ReadTx, Principal, *store.Client, int) ([]*store.Item, error)
	}); ok {
		return vo.OrderVisible(ctx, tx, p, agent, limit)
	}
	return e.Order(ctx, tx, agent, limit)
}

// approvedAgents 返回全部已批准的智能体（按 ListClients 的顺序）。
func approvedAgents(tx store.ReadTx) ([]*store.Client, error) {
	return tx.ListClients(store.ClientQuery{Kinds: []protocol.ClientKind{protocol.ClientAgent},
		States: []protocol.ClientState{protocol.ClientApproved}})
}

// displayNames 把 client_id 换成显示名（removed 等查不到的记录用 id 兜底），保持输入顺序。
func displayNames(tx store.ReadTx, ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, name(tx, &id))
	}
	return out
}

// Label 返回待领取行的 eligibility_label（SPEC §5.8 表格的七种文案，按顺序取第一个成立的）；非 pending 返回 nil。
func (e *eligibility) Label(_ context.Context, tx store.ReadTx, item *store.Item) (*string, error) {
	if item.State != protocol.StatePending {
		return nil, nil
	}
	s, err := e.label(tx, item)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (e *eligibility) label(tx store.ReadTx, item *store.Item) (string, error) {
	acc, err := Accepting(tx)
	if err != nil {
		return "", err
	}
	if !acc {
		return LabelPaused, nil
	}
	if item.AssigneeClientID != nil {
		x := name(tx, item.AssigneeClientID)
		if item.Round > 1 {
			return fmt.Sprintf(LabelReworkFmt, x), nil
		}
		return fmt.Sprintf(LabelAssignFmt, x), nil
	}
	rc := newRouteCache(tx)
	routes, err := rc.agents(item)
	if err != nil {
		return "", err
	}
	if len(routes) > 0 {
		return fmt.Sprintf(LabelRoutesFmt, strings.Join(displayNames(tx, routes), NameSep)), nil
	}
	if item.Origin.Trust == protocol.TrustThirdParty {
		return LabelNeedAssign, nil
	}
	agents, err := approvedAgents(tx)
	if err != nil {
		return "", err
	}
	for _, a := range agents {
		ok, err := eligibleWith(rc, item, a)
		if err != nil {
			return "", err
		}
		if ok {
			return LabelOpen, nil
		}
	}
	return LabelNoAgent, nil
}

// TestTrust 返回来源测试事项的 trust（SPEC §10、M-31）：手动记录为 owner；命令行来源与飞书按第三方计
// （飞书的「@我」「关键词」与他人私聊是第三方，测试事项按最常见、最保守的情形计算）。
func TestTrust(s *store.Source) protocol.Trust {
	if s.ID == protocol.SourceIDManual || s.Type == protocol.SourceTypeManual {
		return protocol.TrustOwner
	}
	return protocol.TrustThirdParty
}

// TestItem 计算 debug.test_item（SPEC §6.5.4、§10、M-31）：只计算资格，不建事项。
// 用与真实事项相同的 eligible 公式，对一条“该来源新到、没有指派的待领取任务”计算有资格的已批准智能体，
// 并给出 §10 三选一的提示文字。来源不存在或已移除时返回 NOT_FOUND。
func (e *eligibility) TestItem(_ context.Context, tx store.ReadTx, sourceID string) (*protocol.DebugTestItemResult, error) {
	src, err := tx.Source(sourceID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errNotFound()
	}
	if err != nil {
		return nil, err
	}
	if src.Status == protocol.SourceRemoved {
		return nil, errNotFound()
	}
	sid := src.ID
	item := &store.Item{Kind: protocol.KindTask, State: protocol.StatePending, Round: 1,
		Origin: protocol.Origin{SourceID: &sid, SourceType: src.Type, Trust: TestTrust(src)}}
	rc := newRouteCache(tx)
	agents, err := approvedAgents(tx)
	if err != nil {
		return nil, err
	}
	res := &protocol.DebugTestItemResult{Eligible: protocol.List[protocol.ClientRef]{}}
	var names []string
	for _, a := range agents {
		ok, err := eligibleWith(rc, item, a)
		if err != nil {
			return nil, err
		}
		if ok {
			res.Eligible = append(res.Eligible, *clientRef(a))
			names = append(names, a.DisplayName)
		}
	}
	routes, err := rc.agents(item)
	if err != nil {
		return nil, err
	}
	switch {
	case len(routes) > 0:
		res.Label = TestLabelRoutesPrefix + strings.Join(names, NameSep)
	case item.Origin.Trust == protocol.TrustThirdParty:
		res.Label = TestLabelThirdParty
	default:
		res.Label = TestLabelOwner
	}
	return res, nil
}
