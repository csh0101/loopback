package core

import (
	"context"
	"errors"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func init() { newClaims = func(c *Core) Claims { return &claims{c} } }

// claims 实现 Claims（SPEC §18.3，T6、T6b）。写入部分由 P03 的 Core.ApplyClaim、Core.ApplyTakeover 完成；
// 这里负责可见性、暂停、持有者再领取、状态与资格检查，以及 next 的挑选顺序。
type claims struct{ c *Core }

// CurrentAgent 在事务里重新读取调用方的客户端记录（SPEC §6.3、§16 F20）：阻塞调用期间客户端可能被移除或拒绝，
// 此时返回 UNAUTHENTICATED（与作废的 token 一致，AM-006 P02-3）。非 agent 身份返回 FORBIDDEN。
func CurrentAgent(tx store.ReadTx, p Principal) (Principal, error) {
	if p.Role != protocol.RoleAgent || p.Client == nil {
		return p, errForbidden()
	}
	cl, err := tx.Client(p.Client.ID)
	if errors.Is(err, store.ErrNotFound) {
		return p, protocol.NewError(protocol.CodeUnauthenticated, "")
	}
	if err != nil {
		return p, err
	}
	if cl.Kind != protocol.ClientAgent || cl.State != protocol.ClientApproved || cl.CredentialGen != p.Client.CredentialGen {
		return p, protocol.NewError(protocol.CodeUnauthenticated, "")
	}
	return Principal{Role: protocol.RoleAgent, Client: cl, Features: p.Features}, nil
}

// errNoTask 是 NO_TASK_AVAILABLE（SPEC §5.8、§6.8）。
func errNoTask() *protocol.Error { return protocol.NewError(protocol.CodeNoTaskAvailable, "") }

// IsNoTask 报告 err 是否为 NO_TASK_AVAILABLE（含 Uncached 包装）。供 tasks.claim next+wait_s 的循环使用（§18.3）。
func IsNoTask(err error) bool {
	var pe *protocol.Error
	return errors.As(err, &pe) && pe.Code == protocol.CodeNoTaskAvailable
}

// ClaimOnce 在调用方的写事务里尝试一次领取（SPEC §18.3、§5.3 T6、T6b、§5.4、§5.6、§5.10、§5.11）：
//
//   - takeover：可见性（第 7 级）→ Core.ApplyTakeover（TASK_NOT_HELD、INVALID_STATE；暂停不拦截，§5.4）；
//   - next：SERVICE_PAUSED（第 8 级）→ 按 §5.8 顺序取第一件，没有时 NO_TASK_AVAILABLE；
//   - task_id：NOT_FOUND（第 7 级）→ SERVICE_PAUSED（第 8 级）→ 持有者带匹配的 lease 再领取时原样返回
//     （§5.6 自然幂等、AM-002 P00-01）→ 非 pending 时 TASK_ALREADY_CLAIMED（有持有者）或 TASK_NOT_CLAIMABLE →
//     NOT_ELIGIBLE；
//
// 然后调用 Core.ApplyClaim 写入（pending → in_progress，签发租约）。返回变更后的事项与租约原文。
// 不做幂等去重（由 Mutator 负责，§5.6）。
func (cl *claims) ClaimOnce(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.TasksClaimParams) (*store.Item, string, error) {
	if err := ValidateTransitionParams(in); err != nil {
		return nil, "", err
	}
	p, err := CurrentAgent(tx, p)
	if err != nil {
		return nil, "", err
	}
	c := cl.c
	lease := ""
	if in.Lease != nil {
		lease = *in.Lease
	}
	if in.Takeover != nil && *in.Takeover {
		item, err := c.Visibility.GetVisible(ctx, tx, p, *in.TaskID, lease)
		if err != nil {
			return nil, "", err
		}
		tok, err := c.ApplyTakeover(ctx, tx, p, item, in.Resume)
		if err != nil {
			return nil, "", err
		}
		return item, tok, nil
	}
	var item *store.Item
	if in.TaskID != nil {
		if item, err = c.Visibility.GetVisible(ctx, tx, p, *in.TaskID, lease); err != nil {
			return nil, "", err
		}
	}
	acc, err := Accepting(tx)
	if err != nil {
		return nil, "", err
	}
	if !acc {
		return nil, "", protocol.NewError(protocol.CodeServicePaused, "")
	}
	if item == nil {
		items, err := OrderVisible(ctx, tx, c.Eligibility, p, p.Client, 1)
		if err != nil {
			return nil, "", err
		}
		if len(items) == 0 {
			return nil, "", errNoTask()
		}
		item = items[0]
	} else {
		if lease != "" && strEq(item.HolderClientID, p.ClientID()) {
			err := c.Leases.Check(ctx, tx, item, p, lease, false)
			if err == nil {
				return item, lease, nil
			}
			var pe *protocol.Error
			if !errors.As(err, &pe) || pe.Code != protocol.CodeTaskNotHeld {
				return nil, "", err
			}
		}
		if item.State != protocol.StatePending {
			if item.HolderClientID != nil {
				return nil, "", protocol.NewError(protocol.CodeTaskAlreadyClaimed, "")
			}
			return nil, "", protocol.NewError(protocol.CodeTaskNotClaimable, "")
		}
		ok, err := c.Eligibility.Eligible(ctx, tx, item, p.Client)
		if err != nil {
			return nil, "", err
		}
		if !ok {
			return nil, "", errNotEligible()
		}
	}
	tok, err := c.ApplyClaim(ctx, tx, p, item, in.Resume)
	if err != nil {
		return nil, "", err
	}
	return item, tok, nil
}
