package rpc

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// 客户端注册与审批的方法（SPEC §6.3、§6.5.4 clients.*、§6.8 权限矩阵）。由 P12 实现，业务在 core.Clients。
// 身份与权限（第 2–4 级）由服务在调用 handler 之前完成；这里的 Validate 是第 5 级字段校验，先于任何业务读写。

func init() { RegisterClients(Default) }

// RegisterClients 把 clients.* 的六个方法登记到 r（SPEC §6.3、§6.5.4）。生产登记表在 init() 里登记；测试用的新登记表需要自行调用。
func RegisterClients(r *Registry) {
	RegisterCall(r, protocol.MethodClientsRegister, clientsHandleRegister, clientsValidateRegister)
	RegisterCall(r, protocol.MethodClientsWaitApproval, clientsHandleWaitApproval, clientsValidateWaitApproval)
	RegisterTx(r, protocol.MethodClientsApprove, clientsHandleApprove, clientsValidateID)
	RegisterTx(r, protocol.MethodClientsReject, clientsHandleReject, clientsValidateID)
	RegisterTx(r, protocol.MethodClientsRemove, clientsHandleRemove, clientsValidateID)
	// clients.reissue 自行编排事务：结果里的一次性码不得进入幂等记录（§17.2 只存哈希），见 clientsHandleReissue。
	RegisterCall(r, protocol.MethodClientsReissue, clientsHandleReissue, clientsValidateID)
}

func clientsValidateRegister(_ *Env, p *protocol.ClientsRegisterParams) error {
	return core.ValidateClientsRegister(p)
}

func clientsValidateWaitApproval(_ *Env, p *protocol.ClientsWaitApprovalParams) error {
	return core.ValidateWaitApproval(p)
}

func clientsValidateID(_ *Env, p *protocol.ClientIDParams) error { return core.ValidateClientID(p) }

// clientsHandleRegister 实现 clients.register（SPEC §6.3、AM-002 P00-05/P00-09/P00-22、AM-004）。
// token 匹配的重复注册是只读分支：先在只读事务里判断，命中时不推进 cursor；其余情况在写事务里执行 core.Clients.Register。
// 注册不走 §5.6 的幂等缓存（MethodInfo.Idempotent=false），也不带 request_id。
func clientsHandleRegister(ctx context.Context, env *Env, p *protocol.ClientsRegisterParams) (*protocol.ClientsRegisterResult, error) {
	if peek, ok := env.Core.Clients.(core.RegisterPeeker); ok && env.Token != "" && p.ReissueCode == nil {
		var res *protocol.ClientsRegisterResult
		if err := env.Core.Store.Read(ctx, func(tx store.ReadTx) error {
			r, hit, err := peek.PeekRegister(ctx, tx, env.Token, p)
			if hit {
				res = r
			}
			return err
		}); err != nil {
			return nil, err
		}
		if res != nil {
			return res, nil
		}
	}
	// 带码时必须先在单写通道判定码是否有效。无效码回落到匹配 token 的
	// 只读分支时，撤回预分配的 cursor，保留先前已提交的快照序号。
	var snapshot *protocol.ClientsRegisterResult
	readOnly := errors.New("clients.register: read-only result")
	raw, err := env.Core.Mutator.Mutate(ctx, env.Principal, env.Method, "", env.RawParams,
		func(ctx context.Context, tx store.WriteTx) (any, error) {
			res, err := env.Core.Clients.Register(ctx, tx, env.Token, p)
			if err == nil && res.Token == "" {
				res.Cursor = tx.Cursor() - 1
				snapshot = res
				return nil, readOnly
			}
			return res, err
		})
	if errors.Is(err, readOnly) {
		return snapshot, nil
	}
	if err != nil {
		return nil, err
	}
	var res protocol.ClientsRegisterResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// clientsHandleWaitApproval 实现 clients.wait_approval（SPEC §6.3）：pending、agent、source 身份可调用，
// 阻塞到状态变化或 timeout_s 到期。
func clientsHandleWaitApproval(ctx context.Context, env *Env, p *protocol.ClientsWaitApprovalParams) (*protocol.ClientsWaitApprovalResult, error) {
	return env.Core.Clients.WaitApproval(ctx, env.Principal, p)
}

// clientsHandleApprove 实现 clients.approve（SPEC §6.5.4、§9.6）。仅 ui。
func clientsHandleApprove(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.ClientIDParams) (*protocol.MutationResult, error) {
	if err := env.Core.Clients.Approve(ctx, tx, env.Principal, p.ClientID); err != nil {
		return nil, err
	}
	return &protocol.MutationResult{}, nil
}

// clientsHandleReject 实现 clients.reject（SPEC §6.5.4：也可用于 approved 的客户端，效果等同移除并保留拒绝状态）。仅 ui。
func clientsHandleReject(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.ClientIDParams) (*protocol.MutationResult, error) {
	if err := env.Core.Clients.Reject(ctx, tx, env.Principal, p.ClientID); err != nil {
		return nil, err
	}
	return &protocol.MutationResult{}, nil
}

// clientsHandleRemove 实现 clients.remove（SPEC §6.5.4、§5.3 T23）。仅 ui。
func clientsHandleRemove(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.ClientIDParams) (*protocol.MutationResult, error) {
	if err := env.Core.Clients.Remove(ctx, tx, env.Principal, p.ClientID); err != nil {
		return nil, err
	}
	return &protocol.MutationResult{}, nil
}

// clientsHandleReissue 实现 clients.reissue（SPEC §6.3、§6.5.4、§17.2）。仅 ui。
// 一次性码只能以哈希形式落库，所以这里不把 request_id 交给执行器：结果（含明文码）不进幂等记录。
// 同一个 request_id 重放时会生成新码并作废上一个码，与租约重放时轮换的做法一致（AM-002）。
func clientsHandleReissue(ctx context.Context, env *Env, p *protocol.ClientIDParams) (*protocol.CodeResult, error) {
	raw, err := env.Core.Mutator.Mutate(ctx, env.Principal, env.Method, "", env.RawParams,
		func(ctx context.Context, tx store.WriteTx) (any, error) {
			return env.Core.Clients.Reissue(ctx, tx, env.Principal, p.ClientID)
		})
	if err != nil {
		return nil, err
	}
	var res protocol.CodeResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return &res, nil
}
