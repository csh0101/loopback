package rpc

import (
	"context"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// 通知方法 notify.ack（SPEC §6.5.4、§12.4）。业务实现见 internal/notify。

// 字段上限（Implementation-defined）：一次最多确认 notify.IntentMaxRecords 条，编号最长 notifyAckMaxIDLen 字节。
const (
	notifyAckMaxIDs   = 1000
	notifyAckMaxIDLen = 64
)

func init() { RegisterNotify(Default) }

// RegisterNotify 把 notify.ack 登记到 r（SPEC §6.5.4）。生产登记表在 init() 里登记；测试用的新登记表需要自行调用。
func RegisterNotify(r *Registry) {
	RegisterTx(r, protocol.MethodNotifyAck, notifyHandleAck, notifyValidateAck)
}

// notifyValidateAck 是 notify.ack 的权限与字段校验，先于幂等重放与业务（§5.10 第 3、5 级）：只有 UI 可以调用
// （§6.3，服务在分发前已检查，这里兜底）；ids 必填，最多 1000 个，每个是 1–64 字节的字符串。
func notifyValidateAck(env *Env, p *protocol.NotifyAckParams) error {
	if env == nil || env.Principal.Role != protocol.RoleUI {
		return protocol.NewError(protocol.CodeForbidden, "")
	}
	if p.IDs == nil {
		return protocol.BadRequest("ids", "缺少 ids")
	}
	if len(p.IDs) > notifyAckMaxIDs {
		return protocol.BadRequest("ids", "ids 最多 1000 个")
	}
	for _, id := range p.IDs {
		if id == "" || len(id) > notifyAckMaxIDLen {
			return protocol.BadRequest("ids", "ids 中的编号应为 1–64 字节")
		}
	}
	return nil
}

// notifyHandleAck 实现 notify.ack（SPEC §6.5.4、§12.4）：在 Mutator 的写事务里把意图状态改为 acked，结果带 cursor。
// 只有 UI 可以调用（§6.3）；未知或已清理的编号忽略。
func notifyHandleAck(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.NotifyAckParams) (*protocol.MutationResult, error) {
	if env.Services == nil || env.Services.Notify == nil {
		return nil, protocol.NewError(protocol.CodeInternal, "通知策略不可用")
	}
	if err := env.Services.Notify.AckWithResearch(ctx, tx, p.IDs, env.Principal.HasFeature(protocol.FeatureResearch)); err != nil {
		return nil, err
	}
	return &protocol.MutationResult{}, nil
}

// notifyUIConnected 在 snapshot.end 发出后切换推送目标，再汇总离开期间的通知（§12.4）。
// activate 在策略的投递锁内运行，返回前释放订阅表锁。
func notifyUIConnected(ctx context.Context, env *Env, activate func() bool) error {
	if env == nil || env.Services == nil || env.Services.Notify == nil {
		if activate != nil {
			activate()
		}
		return nil
	}
	return env.Services.Notify.ActivateUI(ctx, activate)
}
