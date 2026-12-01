package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func init() { newMutator = func(c *Core) Mutator { return &mutator{c} } }

// mutator 实现 Mutator（SPEC §5.6、§18.2 mutation 分支、§6.2）：
// 在同一个写事务里先按 (client, request_id) 查幂等记录，没有就执行一次业务并写入记录，一起提交。
// 单写入通道保证同一个 key 的并发请求串行执行，后到的那个直接读到先到的结果。
// 记录存在数据库里，所以服务重启后仍能原样重放。
type mutator struct{ c *Core }

// Mutate 执行一次变更（SPEC §18.2）。requestID 为空、或方法不作幂等（clients.register、
// items.reply_source，见 AM-002 P00-20）时，直接执行一次不带幂等的写事务。
// 重放返回已存结果；同一个 request_id 的参数指纹不同时返回 BAD_REQUEST（field=request_id）。
// 只缓存成功结果与 retryable=false 的业务错误（§5.6）；retryable 错误与 Uncached 包装的错误回滚、不缓存。
func (m *mutator) Mutate(ctx context.Context, p Principal, info *protocol.MethodInfo, requestID string,
	rawParams json.RawMessage, fn MutationFunc) (json.RawMessage, error) {
	if info == nil {
		return nil, protocol.NewError(protocol.CodeInternal, "缺少方法信息")
	}
	if fn == nil {
		return nil, protocol.NewError(protocol.CodeInternal, "缺少业务函数")
	}
	if !info.Idempotent || requestID == "" || info.Name == protocol.MethodClientsReissue || info.Name == protocol.MethodFeishuPairingCode {
		return m.run(ctx, fn)
	}
	fingerprint, err := idemParamsFingerprint(rawParams)
	if err != nil {
		return nil, err
	}

	key := p.IdemKey()
	var out json.RawMessage
	var bizErr error // 业务错误已缓存进同一个事务时，提交后再返回给调用方
	_, werr := m.c.Store.Write(ctx, func(tx store.WriteTx) error {
		if p.Role == protocol.RoleAgent || p.Role == protocol.RoleSource {
			// Authentication occurred before joining the writer queue.
			current, err := tx.Client(p.ClientID())
			if errors.Is(err, store.ErrNotFound) {
				return protocol.NewError(protocol.CodeUnauthenticated, "")
			}
			if err != nil {
				return err
			}
			if p.Client == nil || current.State != protocol.ClientApproved || current.Kind != p.Client.Kind ||
				current.CredentialGen != p.Client.CredentialGen || current.TokenHash != p.Client.TokenHash {
				return protocol.NewError(protocol.CodeUnauthenticated, "")
			}
		}
		rec, err := tx.Idempotency(key, requestID)
		switch {
		case err == nil:
			return m.replay(ctx, tx, p, info, rec, fingerprint, &out)
		case errors.Is(err, store.ErrNotFound):
			return m.firstRun(ctx, tx, info, key, requestID, fingerprint, fn, &out, &bizErr)
		default:
			return err
		}
	})
	if werr != nil {
		return nil, werr
	}
	if bizErr != nil {
		return nil, bizErr
	}
	return out, nil
}

// run 执行一次不带幂等的变更（SPEC §18.2）：业务 → 填 cursor → 提交 → PublishCommit（由 store 回调）。
func (m *mutator) run(ctx context.Context, fn MutationFunc) (json.RawMessage, error) {
	var out json.RawMessage
	_, err := m.c.Store.Write(ctx, func(tx store.WriteTx) error {
		res, err := fn(ctx, tx)
		if err != nil {
			return err
		}
		out, err = idemEncodeResult(res, tx.Cursor())
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// firstRun 是第一次见到这个 request_id：在保存点里执行业务，然后写幂等记录（§5.6）。
// 保存点保证“缓存不可重试错误”时业务写入被完整回滚，而幂等记录仍然提交（store.Savepoint 的用途）。
func (m *mutator) firstRun(ctx context.Context, tx store.WriteTx, info *protocol.MethodInfo, key, requestID,
	fingerprint string, fn MutationFunc, out *json.RawMessage, bizErr *error) error {
	var res any
	spErr := tx.Savepoint(func(sp store.WriteTx) error {
		r, err := fn(ctx, sp)
		if err != nil {
			return err
		}
		res = r
		return nil
	})
	if spErr != nil {
		var pe *protocol.Error
		if IsUncached(spErr) || !errors.As(spErr, &pe) || pe.Retryable {
			// 可重试的错误、Uncached 包装的错误、以及非协议错误：整个事务回滚，不缓存（§5.6、§18.3）。
			return spErr
		}
		body, err := json.Marshal(pe)
		if err != nil {
			return err
		}
		if err := tx.PutIdempotency(&store.IdempotencyRecord{ClientKey: key, RequestID: requestID,
			Method: info.Name, ParamsSHA256: fingerprint, Result: body, IsError: true,
			CreatedAt: m.c.Clock.Now()}); err != nil {
			return err
		}
		*bizErr = spErr
		return nil
	}
	body, err := idemEncodeResult(res, tx.Cursor())
	if err != nil {
		return err
	}
	// PutIdempotency 会把 tasks.claim、tasks.track 结果里的 lease 置空后再存（AM-002）。
	if err := tx.PutIdempotency(&store.IdempotencyRecord{ClientKey: key, RequestID: requestID,
		Method: info.Name, ParamsSHA256: fingerprint, Result: body, CreatedAt: m.c.Clock.Now()}); err != nil {
		return err
	}
	*out = body
	return nil
}

// replay 用已存记录回应重放（SPEC §5.6 第 2 步）：方法或参数指纹不一致返回 BAD_REQUEST；
// 缓存的错误原样返回；成功结果原样返回（claim、track 先轮换租约）。
// 返回错误即回滚本次事务（本次没有业务写入）。
func (m *mutator) replay(ctx context.Context, tx store.WriteTx, p Principal, info *protocol.MethodInfo,
	rec *store.IdempotencyRecord, fingerprint string, out *json.RawMessage) error {
	if rec.Method != info.Name || rec.ParamsSHA256 != fingerprint {
		return protocol.BadRequest("request_id", "同一个 request_id 的参数与首次请求不一致")
	}
	if rec.IsError {
		var pe protocol.Error
		if err := json.Unmarshal(rec.Result, &pe); err != nil {
			return err
		}
		return &pe
	}
	if info.Name == protocol.MethodTasksClaim || info.Name == protocol.MethodTasksTrack {
		res, err := m.rotateReplayedLease(ctx, tx, p, rec.Result)
		if err != nil {
			return err
		}
		*out = res
		return nil
	}
	*out = append(json.RawMessage(nil), rec.Result...)
	return nil
}

// rotateReplayedLease 在 tasks.claim、tasks.track 重放时轮换租约（SPEC §5.6，AM-002、AM-008）：
// 已存结果里 lease 为空，这里用 Core.RotateLease 签发新租约（旧租约以 reissued 结束，
// claim_gen 与 version 不变），把新租约写回结果。调用方不再持有时返回 TASK_NOT_HELD。
func (m *mutator) rotateReplayedLease(ctx context.Context, tx store.WriteTx, p Principal,
	stored json.RawMessage) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(stored, &fields); err != nil {
		return nil, err
	}
	var task struct {
		ID string `json:"id"`
	}
	if raw, ok := fields["task"]; ok && len(raw) > 0 {
		if err := json.Unmarshal(raw, &task); err != nil {
			return nil, err
		}
	}
	seq, err := protocol.ParseItemID(task.ID)
	if err != nil {
		return nil, err
	}
	item, err := tx.Item(seq)
	if err != nil {
		return nil, err
	}
	lease, err := m.c.RotateLease(ctx, tx, p, item)
	if err != nil {
		return nil, err
	}
	leaseJSON, err := json.Marshal(lease)
	if err != nil {
		return nil, err
	}
	fields["lease"] = leaseJSON
	return json.Marshal(fields)
}

// idemEncodeResult 填 cursor（MutationResult.SetCursor）并序列化结果（SPEC §6.2）。
func idemEncodeResult(res any, cursor int64) (json.RawMessage, error) {
	if cs, ok := res.(protocol.CursorSetter); ok {
		cs.SetCursor(cursor)
	}
	return json.Marshal(res)
}

// idemParamsFingerprint 是请求参数的指纹：方法名由幂等记录的 method 列单独比较，
// 这里对规范化后的参数算 SHA-256（SPEC §5.6 params_sha256）。
// 规范化 = 解析成 JSON 值再序列化：键顺序、空白不同但语义相同的两次请求得到同一个指纹。
func idemParamsFingerprint(raw json.RawMessage) (string, error) {
	canon, err := idemCanonicalParams(raw)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:]), nil
}

func idemCanonicalParams(raw json.RawMessage) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return []byte("{}"), nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber() // 保留数字原文，避免 float64 往返改变指纹
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return json.Marshal(v)
}
