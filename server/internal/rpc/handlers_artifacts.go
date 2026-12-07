package rpc

import (
	"context"
	"errors"

	"github.com/csh0101/loopback/server/internal/artifacts"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// 成果文件方法 artifacts.begin、artifacts.chunk、artifacts.commit（SPEC §6.5.2）与 items.artifact_path（§6.5.4、
// AM-002 P00-15）。业务实现见 internal/artifacts。

func init() { RegisterArtifacts(Default) }

// RegisterArtifacts 把成果文件方法登记到 r（SPEC §6.5.2、§6.5.4）。生产登记表在 init() 里登记；测试用的新登记表需要自行调用。
func RegisterArtifacts(r *Registry) {
	RegisterTx(r, protocol.MethodArtifactsBegin, handleArtifactsBegin, validateArtifactsBegin)
	RegisterTx(r, protocol.MethodArtifactsChunk, handleArtifactsChunk, validateArtifactsChunk)
	RegisterTx(r, protocol.MethodArtifactsCommit, handleArtifactsCommit, validateArtifactsCommit)
	RegisterCall(r, protocol.MethodItemsArtifactPath, handleItemsArtifactPath, validateItemsArtifactPath)
}

// artifactService 返回注入的成果仓库；没有注入时（不应出现在正常模式）返回 INTERNAL。
func artifactService(env *Env) (*artifacts.Service, error) {
	if env.Services == nil || env.Services.Artifacts == nil || env.Core == nil {
		return nil, protocol.NewError(protocol.CodeInternal, "成果仓库不可用")
	}
	return env.Services.Artifacts, nil
}

func validateArtifactsBegin(_ *Env, p *protocol.ArtifactsBeginParams) error {
	return artifacts.ValidateBegin(p)
}

func validateArtifactsChunk(env *Env, p *protocol.ArtifactsChunkParams) error {
	_, err := artifacts.ValidateChunk(env.Config, p)
	return err
}

func validateArtifactsCommit(_ *Env, p *protocol.ArtifactsCommitParams) error {
	return artifacts.ValidateCommit(p)
}

func validateItemsArtifactPath(_ *Env, p *protocol.ItemsArtifactPathParams) error {
	return artifacts.ValidatePath(p)
}

// handleArtifactsBegin 实现 artifacts.begin（SPEC §6.5.2）。
func handleArtifactsBegin(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.ArtifactsBeginParams) (*protocol.ArtifactsBeginResult, error) {
	svc, err := artifactService(env)
	if err != nil {
		return nil, err
	}
	return svc.Begin(ctx, tx, env.Principal, p)
}

// handleArtifactsChunk 实现 artifacts.chunk（SPEC §6.5.2）。
func handleArtifactsChunk(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.ArtifactsChunkParams) (*protocol.ArtifactsChunkResult, error) {
	svc, err := artifactService(env)
	if err != nil {
		return nil, err
	}
	return svc.Chunk(ctx, tx, env.Principal, p)
}

// handleArtifactsCommit 实现 artifacts.commit（SPEC §6.5.2、§13.3）。
func handleArtifactsCommit(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.ArtifactsCommitParams) (*protocol.ArtifactsCommitResult, error) {
	svc, err := artifactService(env)
	if err != nil {
		return nil, err
	}
	return svc.Commit(ctx, tx, env.Principal, p)
}

// handleItemsArtifactPath 实现 items.artifact_path（SPEC §6.5.4）：只读事务里查成果，返回本地绝对路径与打开策略。
func handleItemsArtifactPath(ctx context.Context, env *Env, p *protocol.ItemsArtifactPathParams) (*protocol.ItemsArtifactPathResult, error) {
	svc, err := artifactService(env)
	if err != nil {
		return nil, err
	}
	var res *protocol.ItemsArtifactPathResult
	err = env.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		artifact, err := tx.Artifact(p.ArtifactID)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.NewError(protocol.CodeNotFound, "")
		}
		if err != nil {
			return err
		}
		item, err := tx.Item(artifact.ItemSeq)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.NewError(protocol.CodeNotFound, "")
		}
		if err != nil {
			return err
		}
		if core.IsResearchItem(item) && !env.Principal.HasFeature(protocol.FeatureResearch) {
			return protocol.NewError(protocol.CodeNotFound, "")
		}
		res, err = svc.Path(ctx, tx, p)
		return err
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}
