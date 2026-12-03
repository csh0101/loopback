package feishu

import (
	"context"
	"encoding/json"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

type feishuMutationParams interface{ RequestKey() string }

func (a *Adapter) feishuMutate(ctx context.Context, method protocol.Method, params feishuMutationParams, apply func(store.WriteTx) error) (*protocol.MutationResult, bool, error) {
	request, err := json.Marshal(params)
	if err != nil {
		return nil, false, err
	}
	var applied bool
	data, err := a.opts.Core.Mutator.Mutate(ctx, core.Principal{Role: protocol.RoleUI}, protocol.LookupMethod(method), params.RequestKey(), request,
		func(_ context.Context, tx store.WriteTx) (any, error) {
			if err := apply(tx); err != nil {
				return nil, err
			}
			applied = true
			return &protocol.MutationResult{}, nil
		})
	if err != nil {
		return nil, false, err
	}
	var result protocol.MutationResult
	if err = json.Unmarshal(data, &result); err != nil {
		return nil, false, err
	}
	return &result, applied, nil
}
