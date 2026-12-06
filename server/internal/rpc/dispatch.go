package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// TxFunc 是普通变更方法的 handler：在 Mutator 提供的写事务里执行（SPEC §18.2 mutation 分支）。
// 返回的 result 嵌入 protocol.MutationResult；cursor 由执行器填写。错误用 *protocol.Error。
type TxFunc func(ctx context.Context, env *Env, tx store.WriteTx, params any) (any, error)

// CallFunc 是只读方法、阻塞方法（tasks.wait、clients.wait_approval）以及需要自行编排事务的变更方法
// （带 wait_s 的 tasks.claim、items.reply_source 的两阶段）的 handler。它自己决定是否调用 env.Core.Mutator。
type CallFunc func(ctx context.Context, env *Env, params any) (any, error)

// StreamFunc 是 subscribe 的 handler：服务先回 ok 信封，再由它持续写事件直到 ctx 结束或出错（§6.6）。
type StreamFunc func(ctx context.Context, env *Env, params any, sink EventSink) error

// ValidateFunc 是字段级参数校验（§5.10 第 5 级）：在幂等重放（第 6 级）和事务之前执行，结果不进幂等缓存。
// 返回 BAD_REQUEST 且 details.field 指明字段。
type ValidateFunc func(env *Env, params any) error

// Handler 是一个方法的实现，Tx、Call、Stream 恰好设置一个；Validate 可选。
type Handler struct {
	Tx       TxFunc
	Call     CallFunc
	Stream   StreamFunc
	Validate ValidateFunc
}

// Registry 是方法到 handler 的登记表。
type Registry struct {
	mu       sync.RWMutex
	handlers map[protocol.Method]Handler
}

// NewRegistry 返回空登记表（测试用）。
func NewRegistry() *Registry { return &Registry{handlers: map[protocol.Method]Handler{}} }

// Default 是生产使用的登记表；handler 文件在 init() 里登记。
var Default = NewRegistry()

// Register 登记 handler。方法未知、重复登记或 handler 形态不对时 panic（启动即暴露错误）。
func (r *Registry) Register(m protocol.Method, h Handler) {
	n := 0
	for _, set := range []bool{h.Tx != nil, h.Call != nil, h.Stream != nil} {
		if set {
			n++
		}
	}
	info := protocol.LookupMethod(m)
	if info == nil || n != 1 {
		panic(fmt.Sprintf("rpc: bad registration for %q", m))
	}
	if h.Tx != nil && !info.Mutation {
		panic(fmt.Sprintf("rpc: %q is not a mutation", m))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.handlers[m]; dup {
		panic(fmt.Sprintf("rpc: %q registered twice", m))
	}
	r.handlers[m] = h
}

// Lookup 返回已登记的 handler。
func (r *Registry) Lookup(m protocol.Method) (Handler, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	h, ok := r.handlers[m]
	return h, ok
}

// Unregistered 返回 protocol.Methods 中尚未登记的方法（完整实现后应为空）。
func (r *Registry) Unregistered() []protocol.Method {
	var out []protocol.Method
	for _, mi := range protocol.Methods {
		if _, ok := r.Lookup(mi.Name); !ok {
			out = append(out, mi.Name)
		}
	}
	return out
}

// Validator 是强类型的字段级校验（见 ValidateFunc）。
type Validator[P any] func(env *Env, p *P) error

func toValidate[P any](v []Validator[P]) ValidateFunc {
	if len(v) == 0 {
		return nil
	}
	return func(env *Env, params any) error {
		for _, f := range v {
			if err := f(env, params.(*P)); err != nil {
				return err
			}
		}
		return nil
	}
}

// Catch signature drift at registration, before the first request reaches a type assertion.
func checkTypes[P, R any](m protocol.Method) {
	info := protocol.LookupMethod(m)
	if info == nil {
		panic(fmt.Sprintf("rpc: unknown method %q", m))
	}
	_, paramsOK := info.NewParams().(*P)
	_, resultOK := info.NewResult().(*R)
	if !paramsOK || !resultOK {
		panic(fmt.Sprintf("rpc: wrong signature for %q", m))
	}
}

// RegisterTx 以强类型登记普通变更方法到 r；validate 可选（§5.10 第 5 级，先于幂等重放）。
func RegisterTx[P, R any](r *Registry, m protocol.Method, fn func(ctx context.Context, env *Env, tx store.WriteTx, p *P) (*R, error), validate ...Validator[P]) {
	checkTypes[P, R](m)
	r.Register(m, Handler{Validate: toValidate(validate), Tx: func(ctx context.Context, env *Env, tx store.WriteTx, params any) (any, error) {
		return fn(ctx, env, tx, params.(*P))
	}})
}

// RegisterCall 以强类型登记只读、阻塞或自行编排的方法到 r；validate 可选。
func RegisterCall[P, R any](r *Registry, m protocol.Method, fn func(ctx context.Context, env *Env, p *P) (*R, error), validate ...Validator[P]) {
	checkTypes[P, R](m)
	r.Register(m, Handler{Validate: toValidate(validate), Call: func(ctx context.Context, env *Env, params any) (any, error) {
		return fn(ctx, env, params.(*P))
	}})
}

// RegisterStream 以强类型登记 subscribe 到 r；validate 可选。
func RegisterStream[P any](r *Registry, m protocol.Method, fn func(ctx context.Context, env *Env, p *P, sink EventSink) error, validate ...Validator[P]) {
	if m != protocol.MethodSubscribe {
		panic(fmt.Sprintf("rpc: %q is not a stream", m))
	}
	checkTypes[P, protocol.SubscribeResult](m)
	r.Register(m, Handler{Validate: toValidate(validate), Stream: func(ctx context.Context, env *Env, params any, sink EventSink) error {
		return fn(ctx, env, params.(*P), sink)
	}})
}

// DecodeParams 按方法解析 params（缺省视为 {}），返回 *P 形式的值与 request_id。
// 解析失败返回 BAD_REQUEST（§5.10 第 5 级的语法部分；字段级校验由 handler 完成）。
func DecodeParams(info *protocol.MethodInfo, raw json.RawMessage) (params any, requestID string, err error) {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	params = info.NewParams()
	if err := protocol.DecodeWire(raw, params); err != nil {
		return nil, "", err
	}
	if p, ok := params.(interface{ RequestKey() string }); ok {
		requestID = p.RequestKey()
	}
	if info.Name == protocol.MethodItemsReplySource && requestID == "" {
		return nil, "", protocol.BadRequest("request_id", "回复来源需要 request_id")
	}
	return params, requestID, nil
}

// Dispatch 先执行 Validate（第 5 级字段校验），再执行 Tx 或 Call 类 handler 并返回序列化的 result（SPEC §18.2 第 6–14 级与业务部分）。
// 调用前，服务已完成帧、信封、身份、权限、限速检查（第 1–4 级），并填好 env（含 RequestID）。
// Tx 类经 env.Core.Mutator 执行（同事务幂等）。Stream 类由服务自己处理，这里返回 INTERNAL。
func (r *Registry) Dispatch(ctx context.Context, env *Env, params any, raw json.RawMessage) (json.RawMessage, error) {
	h, ok := r.Lookup(env.Method.Name)
	if !ok {
		return nil, protocol.ErrNotImplemented(string(env.Method.Name))
	}
	if h.Validate != nil {
		if err := h.Validate(env, params); err != nil {
			return nil, err
		}
	}
	env.RawParams = raw
	switch {
	case h.Tx != nil:
		return env.Core.Mutator.Mutate(ctx, env.Principal, env.Method, env.RequestID, raw,
			func(ctx context.Context, tx store.WriteTx) (any, error) { return h.Tx(ctx, env, tx, params) })
	case h.Call != nil:
		res, err := h.Call(ctx, env, params)
		if err != nil {
			return nil, err
		}
		return json.Marshal(res)
	default:
		return nil, protocol.NewError(protocol.CodeInternal, "stream handler dispatched as call")
	}
}

// ToProtocolError 把 handler 返回的错误折算为协议错误（SPEC §6.8）：*protocol.Error 原样；
// store.ErrFull → STORAGE_FULL（§16 F9）；其余 → INTERNAL（详情只进日志）。
func ToProtocolError(err error) *protocol.Error {
	var pe *protocol.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &pe):
		return pe
	case errors.Is(err, store.ErrFull):
		return protocol.NewError(protocol.CodeStorageFull, "")
	default:
		return protocol.NewError(protocol.CodeInternal, "")
	}
}

// Owners 是方法登记表的冻结归属：每个方法由哪个包的哪个文件实现（PACKAGES.json 的 owns）。
var Owners = map[protocol.Method]string{
	// §6.5.5 Common、§6.3
	protocol.MethodHello:               "internal/rpc/handlers_common.go (P02)",
	protocol.MethodStatus:              "internal/rpc/handlers_common.go (P02)",
	protocol.MethodClientsRegister:     "internal/rpc/handlers_clients.go (P12) → core.Clients.Register",
	protocol.MethodClientsWaitApproval: "internal/rpc/handlers_clients.go (P12) → core.Clients.WaitApproval",
	// §6.5.1 Agent
	protocol.MethodTasksList:       "internal/rpc/handlers_tasks.go (P07) → core.Eligibility/Visibility/Views",
	protocol.MethodTasksClaim:      "internal/rpc/handlers_tasks.go (P07) → core.Claims.ClaimOnce + core.Waits.WaitClaimable",
	protocol.MethodTasksWait:       "internal/rpc/handlers_tasks.go (P07) → core.Waits.Wait",
	protocol.MethodTasksGet:        "internal/rpc/handlers_tasks.go (P07) → core.Visibility.GetVisible",
	protocol.MethodTasksPlan:       "internal/rpc/handlers_tasks.go (P07) → core.Transitions.Plan (P03)",
	protocol.MethodTasksProgress:   "internal/rpc/handlers_tasks.go (P07) → core.Transitions.Progress (P03)",
	protocol.MethodTasksUpdate:     "internal/rpc/handlers_tasks.go (P07) → core.Transitions.Update (P03)",
	protocol.MethodTasksAsk:        "internal/rpc/handlers_tasks.go (P07) → core.Transitions.Ask (P03)",
	protocol.MethodTasksSubmit:     "internal/rpc/handlers_tasks.go (P07) → core.Transitions.Submit (P03)",
	protocol.MethodTasksRelease:    "internal/rpc/handlers_tasks.go (P07) → core.Transitions.AgentRelease (P03)",
	protocol.MethodTasksTrack:      "internal/rpc/handlers_tasks.go (P07) → core.Transitions.Track (P03)",
	protocol.MethodAgentsHeartbeat: "internal/rpc/handlers_tasks.go (P07) → core.Presence.Touch",
	// §6.5.2 Artifacts
	protocol.MethodArtifactsBegin:  "internal/rpc/handlers_artifacts.go (P09) → internal/artifacts",
	protocol.MethodArtifactsChunk:  "internal/rpc/handlers_artifacts.go (P09) → internal/artifacts",
	protocol.MethodArtifactsCommit: "internal/rpc/handlers_artifacts.go (P09) → internal/artifacts",
	// §6.5.3 Source
	protocol.MethodItemsPush:     "internal/rpc/handlers_sources.go (P14) → core.Sources.Push",
	protocol.MethodSourcesReport: "internal/rpc/handlers_sources.go (P14) → core.Sources.Report",
	// §6.5.4 UI
	protocol.MethodSubscribe:           "internal/rpc/subscribe.go (P13)",
	protocol.MethodNotifyAck:           "internal/rpc/handlers_notify.go (P11) → internal/notify",
	protocol.MethodItemsGet:            "internal/rpc/handlers_items.go (P13) → core.Views.ItemView",
	protocol.MethodItemsArchive:        "internal/rpc/handlers_items.go (P13) → core.DataLife.Archive",
	protocol.MethodItemsCreate:         "internal/rpc/handlers_items.go (P13) → core.Transitions.CreateManual (P03)",
	protocol.MethodItemsAssign:         "internal/rpc/handlers_items.go (P13) → core.Transitions.Assign + core.Undo",
	protocol.MethodItemsTakeOver:       "internal/rpc/handlers_items.go (P13) → core.Transitions.TakeOver + core.Undo",
	protocol.MethodItemsRelease:        "internal/rpc/handlers_items.go (P13) → core.Transitions.UserRelease + core.Undo",
	protocol.MethodItemsAccept:         "internal/rpc/handlers_items.go (P13) → core.Transitions.Accept + core.Undo",
	protocol.MethodItemsDismiss:        "internal/rpc/handlers_items.go (P13) → core.Transitions.Dismiss + core.Undo",
	protocol.MethodItemsWake:           "internal/rpc/handlers_items.go (P13) → core.Transitions.Wake + core.Undo",
	protocol.MethodItemsReopen:         "internal/rpc/handlers_items.go (P13) → core.Transitions.Reopen",
	protocol.MethodItemsAnswer:         "internal/rpc/handlers_items.go (P13) → core.Transitions.Answer",
	protocol.MethodItemsReject:         "internal/rpc/handlers_items.go (P13) → core.Transitions.Reject + core.Undo",
	protocol.MethodItemsSnooze:         "internal/rpc/handlers_items.go (P13) → core.Transitions.Snooze + core.Undo",
	protocol.MethodItemsUndo:           "internal/rpc/handlers_items.go (P13) → core.Undo.Apply (P08)",
	protocol.MethodItemsReplySource:    "internal/rpc/handlers_feishu.go (P16) → internal/outbound",
	protocol.MethodItemsArtifactPath:   "internal/rpc/handlers_artifacts.go (P09) → internal/artifacts",
	protocol.MethodClientsApprove:      "internal/rpc/handlers_clients.go (P12) → core.Clients.Approve",
	protocol.MethodClientsReject:       "internal/rpc/handlers_clients.go (P12) → core.Clients.Reject",
	protocol.MethodClientsRemove:       "internal/rpc/handlers_clients.go (P12) → core.Clients.Remove",
	protocol.MethodClientsReissue:      "internal/rpc/handlers_clients.go (P12) → core.Clients.Reissue",
	protocol.MethodRoutesAdd:           "internal/rpc/handlers_items.go (P13) → store + core.Undo.RecordInverse",
	protocol.MethodRoutesRemove:        "internal/rpc/handlers_items.go (P13) → store + core.Undo.RecordInverse",
	protocol.MethodServiceSetAccepting: "internal/rpc/handlers_items.go (P13) → store + core.Undo.RecordInverse",
	protocol.MethodSettingsGet:         "internal/rpc/handlers_items.go (P13)",
	protocol.MethodSettingsPatch:       "internal/rpc/handlers_items.go (P13) → config.ValidateSettings (P04)",
	protocol.MethodFeishuConfigure:     "internal/rpc/handlers_feishu.go (P16) → internal/sources/feishu",
	protocol.MethodFeishuTest:          "internal/rpc/handlers_feishu.go (P16) → internal/sources/feishu",
	protocol.MethodFeishuPause:         "internal/rpc/handlers_feishu.go (P16) → internal/sources/feishu",
	protocol.MethodFeishuPairingCode:   "internal/rpc/handlers_feishu.go (P16) → internal/sources/feishu",
	protocol.MethodFeishuConfirmOwner:  "internal/rpc/handlers_feishu.go (P16) → internal/sources/feishu",
	protocol.MethodFeishuUnbind:        "internal/rpc/handlers_feishu.go (P16) → internal/sources/feishu",
	protocol.MethodSourcesPause:        "internal/rpc/handlers_sources.go (P14) → core.Sources.Pause",
	protocol.MethodSourcesRemove:       "internal/rpc/handlers_sources.go (P14) → core.Sources.Remove",
	protocol.MethodDataExport:          "internal/rpc/handlers_items.go (P13) → core.DataLife.Export",
	protocol.MethodDataClear:           "internal/rpc/handlers_items.go (P13) → core.DataLife.Clear",
	protocol.MethodDebugTestItem:       "internal/rpc/handlers_items.go (P13) → core.Eligibility.TestItem (P07)",
	protocol.MethodLogTail:             "internal/rpc/handlers_items.go (P13)",
	protocol.MethodResearchList:        "internal/rpc/handlers_research.go (W1 F2; W0 只登记归属)",
	protocol.MethodResearchLaunch:      "internal/rpc/handlers_research.go (W1 F2; W0 只登记归属)",
	protocol.MethodResearchIgnore:      "internal/rpc/handlers_research.go (W1 F2; W0 只登记归属)",
	protocol.MethodFoloPause:           "internal/rpc/handlers_research.go (W1 F3; W0 只登记归属)",
}

// OwnersMissing 返回 protocol.Methods 中没有归属的方法，以及 Owners 中多余的方法（应都为空）。
func OwnersMissing() (missing, extra []protocol.Method) {
	known := map[protocol.Method]bool{}
	for _, mi := range protocol.Methods {
		known[mi.Name] = true
		if _, ok := Owners[mi.Name]; !ok {
			missing = append(missing, mi.Name)
		}
	}
	for m := range Owners {
		if !known[m] {
			extra = append(extra, m)
		}
	}
	sort.Slice(extra, func(i, j int) bool { return extra[i] < extra[j] })
	return missing, extra
}
