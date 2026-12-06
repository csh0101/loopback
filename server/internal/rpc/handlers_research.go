package rpc

import (
	"context"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// AM-041 研究方法。候选不是事项；handler 只做能力、参数和事务编排，业务规则在 core。

func init() { RegisterResearch(Default) }

// RegisterResearch 登记 research.list/launch/ignore 与 folo.pause（AM-041）。
func RegisterResearch(r *Registry) {
	RegisterCall(r, protocol.MethodResearchList, handleResearchList)
	RegisterTx(r, protocol.MethodResearchLaunch, handleResearchLaunch, validateResearchLaunch)
	RegisterTx(r, protocol.MethodResearchIgnore, handleResearchIgnore, validateResearchIgnore)
	RegisterTx(r, protocol.MethodFoloPause, handleFoloPause, validateFoloPause)
}

func requireResearchFeature(env *Env) error {
	if env == nil || !env.Principal.HasFeature(protocol.FeatureResearch) {
		return protocol.NewError(protocol.CodeMethodNotFound, "")
	}
	return nil
}

func validateResearchLaunch(env *Env, p *protocol.ResearchLaunchParams) error {
	if err := requireResearchFeature(env); err != nil {
		return err
	}
	return core.ValidateResearchLaunchParams(p)
}

func validateResearchIgnore(env *Env, p *protocol.ResearchIgnoreParams) error {
	if err := requireResearchFeature(env); err != nil {
		return err
	}
	return core.ValidateResearchIgnoreParams(p)
}

func validateFoloPause(env *Env, p *protocol.FoloPauseParams) error {
	if err := requireResearchFeature(env); err != nil {
		return err
	}
	if p == nil || p.Paused == nil {
		return protocol.BadRequest("paused", "缺少 paused")
	}
	return nil
}

func handleResearchList(ctx context.Context, env *Env, p *protocol.ResearchListParams) (*protocol.ResearchListResult, error) {
	if err := requireResearchFeature(env); err != nil {
		return nil, err
	}
	if err := needCore(env); err != nil {
		return nil, err
	}
	var res *protocol.ResearchListResult
	if err := env.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		var err error
		res, err = env.Core.Research.List(ctx, tx, env.Principal, p)
		return err
	}); err != nil {
		return nil, err
	}
	return res, nil
}

func handleResearchLaunch(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.ResearchLaunchParams) (*protocol.ResearchLaunchResult, error) {
	if err := requireResearchFeature(env); err != nil {
		return nil, err
	}
	item, err := env.Core.Transitions.LaunchResearch(ctx, tx, env.Principal, p)
	if err != nil {
		return nil, err
	}
	return &protocol.ResearchLaunchResult{ItemID: item.ID()}, nil
}

func handleResearchIgnore(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.ResearchIgnoreParams) (*protocol.MutationResult, error) {
	if err := requireResearchFeature(env); err != nil {
		return nil, err
	}
	if err := env.Core.Transitions.IgnoreResearch(ctx, tx, env.Principal, p); err != nil {
		return nil, err
	}
	return &protocol.MutationResult{}, nil
}

func handleFoloPause(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.FoloPauseParams) (*protocol.MutationResult, error) {
	if err := requireResearchFeature(env); err != nil {
		return nil, err
	}
	if err := env.Core.Research.Pause(ctx, tx, env.Principal, p); err != nil {
		return nil, err
	}
	return &protocol.MutationResult{}, nil
}
