package core

import (
	"context"
	"errors"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func init() { newLeases = func(c *Core) Leases { return &leases{c} } }

// LeaseReissued 是幂等重放时轮换租约的结束原因（SPEC §4.1.6、§5.6，AM-002）。
// protocol.LeaseEndReason 尚未列出这个取值（见变更申请），先在这里定义。
const LeaseReissued protocol.LeaseEndReason = "reissued"

// LeaseBytes 是租约随机数的字节数（SPEC §5.9）。
const LeaseBytes = 32

// leases 实现 Leases（SPEC §5.9、§4.1.6）。
type leases struct{ c *Core }

// Issue 签发租约（SPEC §5.9）：32 字节 CSPRNG 随机数 base64url；claim_gen+1；只存哈希；
// 设置 item.LeaseHash（由调用方保存事项）。同一事项已有有效租约时，存储的唯一索引拒绝写入并返回错误（I-2），
// 调用方应先结束旧租约。
func (l *leases) Issue(_ context.Context, tx store.WriteTx, item *store.Item, clientID string) (string, error) {
	item.ClaimGen++
	return issueLease(l.c, tx, item, clientID)
}

// issueLease 写入一条新租约，使用 item 当前的 claim_gen（轮换时不改代数，AM-002）。
func issueLease(c *Core, tx store.WriteTx, item *store.Item, clientID string) (string, error) {
	tok, err := c.RandomToken(LeaseBytes)
	if err != nil {
		return "", err
	}
	h := HashSecret(tok)
	if err := tx.InsertLease(&store.Lease{
		ItemSeq: item.Seq, ClientID: clientID, LeaseHash: h, ClaimGen: item.ClaimGen, IssuedAt: c.Clock.Now(),
	}); err != nil {
		return "", err
	}
	item.LeaseHash = &h
	return tok, nil
}

// End 结束当前有效租约并清空 item.LeaseHash（SPEC §5.9）。没有有效租约时只清空 item.LeaseHash。
func (l *leases) End(_ context.Context, tx store.WriteTx, item *store.Item, reason protocol.LeaseEndReason) error {
	item.LeaseHash = nil
	act, err := tx.ActiveLease(item.Seq)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	now := l.c.Clock.Now()
	act.EndedAt, act.EndReason = &now, &reason
	return tx.UpdateLease(act)
}

// Check 校验持有者方法的 lease（SPEC §5.9、§5.10 第 10 级）：缺少 → BAD_REQUEST(field=lease)；
// 不是调用方在该事项上的当前有效租约 → TASK_NOT_HELD，details.reason 取 end_reason，
// 从未属于调用方在该事项上的租约时为 unknown_lease。allowSubmitted 时以 submitted 结束的租约也接受。
func (l *leases) Check(_ context.Context, tx store.ReadTx, item *store.Item, p Principal, lease string, allowSubmitted bool) error {
	if lease == "" {
		return protocol.BadRequest("lease", "缺少 lease")
	}
	h := HashSecret(lease)
	rec, err := tx.LeaseByHash(item.Seq, h)
	if errors.Is(err, store.ErrNotFound) {
		return notHeld(protocol.LeaseUnknown)
	}
	if err != nil {
		return err
	}
	if p.ClientID() == "" || !SecretEqual(rec.ClientID, p.ClientID()) {
		return notHeld(protocol.LeaseUnknown)
	}
	if rec.EndedAt == nil {
		if item.LeaseHash == nil || !SecretEqual(*item.LeaseHash, h) || item.HolderClientID == nil || *item.HolderClientID != p.ClientID() {
			// 不变量 I-2 被破坏时按不持有处理，避免越权。
			return notHeld(protocol.LeaseUnknown)
		}
		return nil
	}
	reason := protocol.LeaseUnknown
	if rec.EndReason != nil {
		reason = *rec.EndReason
	}
	if allowSubmitted && reason == protocol.LeaseSubmitted {
		return nil
	}
	return notHeld(reason)
}

// Restore 让以 leaseHash 结束的租约恢复有效（SPEC §5.7 撤销 T14、T24）：清空 ended_at、end_reason，
// 设置 item.LeaseHash（由调用方保存事项）。
func (l *leases) Restore(_ context.Context, tx store.WriteTx, item *store.Item, leaseHash string) error {
	rec, err := tx.LeaseByHash(item.Seq, leaseHash)
	if err != nil {
		return err
	}
	rec.EndedAt, rec.EndReason = nil, nil
	if err := tx.UpdateLease(rec); err != nil {
		return err
	}
	item.LeaseHash = &leaseHash
	return nil
}

// notHeld 构造 TASK_NOT_HELD（SPEC §5.9、§6.8）。
func notHeld(reason protocol.LeaseEndReason) *protocol.Error {
	return protocol.NewError(protocol.CodeTaskNotHeld, "").WithDetail(protocol.DetailReason, string(reason))
}

// RotateLease 在 tasks.claim、tasks.track 用同一个 request_id 重放时轮换租约（SPEC §5.6，AM-002）：
// 调用方当前持有该事项的有效租约时，旧租约以 reissued 结束，签发新租约（claim_gen 不变），返回原文。
// 不再持有时返回 TASK_NOT_HELD，details.reason 取调用方在该事项上最近一个租约的结束原因。
// 只改 lease_hash，不追加时间线、不改 version（租约不是用户可见字段，I-5）。
func (c *Core) RotateLease(ctx context.Context, tx store.WriteTx, p Principal, item *store.Item) (string, error) {
	act, err := tx.ActiveLease(item.Seq)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	if act == nil || act.ClientID != p.ClientID() || p.ClientID() == "" {
		return "", notHeld(c.lastLeaseReason(tx, item, p.ClientID()))
	}
	if err := c.Leases.End(ctx, tx, item, LeaseReissued); err != nil {
		return "", err
	}
	tok, err := issueLease(c, tx, item, p.ClientID())
	if err != nil {
		return "", err
	}
	return tok, tx.UpdateItem(item)
}

// lastLeaseReason 返回调用方在事项上最近一个租约的结束原因；没有时为 unknown_lease（SPEC §5.9）。
func (c *Core) lastLeaseReason(tx store.ReadTx, item *store.Item, clientID string) protocol.LeaseEndReason {
	if clientID == "" {
		return protocol.LeaseUnknown
	}
	ls, err := tx.LeasesOf(item.Seq, clientID)
	if err != nil || len(ls) == 0 {
		return protocol.LeaseUnknown
	}
	// 取最晚结束的租约；同一时刻结束时，轮换留下的 reissued 让位于真正的结束原因。
	var last *store.Lease
	for i := range ls {
		l := &ls[i]
		if l.EndedAt == nil || l.EndReason == nil {
			continue
		}
		if last == nil || l.EndedAt.After(*last.EndedAt) ||
			(l.EndedAt.Equal(*last.EndedAt) && *last.EndReason == LeaseReissued) {
			last = l
		}
	}
	if last == nil {
		return protocol.LeaseUnknown
	}
	return *last.EndReason
}
