package rpc

import (
	"context"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// 来源方法 items.push、sources.report、sources.pause、sources.remove（SPEC §6.5.3、§6.5.4、§6.3、§9.3）。
// 业务实现见 core.Sources（P14）；权限由方法表的角色（items.push、sources.report 只有 source；
// sources.pause、sources.remove 只有 ui）在鉴权阶段检查，core 里再按 §6.3 复核一次。

func init() { RegisterSources(Default) }

// RegisterSources 把来源方法登记到 r（SPEC §6.5.3、§6.5.4）。生产登记表在 init() 里登记；测试用的新登记表需要自行调用。
func RegisterSources(r *Registry) {
	RegisterTx(r, protocol.MethodItemsPush, handleSourcesPush, validateSourcesPush)
	RegisterTx(r, protocol.MethodSourcesReport, handleSourcesReport, validateSourcesReport)
	RegisterTx(r, protocol.MethodSourcesPause, handleSourcesPause, validateSourcesPause)
	RegisterTx(r, protocol.MethodSourcesRemove, handleSourcesRemove, validateSourcesRemove)
}

// sourcesService 返回来源实现；降级模式下没有 Core 时返回 INTERNAL（正常模式不会出现）。
func sourcesService(env *Env) (core.Sources, error) {
	if env.Core == nil || env.Core.Sources == nil {
		return nil, protocol.NewError(protocol.CodeInternal, "来源服务不可用")
	}
	return env.Core.Sources, nil
}

// 字段校验在业务与幂等之前（SPEC §5.10 第 5 级）。

func validateSourcesPush(_ *Env, p *protocol.ItemsPushParams) error {
	return core.ValidateSourcesPush(p)
}

func validateSourcesReport(_ *Env, p *protocol.SourcesReportParams) error {
	return core.ValidateSourcesReport(p)
}

func validateSourcesPause(_ *Env, p *protocol.SourcesPauseParams) error {
	return core.ValidateSourcesPause(p)
}

func validateSourcesRemove(_ *Env, p *protocol.SourceIDParams) error {
	return core.ValidateSourcesRemove(p)
}

// handleSourcesPush 实现 items.push（SPEC §6.5.3、§9.3）：去重、信任、指派、三种 kind、暂停检查都在 core.Sources.Push。
func handleSourcesPush(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.ItemsPushParams) (*protocol.ItemsPushResult, error) {
	svc, err := sourcesService(env)
	if err != nil {
		return nil, err
	}
	return svc.Push(ctx, tx, env.Principal, p)
}

// handleSourcesReport 实现 sources.report（SPEC §6.5.3、§9.6）：三种状态与提醒的产生、解决。
func handleSourcesReport(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.SourcesReportParams) (*protocol.MutationResult, error) {
	svc, err := sourcesService(env)
	if err != nil {
		return nil, err
	}
	if err := svc.Report(ctx, tx, env.Principal, p); err != nil {
		return nil, err
	}
	return &protocol.MutationResult{}, nil
}

// handleSourcesPause 实现 sources.pause（SPEC §6.5.4、§9.3）：暂停或恢复命令行来源。
func handleSourcesPause(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.SourcesPauseParams) (*protocol.MutationResult, error) {
	svc, err := sourcesService(env)
	if err != nil {
		return nil, err
	}
	if err := svc.Pause(ctx, tx, env.Principal, p); err != nil {
		return nil, err
	}
	return &protocol.MutationResult{}, nil
}

// handleSourcesRemove 实现 sources.remove（SPEC §6.5.4、§9.3）：移除来源，即移除对应的客户端记录。
func handleSourcesRemove(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.SourceIDParams) (*protocol.MutationResult, error) {
	svc, err := sourcesService(env)
	if err != nil {
		return nil, err
	}
	if err := svc.Remove(ctx, tx, env.Principal, p); err != nil {
		return nil, err
	}
	return &protocol.MutationResult{}, nil
}
