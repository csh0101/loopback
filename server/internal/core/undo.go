package core

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func init() { newUndo = func(c *Core) Undo { return &undo{c} } }

// undoTokenBytes 是撤销标记的随机字节数。标记只返回给发起动作的 UI，服务端按它查撤销记录。
const undoTokenBytes = 24

// undo 实现 Undo（SPEC §5.7、§18.9，AM-008、AM-010）。
//
// 事项动作的撤销用快照恢复：Snapshot 在动作前记录事项与当前有效租约；Record 在动作后补上
// 本次事务的 event_cursor 与动作完成后的 version，生成有效期 undo.window_ms 的标记。
// Apply 先比较全部目标的 version（任一已有新变化 → UNDO_CONFLICT，什么都不改），再恢复快照、
// 删除该动作追加的时间线、按快照恢复租约与作废的成果，并以 reason=restored 唤醒原智能体。
// 路由增删与暂停服务的撤销是执行一次反向操作，不做版本比较（反向操作本身幂等）。
type undo struct{ c *Core }

// undoPayload 是撤销记录 payload 的格式（store.UndoRecord.Payload，§4.1.12）。
// 事项动作：Targets 非空；反向操作：Inverse 非空。
type undoPayload struct {
	// Cursor 是动作所在事务的 event_cursor：撤销时删除该事务追加的时间线事件（§5.7、§18.9）。
	Cursor int64 `json:"cursor,omitempty"`
	// Inverse 是反向操作（routes.add/remove、service.set_accepting）。
	Inverse protocol.Object `json:"inverse,omitempty"`
	Targets []undoTarget    `json:"targets,omitempty"`
}

// undoTarget 是一个目标事项的动作前快照。
type undoTarget struct {
	ItemSeq int64 `json:"item_seq"`
	// Before 是动作前的事项行（store.Item 的 JSON 快照）。
	Before json.RawMessage `json:"before"`
	// VersionAfter 是动作完成后的 version（§5.7：撤销后 version 等于它加 1）。
	VersionAfter int64 `json:"version_after"`
	// Lease 是动作前的有效租约；没有时为 null。
	Lease *undoLease `json:"lease,omitempty"`
}

// undoLease 是动作前有效租约的快照（撤销 T14、T24 时恢复它，§5.7、AM-010）。
type undoLease struct {
	LeaseHash string `json:"lease_hash"`
	ClientID  string `json:"client_id"`
	ClaimGen  int64  `json:"claim_gen"`
}

// Snapshot 在动作前记录目标事项与当前有效租约（SPEC §5.7）。调用方应在同一个写事务里，
// 执行业务转换之前调用它，转换之后把返回的草稿交给 Record。
func (u *undo) Snapshot(_ context.Context, tx store.WriteTx, action UndoAction, seqs ...int64) (*UndoDraft, error) {
	pl := undoPayload{Targets: make([]undoTarget, 0, len(seqs))}
	seen := make(map[int64]bool, len(seqs))
	for _, seq := range seqs {
		if seen[seq] {
			continue
		}
		seen[seq] = true
		it, err := tx.Item(seq)
		if err != nil {
			return nil, err
		}
		before, err := json.Marshal(it)
		if err != nil {
			return nil, err
		}
		tgt := undoTarget{ItemSeq: seq, Before: before}
		act, err := tx.ActiveLease(seq)
		switch {
		case err == nil:
			tgt.Lease = &undoLease{LeaseHash: act.LeaseHash, ClientID: act.ClientID, ClaimGen: act.ClaimGen}
		case errors.Is(err, store.ErrNotFound):
			// 没有有效租约：快照保持 nil（AM-010：撤销时只恢复事项本身）。
		default:
			return nil, err
		}
		pl.Targets = append(pl.Targets, tgt)
	}
	payload, err := json.Marshal(pl)
	if err != nil {
		return nil, err
	}
	return &UndoDraft{Action: action, Seqs: seqs, Payload: payload}, nil
}

// Record 登记撤销记录并返回撤销标记（SPEC §5.7）：补上本次事务的 event_cursor 与每个目标
// 动作完成后的 version，有效期 undo.window_ms（§14.1）。与业务写入在同一个事务里。
func (u *undo) Record(_ context.Context, tx store.WriteTx, draft *UndoDraft) (string, error) {
	if draft == nil {
		return "", nil
	}
	var pl undoPayload
	if len(draft.Payload) > 0 {
		if err := json.Unmarshal(draft.Payload, &pl); err != nil {
			return "", err
		}
	}
	pl.Cursor = tx.Cursor()
	for i := range pl.Targets {
		it, err := tx.Item(pl.Targets[i].ItemSeq)
		if err != nil {
			return "", err
		}
		pl.Targets[i].VersionAfter = it.Version
	}
	return u.insert(tx, draft.Action, pl)
}

// RecordInverse 登记反向操作类撤销（路由增删、暂停服务，SPEC §5.7，AM-015）。inverse 描述反向操作，格式：
//   - routes.add 的撤销：{"source_id": "...", "client_id": "..."}（撤销 = 删除这条路由）
//   - routes.remove 的撤销：{"source_id": "...", "client_id": "..."}（撤销 = 恢复这条路由）
//   - service.set_accepting 的撤销：{"accepting": <动作前的值>, "applied": <动作后的值>}
//
// 动作没有改变任何东西时（路由本来就有或本来就没有），另带 "noop": true：撤销时什么都不做，正常返回。
func (u *undo) RecordInverse(_ context.Context, tx store.WriteTx, action UndoAction, inverse protocol.Object) (string, error) {
	if inverse == nil {
		inverse = protocol.Object{}
	}
	return u.insert(tx, action, undoPayload{Inverse: inverse})
}

// insert 写一条撤销记录（SPEC §4.1.12 undo）。
func (u *undo) insert(tx store.WriteTx, action UndoAction, pl undoPayload) (string, error) {
	payload, err := json.Marshal(pl)
	if err != nil {
		return "", err
	}
	token, err := u.c.RandomToken(undoTokenBytes)
	if err != nil {
		return "", err
	}
	now := u.c.Clock.Now()
	rec := &store.UndoRecord{Token: token, Action: string(action), Payload: payload,
		CreatedAt: now, ExpiresAt: now.Add(u.window())}
	if err := tx.InsertUndo(rec); err != nil {
		return "", err
	}
	return token, nil
}

// window 返回撤销有效期（SPEC §5.7、§14.1 undo.window_ms）。
func (u *undo) window() time.Duration {
	ms := u.c.Config.UndoWindowMS
	if ms <= 0 {
		ms = config.Defaults().UndoWindowMS
	}
	return time.Duration(ms) * time.Millisecond
}

// Apply 实现 items.undo（SPEC §5.7、§18.9）：未知或过期的标记返回 UNDO_EXPIRED；
// 事项动作先检查全部目标的 version，任一已有新变化返回 UNDO_CONFLICT 且什么都不改；
// 否则恢复快照（含租约的恢复、作废成果的恢复）并以 reason=restored 唤醒原智能体，最后作废标记。
func (u *undo) Apply(ctx context.Context, tx store.WriteTx, p Principal, token string) error {
	rec, err := tx.Undo(token)
	if errors.Is(err, store.ErrNotFound) {
		return protocol.NewError(protocol.CodeUndoExpired, "")
	}
	if err != nil {
		return err
	}
	now := u.c.Clock.Now()
	if !now.Before(rec.ExpiresAt) {
		return protocol.NewError(protocol.CodeUndoExpired, "")
	}
	var pl undoPayload
	if len(rec.Payload) > 0 {
		if err := json.Unmarshal(rec.Payload, &pl); err != nil {
			return err
		}
	}
	action := UndoAction(rec.Action)
	if undoIsInverseAction(action) {
		if err := u.applyInverse(tx, action, pl.Inverse); err != nil {
			return err
		}
		return u.finish(tx, token, action, now)
	}

	// 先检查全部目标，再动任何东西（§5.7：任一目标已有新变化，什么都不改）。
	restores := make([]*store.Item, len(pl.Targets))
	for i, tgt := range pl.Targets {
		cur, err := tx.Item(tgt.ItemSeq)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.NewError(protocol.CodeUndoConflict, "")
		}
		if err != nil {
			return err
		}
		if IsResearchItem(cur) && !p.HasFeature(protocol.FeatureResearch) {
			return protocol.NewError(protocol.CodeNotFound, "")
		}
		if cur.Version != tgt.VersionAfter {
			return protocol.NewError(protocol.CodeUndoConflict, "")
		}
		var before store.Item
		if err := json.Unmarshal(tgt.Before, &before); err != nil {
			return err
		}
		// A claim replay rotates the lease without changing version. Only actions
		// that ended the lease may put a historical hash back on the item.
		if !undoRestoresLease(action) {
			before.LeaseHash = cur.LeaseHash
		}
		// Removal may leave a released item untouched: its version alone
		// cannot tell whether the former holder can still receive the task.
		if tgt.Lease != nil && undoRestoresLease(action) {
			agent, err := approvedAgent(tx, tgt.Lease.ClientID)
			if err != nil {
				return err
			}
			if agent == nil {
				return protocol.NewError(protocol.CodeUndoConflict, "")
			}
		}
		if before.AssigneeClientID != nil && (cur.AssigneeClientID == nil || *before.AssigneeClientID != *cur.AssigneeClientID) {
			agent, err := approvedAgent(tx, *before.AssigneeClientID)
			if err != nil {
				return err
			}
			if agent == nil {
				return protocol.NewError(protocol.CodeUndoConflict, "")
			}
		}
		restores[i] = &before
	}
	for i, tgt := range pl.Targets {
		if err := u.restore(ctx, tx, action, restores[i], tgt, pl.Cursor, now); err != nil {
			return err
		}
	}
	return u.finish(tx, token, action, now)
}

// restore 恢复一个目标事项（SPEC §5.7、§18.9、AM-010）：
//   - 删除该动作所在事务追加的时间线事件；
//   - 快照里有有效租约、且该动作结束了租约（T14、T24）时，恢复租约为有效并恢复本轮作废的成果；
//     快照是 pending 时只恢复事项本身（AM-010）；
//   - version 设为动作后的版本加 1；
//   - 以 reason=restored 唤醒快照里的持有者（没有时用执行者）。
func (u *undo) restore(ctx context.Context, tx store.WriteTx, action UndoAction, it *store.Item,
	tgt undoTarget, cursor int64, now time.Time) error {
	if cursor > 0 {
		if err := tx.DeleteTimelineByCursor(tgt.ItemSeq, cursor); err != nil {
			return err
		}
	}
	it.Seq = tgt.ItemSeq
	it.Version = tgt.VersionAfter + 1
	it.UpdatedAt = now

	leaseRestored := tgt.Lease != nil && undoRestoresLease(action)
	if leaseRestored {
		// Restore 清空 end_reason 并写回 item.LeaseHash，随后由 UpdateItem 一起保存。
		if err := u.c.Leases.Restore(ctx, tx, it, tgt.Lease.LeaseHash); err != nil {
			return err
		}
	}
	if err := tx.UpdateItem(it); err != nil {
		return err
	}
	if leaseRestored {
		// 只在这一代成果是本次动作作废的时才恢复（AM-008、AM-010）。
		if err := u.c.Artifacts.RestoreOrphaned(ctx, tx, it, tgt.Lease.ClaimGen); err != nil {
			return err
		}
	}
	if clientID := undoWakeTarget(it); clientID != "" {
		if err := tx.AppendAgentEvent(&store.AgentEvent{ItemSeq: it.Seq, ClientID: clientID,
			Reason: protocol.WaitRestored, At: now}); err != nil {
			return err
		}
	}
	return nil
}

// applyInverse 执行反向操作（SPEC §5.7，AM-015）。inverse 带 noop=true 时动作没有改变任何东西，
// 撤销什么都不做；否则按登记的反向操作还原。当前状态已经被别的动作改过、无法安全还原时，
// 返回 UNDO_CONFLICT，什么都不改。
func (u *undo) applyInverse(tx store.WriteTx, action UndoAction, inverse protocol.Object) error {
	if noop, _ := inverse["noop"].(bool); noop {
		return nil
	}
	switch action {
	case UndoRouteAdd, UndoRouteRemove:
		route, err := undoRouteOfInverse(inverse)
		if err != nil {
			return err
		}
		exists, err := undoHasRoute(tx, route)
		if err != nil {
			return err
		}
		switch {
		case action == UndoRouteAdd && exists:
			return tx.RemoveRoute(route)
		case action == UndoRouteAdd:
			// 动作添加的路由已经不在了：别的动作改过，无法安全还原。
			return protocol.NewError(protocol.CodeUndoConflict, "")
		case action == UndoRouteRemove && !exists:
			agent, err := approvedAgent(tx, route.ClientID)
			if err != nil {
				return err
			}
			if agent == nil {
				return protocol.NewError(protocol.CodeUndoConflict, "")
			}
			src, err := tx.Source(route.SourceID)
			if errors.Is(err, store.ErrNotFound) || (err == nil && src.Status == protocol.SourceRemoved) {
				return protocol.NewError(protocol.CodeUndoConflict, "")
			}
			if err != nil {
				return err
			}
			return tx.AddRoute(route)
		default:
			// 动作删除的路由已经被加回来了：无法安全还原。
			return protocol.NewError(protocol.CodeUndoConflict, "")
		}
	case UndoSetAccepting:
		v, ok := inverse["accepting"].(bool)
		if !ok {
			return protocol.BadRequest("accepting", "反向操作缺少 accepting")
		}
		applied, ok := inverse["applied"].(bool)
		if !ok {
			// Older changed records stored only the previous boolean value.
			applied = !v
		}
		current, err := Accepting(tx)
		if err != nil {
			return err
		}
		if current != applied {
			return protocol.NewError(protocol.CodeUndoConflict, "")
		}
		tx.Changes().Service = true
		return tx.PutSettings(protocol.Settings{protocol.SettingServiceAccepting: v})
	default:
		return protocol.NewError(protocol.CodeInternal, "未知的反向操作")
	}
}

// finish 作废撤销标记并记一条活动记录（SPEC §18.9）。
func (u *undo) finish(tx store.WriteTx, token string, action UndoAction, now time.Time) error {
	if err := tx.DeleteUndo(token); err != nil {
		return err
	}
	return tx.AppendEventLog(now, "撤销："+undoLabel(action))
}

// undoIsInverseAction 报告该动作的撤销是否只是执行一次反向操作（SPEC §5.7）。
func undoIsInverseAction(a UndoAction) bool {
	switch a {
	case UndoRouteAdd, UndoRouteRemove, UndoSetAccepting:
		return true
	}
	return false
}

// undoRestoresLease 报告撤销该动作时是否按快照恢复租约（SPEC §5.7：T14、T24）。
// T13、T23 也会结束租约，但它们是智能体或移除类动作，不可撤销（AM-008）。
func undoRestoresLease(a UndoAction) bool {
	switch a {
	case UndoUserRelease, UndoDismiss:
		return true
	}
	return false
}

// undoWakeTarget 返回要以 restored 唤醒的智能体（§18.9：持有者，没有时用执行者）。
func undoWakeTarget(it *store.Item) string {
	if it.HolderClientID != nil && *it.HolderClientID != "" {
		return *it.HolderClientID
	}
	if it.ExecutorClientID != nil && *it.ExecutorClientID != "" {
		return *it.ExecutorClientID
	}
	return ""
}

// undoRouteOfInverse 解析路由类反向操作的参数。
func undoRouteOfInverse(inverse protocol.Object) (protocol.Route, error) {
	sourceID, ok1 := inverse["source_id"].(string)
	clientID, ok2 := inverse["client_id"].(string)
	if !ok1 || !ok2 || sourceID == "" || clientID == "" {
		return protocol.Route{}, protocol.BadRequest("inverse", "反向操作缺少 source_id 或 client_id")
	}
	return protocol.Route{SourceID: sourceID, ClientID: clientID}, nil
}

// undoHasRoute 报告路由是否已存在（store 的 AddRoute 在重复时返回 ErrDuplicate）。
func undoHasRoute(tx store.ReadTx, r protocol.Route) (bool, error) {
	rs, err := tx.Routes()
	if err != nil {
		return false, err
	}
	for _, x := range rs {
		if x == r {
			return true, nil
		}
	}
	return false, nil
}

// undoLabels 是活动记录里的动作名（§18.9 describe(rec.action)，文案非规范）。
var undoLabels = map[UndoAction]string{
	UndoAssign:       "指派",
	UndoTakeOver:     "「我自己处理」",
	UndoUserRelease:  "收回",
	UndoAccept:       "完成",
	UndoReject:       "打回",
	UndoSnooze:       "搁置",
	UndoWake:         "唤醒",
	UndoDismiss:      "不需要处理",
	UndoRouteAdd:     "添加路由",
	UndoRouteRemove:  "删除路由",
	UndoSetAccepting: "暂停服务",
}

func undoLabel(a UndoAction) string {
	if s, ok := undoLabels[a]; ok {
		return s
	}
	return string(a)
}
