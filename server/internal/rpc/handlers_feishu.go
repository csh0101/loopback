package rpc

import (
	"context"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/sources/feishu"
)

func init() { RegisterFeishu(Default) }

// RegisterFeishu registers the Feishu source and outbound reply methods.
func RegisterFeishu(r *Registry) {
	RegisterCall(r, protocol.MethodFeishuConfigure, feishuConfigure)
	RegisterCall(r, protocol.MethodFeishuTest, feishuTest)
	RegisterCall(r, protocol.MethodFeishuPause, feishuPause)
	RegisterCall(r, protocol.MethodFeishuPairingCode, feishuPairingCode)
	RegisterCall(r, protocol.MethodFeishuConfirmOwner, feishuConfirmOwner)
	RegisterCall(r, protocol.MethodFeishuUnbind, feishuUnbind)
	RegisterCall(r, protocol.MethodItemsReplySource, feishuReplySource)
}

func feishuService(env *Env) (*feishu.Adapter, error) {
	if env.Services == nil || env.Services.Feishu == nil {
		return nil, protocol.NewError(protocol.CodeSourceUnavailable, "飞书连接器不可用")
	}
	return env.Services.Feishu, nil
}

func feishuConfigure(ctx context.Context, env *Env, p *protocol.FeishuConfigureParams) (*protocol.MutationResult, error) {
	svc, err := feishuService(env)
	if err != nil {
		return nil, err
	}
	return svc.ConfigureResult(ctx, p)
}

func feishuTest(ctx context.Context, env *Env, _ *protocol.EmptyParams) (*protocol.FeishuTestResult, error) {
	svc, err := feishuService(env)
	if err != nil {
		return nil, err
	}
	return svc.Test(ctx)
}

func feishuPause(ctx context.Context, env *Env, p *protocol.FeishuPauseParams) (*protocol.MutationResult, error) {
	if p.Paused == nil {
		return nil, protocol.BadRequest("paused", "缺少 paused")
	}
	svc, err := feishuService(env)
	if err != nil {
		return nil, err
	}
	return svc.PauseResult(ctx, p)
}

func feishuPairingCode(ctx context.Context, env *Env, _ *protocol.MutationParams) (*protocol.CodeResult, error) {
	svc, err := feishuService(env)
	if err != nil {
		return nil, err
	}
	return svc.PairingCode(ctx)
}

func feishuConfirmOwner(ctx context.Context, env *Env, p *protocol.FeishuConfirmOwnerParams) (*protocol.MutationResult, error) {
	svc, err := feishuService(env)
	if err != nil {
		return nil, err
	}
	return svc.ConfirmOwnerResult(ctx, p)
}

func feishuUnbind(ctx context.Context, env *Env, p *protocol.MutationParams) (*protocol.MutationResult, error) {
	svc, err := feishuService(env)
	if err != nil {
		return nil, err
	}
	return svc.UnbindResult(ctx, p)
}

func feishuReplySource(ctx context.Context, env *Env, p *protocol.ItemsReplySourceParams) (*protocol.ItemsReplySourceResult, error) {
	if env.Services == nil || env.Services.Outbound == nil {
		return nil, protocol.NewError(protocol.CodeSourceUnavailable, "飞书未连接，暂时无法回复")
	}
	return env.Services.Outbound.Reply(ctx, env.Principal, env.RequestID, p)
}
