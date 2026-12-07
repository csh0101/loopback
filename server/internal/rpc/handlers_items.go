package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/platform"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// UI 方法（SPEC §6.5.4、§5.3、§5.7、§10、§13.4、§14.2）：items.*（reply_source、artifact_path 除外）、
// routes.*、service.*、settings.*、data.*、debug.test_item、log.tail。归属见 dispatch.go 的 Owners。

func init() { RegisterItems(Default) }

// LogTailDefault 是 log.tail 不带 limit 时返回的条数；limit 取值 1–500（SPEC §6.5.4）。
const (
	LogTailDefault = 100
	LogTailMax     = 500
)

// DataClearLogPurge 由 cmd/loopbackd 设置为服务日志的 platform.RotatingFile.Purge（SPEC §13.4「日志文件截断为空」）。
// 为 nil 时，data.clear 直接截断 <data_dir>/logs 下的日志文件并删除轮转出的历史文件。
var DataClearLogPurge func() error

// RegisterItems 把 P13 的 UI 方法登记到 r（SPEC §6.5.4）。生产登记表在 init() 里登记；测试用的新登记表需要自行调用。
func RegisterItems(r *Registry) {
	RegisterCall(r, protocol.MethodItemsGet, handleItemsGet, validateItemsGet)
	RegisterCall(r, protocol.MethodItemsArchive, handleItemsArchive, validateItemsArchive)
	RegisterTx(r, protocol.MethodItemsCreate, handleItemsCreate, validateItemFields[protocol.ItemsCreateParams])

	RegisterTx(r, protocol.MethodItemsAssign, undoable(core.UndoAssign,
		func(p *protocol.ItemsAssignParams) string { return p.ItemID },
		func(c *core.Core) transitionFunc[protocol.ItemsAssignParams] { return c.Transitions.Assign }),
		validateItemID(func(p *protocol.ItemsAssignParams) string { return p.ItemID }), validateItemFields[protocol.ItemsAssignParams])
	registerAction(r, protocol.MethodItemsTakeOver, core.UndoTakeOver,
		func(c *core.Core) transitionFunc[protocol.ItemActionParams] { return c.Transitions.TakeOver })
	registerAction(r, protocol.MethodItemsRelease, core.UndoUserRelease,
		func(c *core.Core) transitionFunc[protocol.ItemActionParams] { return c.Transitions.UserRelease })
	registerAction(r, protocol.MethodItemsAccept, core.UndoAccept,
		func(c *core.Core) transitionFunc[protocol.ItemActionParams] { return c.Transitions.Accept })
	registerAction(r, protocol.MethodItemsDismiss, core.UndoDismiss,
		func(c *core.Core) transitionFunc[protocol.ItemActionParams] { return c.Transitions.Dismiss })
	registerAction(r, protocol.MethodItemsWake, core.UndoWake,
		func(c *core.Core) transitionFunc[protocol.ItemActionParams] { return c.Transitions.Wake })
	RegisterTx(r, protocol.MethodItemsReopen, plain(func(c *core.Core) transitionFunc[protocol.ItemActionParams] { return c.Transitions.Reopen }),
		validateItemID(func(p *protocol.ItemActionParams) string { return p.ItemID }), validateItemFields[protocol.ItemActionParams])
	RegisterTx(r, protocol.MethodItemsAnswer, plain(func(c *core.Core) transitionFunc[protocol.ItemsAnswerParams] { return c.Transitions.Answer }),
		validateItemID(func(p *protocol.ItemsAnswerParams) string { return p.ItemID }), validateItemFields[protocol.ItemsAnswerParams])
	RegisterTx(r, protocol.MethodItemsReject, undoable(core.UndoReject,
		func(p *protocol.ItemsRejectParams) string { return p.ItemID },
		func(c *core.Core) transitionFunc[protocol.ItemsRejectParams] { return c.Transitions.Reject }),
		validateItemID(func(p *protocol.ItemsRejectParams) string { return p.ItemID }), validateItemFields[protocol.ItemsRejectParams])
	RegisterTx(r, protocol.MethodItemsSnooze, undoable(core.UndoSnooze,
		func(p *protocol.ItemsSnoozeParams) string { return p.ItemID },
		func(c *core.Core) transitionFunc[protocol.ItemsSnoozeParams] { return c.Transitions.Snooze }),
		validateItemID(func(p *protocol.ItemsSnoozeParams) string { return p.ItemID }), validateItemFields[protocol.ItemsSnoozeParams],
		validateSnooze)
	RegisterTx(r, protocol.MethodItemsUndo, handleItemsUndo, validateUndo)

	RegisterTx(r, protocol.MethodRoutesAdd, handleRoutesAdd, validateRoute)
	RegisterTx(r, protocol.MethodRoutesRemove, handleRoutesRemove, validateRoute)
	RegisterTx(r, protocol.MethodServiceSetAccepting, handleSetAccepting, validateSetAccepting)
	RegisterCall(r, protocol.MethodSettingsGet, handleSettingsGet)
	RegisterTx(r, protocol.MethodSettingsPatch, handleSettingsPatch, validateSettingsPatch)

	RegisterCall(r, protocol.MethodDataExport, handleDataExport, validateDataExport)
	RegisterCall(r, protocol.MethodDataClear, handleDataClear, validateDataClear)
	RegisterCall(r, protocol.MethodDebugTestItem, handleDebugTestItem, validateDebugTestItem)
	RegisterCall(r, protocol.MethodLogTail, handleLogTail, validateLogTail)
}

// ---- 公共 ----

type transitionFunc[P any] func(ctx context.Context, tx store.WriteTx, p core.Principal, in *P) (*store.Item, error)

func needCore(env *Env) error {
	if env.Core == nil || env.Core.Store == nil {
		return protocol.NewError(protocol.CodeStorageUnavailable, "")
	}
	return nil
}

// validateItemFields 复用状态机的第 5 级字段校验（SPEC §5.10，先于幂等重放）。
func validateItemFields[P any](_ *Env, p *P) error { return core.ValidateTransitionParams(p) }

// validateItemID 检查 item_id 的写法（SPEC §4.2 三种写法），不合法时返回 BAD_REQUEST(field=item_id)。
func validateItemID[P any](get func(*P) string) Validator[P] {
	return func(_ *Env, p *P) error {
		if _, err := protocol.ParseItemID(get(p)); err != nil {
			return protocol.BadRequest("item_id", "事项编号不合法")
		}
		return nil
	}
}

func validateSnooze(env *Env, p *protocol.ItemsSnoozeParams) error {
	if env.Core == nil {
		return nil
	}
	return env.Core.ValidateSnooze(p.Option)
}

// undoable 包装可撤销的事项动作（SPEC §5.7、AM-002 P00-04）：动作前取撤销快照，动作后登记，返回 {undo_token, cursor}。
func undoable[P any](action core.UndoAction, itemID func(*P) string, pick func(*core.Core) transitionFunc[P]) func(context.Context, *Env, store.WriteTx, *P) (*protocol.UndoResult, error) {
	return func(ctx context.Context, env *Env, tx store.WriteTx, in *P) (*protocol.UndoResult, error) {
		var draft *core.UndoDraft
		if seq, err := protocol.ParseItemID(itemID(in)); err == nil {
			if _, err := tx.Item(seq); err == nil {
				if draft, err = env.Core.Undo.Snapshot(ctx, tx, action, seq); err != nil {
					return nil, err
				}
			} else if !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
		}
		if _, err := pick(env.Core)(ctx, tx, env.Principal, in); err != nil {
			return nil, err
		}
		res := &protocol.UndoResult{}
		if draft != nil {
			token, err := env.Core.Undo.Record(ctx, tx, draft)
			if err != nil {
				return nil, err
			}
			res.UndoToken = token
		}
		return res, nil
	}
}

// plain 包装不可撤销的事项动作（reopen、answer），返回 {cursor}（AM-002 P00-04）。
func plain[P any](pick func(*core.Core) transitionFunc[P]) func(context.Context, *Env, store.WriteTx, *P) (*protocol.MutationResult, error) {
	return func(ctx context.Context, env *Env, tx store.WriteTx, in *P) (*protocol.MutationResult, error) {
		if _, err := pick(env.Core)(ctx, tx, env.Principal, in); err != nil {
			return nil, err
		}
		return &protocol.MutationResult{}, nil
	}
}

func registerAction(r *Registry, m protocol.Method, action core.UndoAction, pick func(*core.Core) transitionFunc[protocol.ItemActionParams]) {
	get := func(p *protocol.ItemActionParams) string { return p.ItemID }
	RegisterTx(r, m, undoable(action, get, pick), validateItemID(get), validateItemFields[protocol.ItemActionParams])
}

// ---- items.get、items.archive、items.create ----

func validateItemsGet(_ *Env, p *protocol.ItemsGetParams) error {
	if _, err := protocol.ParseItemID(p.ItemID); err != nil {
		return protocol.BadRequest("item_id", "事项编号不合法")
	}
	return nil
}

// handleItemsGet 实现 items.get（SPEC §6.5.4）：返回带完整时间线的 ItemView；不存在时 NOT_FOUND。
func handleItemsGet(ctx context.Context, env *Env, p *protocol.ItemsGetParams) (*protocol.ItemsGetResult, error) {
	if err := needCore(env); err != nil {
		return nil, err
	}
	seq, err := protocol.ParseItemID(p.ItemID)
	if err != nil {
		return nil, protocol.BadRequest("item_id", "事项编号不合法")
	}
	res := &protocol.ItemsGetResult{}
	err = env.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		item, err := tx.Item(seq)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.NewError(protocol.CodeNotFound, "")
		}
		if err != nil {
			return err
		}
		if core.IsResearchItem(item) && !env.Principal.HasFeature(protocol.FeatureResearch) {
			return protocol.NewError(protocol.CodeNotFound, "")
		}
		res.Item, err = env.Core.Views.ItemView(ctx, tx, item, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func validateItemsArchive(_ *Env, p *protocol.ItemsArchiveParams) error {
	return core.ValidateArchiveParams(p)
}

// handleItemsArchive 实现 items.archive（SPEC §6.5.4、§11.6），交给 core.DataLife.Archive。
func handleItemsArchive(ctx context.Context, env *Env, p *protocol.ItemsArchiveParams) (*protocol.ItemsArchiveResult, error) {
	if err := needCore(env); err != nil {
		return nil, err
	}
	var res *protocol.ItemsArchiveResult
	err := env.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		var err error
		if archive, ok := env.Core.DataLife.(interface {
			ArchiveWithResearch(context.Context, store.ReadTx, *protocol.ItemsArchiveParams, bool) (*protocol.ItemsArchiveResult, error)
		}); ok {
			res, err = archive.ArchiveWithResearch(ctx, tx, p, env.Principal.HasFeature(protocol.FeatureResearch))
		} else {
			res, err = env.Core.DataLife.Archive(ctx, tx, p)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if !env.Principal.HasFeature(protocol.FeatureResearch) {
		filtered := res.Items[:0]
		for _, item := range res.Items {
			if item.Research == nil {
				filtered = append(filtered, item)
			}
		}
		res.Items = filtered
	}
	return res, nil
}

// handleItemsCreate 实现 items.create（SPEC §6.5.4、§5.3 T2、T3、T3b、§9.2）。
func handleItemsCreate(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.ItemsCreateParams) (*protocol.ItemsCreateResult, error) {
	item, err := env.Core.Transitions.CreateManual(ctx, tx, env.Principal, p)
	if err != nil {
		return nil, err
	}
	return &protocol.ItemsCreateResult{ItemID: protocol.FormatItemID(item.Seq)}, nil
}

// ---- items.undo ----

func validateUndo(_ *Env, p *protocol.ItemsUndoParams) error {
	if strings.TrimSpace(p.UndoToken) == "" || len(p.UndoToken) > 256 {
		return protocol.BadRequest("undo_token", "缺少 undo_token")
	}
	return nil
}

// handleItemsUndo 实现 items.undo（SPEC §5.7、§18.9）：交给 core.Undo.Apply，返回 {cursor}。
func handleItemsUndo(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.ItemsUndoParams) (*protocol.MutationResult, error) {
	if err := env.Core.Undo.Apply(ctx, tx, env.Principal, p.UndoToken); err != nil {
		return nil, err
	}
	return &protocol.MutationResult{}, nil
}

// ---- routes.*（SPEC §10） ----

func validateRoute(_ *Env, p *protocol.RouteParams) error {
	if strings.TrimSpace(p.SourceID) == "" {
		return protocol.BadRequest("source_id", "缺少 source_id")
	}
	if strings.TrimSpace(p.ClientID) == "" {
		return protocol.BadRequest("client_id", "缺少 client_id")
	}
	return nil
}

// routeTarget 检查路由两端（SPEC §10）：来源不存在或已移除 → NOT_FOUND；来源不可路由 → INVALID_STATE；
// 客户端不存在 → NOT_FOUND；不是已批准的智能体 → NOT_ELIGIBLE。返回来源与智能体的显示名。
func routeTarget(ctx context.Context, env *Env, tx store.ReadTx, r protocol.Route) (string, string, error) {
	src, err := tx.Source(r.SourceID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && src.Status == protocol.SourceRemoved) {
		return "", "", protocol.NewError(protocol.CodeNotFound, "")
	}
	if err != nil {
		return "", "", err
	}
	cl, err := tx.Client(r.ClientID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && cl.State == protocol.ClientRemoved) {
		return "", "", protocol.NewError(protocol.CodeNotFound, "")
	}
	if err != nil {
		return "", "", err
	}
	return src.DisplayName, cl.DisplayName, nil
}

// handleRoutesAdd 实现 routes.add（SPEC §6.5.4、§10）：已存在时不重复添加；返回反向操作的撤销 token（§5.7）。
func handleRoutesAdd(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.RouteParams) (*protocol.UndoResult, error) {
	r := protocol.Route{SourceID: p.SourceID, ClientID: p.ClientID}
	srcName, agentName, err := routeTarget(ctx, env, tx, r)
	if err != nil {
		return nil, err
	}
	src, err := tx.Source(r.SourceID)
	if err != nil {
		return nil, err
	}
	sv, err := env.Core.Views.SourceView(ctx, tx, src)
	if err != nil {
		return nil, err
	}
	if !sv.Routable {
		return nil, protocol.NewError(protocol.CodeInvalidState, "这个来源不能设置路由").WithDetail(protocol.DetailState, sv.Status)
	}
	cl, err := tx.Client(r.ClientID)
	if err != nil {
		return nil, err
	}
	if cl.Kind != protocol.ClientAgent || cl.State != protocol.ClientApproved {
		return nil, protocol.NewError(protocol.CodeNotEligible, "")
	}
	inverse := RouteInverse(r)
	switch err := tx.AddRoute(r); {
	case errors.Is(err, store.ErrDuplicate):
		inverse["noop"] = true // 路由原本就存在：撤销不能把它删掉
	case err != nil:
		return nil, err
	default:
		if err := tx.AppendEventLog(env.Core.Clock.Now(), "路由："+srcName+" → "+agentName); err != nil {
			return nil, err
		}
	}
	token, err := env.Core.Undo.RecordInverse(ctx, tx, core.UndoRouteAdd, inverse)
	if err != nil {
		return nil, err
	}
	return &protocol.UndoResult{UndoToken: token}, nil
}

// handleRoutesRemove 实现 routes.remove（SPEC §6.5.4、§10）：不存在时视为已移除；返回反向操作的撤销 token（§5.7）。
func handleRoutesRemove(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.RouteParams) (*protocol.UndoResult, error) {
	r := protocol.Route{SourceID: p.SourceID, ClientID: p.ClientID}
	srcName, agentName, err := routeTarget(ctx, env, tx, r)
	if err != nil {
		return nil, err
	}
	inverse := RouteInverse(r)
	switch err := tx.RemoveRoute(r); {
	case errors.Is(err, store.ErrNotFound):
		inverse["noop"] = true // 路由原本就不存在：撤销不能凭空建出来
	case err != nil:
		return nil, err
	default:
		if err := tx.AppendEventLog(env.Core.Clock.Now(), "已移除路由："+srcName+" → "+agentName); err != nil {
			return nil, err
		}
	}
	token, err := env.Core.Undo.RecordInverse(ctx, tx, core.UndoRouteRemove, inverse)
	if err != nil {
		return nil, err
	}
	return &protocol.UndoResult{UndoToken: token}, nil
}

// RouteInverse 是路由增删登记给 core.Undo.RecordInverse 的反向操作描述（SPEC §5.7）：
// {"source_id","client_id"}；route_add 的反向是删除这条路由，route_remove 的反向是添加。
// 动作本身没有改变任何东西（重复添加、删除不存在的路由）时另带 "noop": true，撤销时什么都不做。
func RouteInverse(r protocol.Route) protocol.Object {
	return protocol.Object{"source_id": r.SourceID, "client_id": r.ClientID}
}

// ---- service.set_accepting（SPEC §5.4） ----

func validateSetAccepting(_ *Env, p *protocol.ServiceSetAcceptingParams) error {
	if p.Accepting == nil {
		return protocol.BadRequest("accepting", "缺少 accepting")
	}
	return nil
}

// handleSetAccepting 实现 service.set_accepting（SPEC §5.4、§6.5.4）：写入 service.accepting，
// 返回反向操作的撤销 token（inverse 含动作前后值，未改变时带 noop，AM-018）。
func handleSetAccepting(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.ServiceSetAcceptingParams) (*protocol.UndoResult, error) {
	prev, err := core.Accepting(tx)
	if err != nil {
		return nil, err
	}
	if prev != *p.Accepting {
		if err := tx.PutSettings(protocol.Settings{protocol.SettingServiceAccepting: *p.Accepting}); err != nil {
			return nil, err
		}
		tx.Changes().Service = true
		text := "本地任务服务已恢复领取"
		if !*p.Accepting {
			text = "本地任务服务已暂停领取"
		}
		if err := tx.AppendEventLog(env.Core.Clock.Now(), text); err != nil {
			return nil, err
		}
	}
	inverse := protocol.Object{"accepting": prev, "applied": *p.Accepting}
	if prev == *p.Accepting {
		inverse["noop"] = true
	}
	token, err := env.Core.Undo.RecordInverse(ctx, tx, core.UndoSetAccepting, inverse)
	if err != nil {
		return nil, err
	}
	return &protocol.UndoResult{UndoToken: token}, nil
}

// ---- settings.*（SPEC §14.2） ----

// handleSettingsGet 实现 settings.get（SPEC §6.5.4、§14.2）：返回完整的设置（未保存的键取默认值）。
func handleSettingsGet(ctx context.Context, env *Env, _ *protocol.EmptyParams) (*protocol.SettingsResult, error) {
	if err := needCore(env); err != nil {
		return nil, err
	}
	res := &protocol.SettingsResult{}
	if err := env.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		var err error
		res.Settings, err = core.EffectiveSettings(tx)
		return err
	}); err != nil {
		return nil, err
	}
	return res, nil
}

// validateSettingsPatch 是 settings.patch 的第 5 级整体校验（SPEC §14.2、§5.10）：在幂等重放之前执行，不进幂等缓存。
func validateSettingsPatch(env *Env, p *protocol.SettingsPatchParams) error {
	if p.Changes == nil {
		return protocol.BadRequest("changes", "缺少 changes")
	}
	if env.Core == nil || env.Core.Store == nil {
		return nil
	}
	return env.Core.Store.Read(context.Background(), func(tx store.ReadTx) error {
		cur, err := tx.Settings()
		if err != nil {
			return err
		}
		if _, perr := config.ValidateSettings(cur, p.Changes); perr != nil {
			return perr
		}
		return nil
	})
}

// handleSettingsPatch 实现 settings.patch（SPEC §6.5.4、§14.2）：整体校验后只写入值有变化的键，返回完整设置。
// service.accepting 变化时同时登记 ServiceView 变化（§5.4）。
func handleSettingsPatch(ctx context.Context, env *Env, tx store.WriteTx, p *protocol.SettingsPatchParams) (*protocol.SettingsPatchResult, error) {
	stored, err := tx.Settings()
	if err != nil {
		return nil, err
	}
	before, err := core.EffectiveSettings(tx)
	if err != nil {
		return nil, err
	}
	merged, perr := config.ValidateSettings(stored, p.Changes)
	if perr != nil {
		return nil, perr
	}
	changed := protocol.Settings{}
	for k := range p.Changes {
		if v, ok := merged[k]; ok && !settingEqual(before[k], v) {
			changed[k] = v
		}
	}
	if len(changed) > 0 {
		if err := tx.PutSettings(changed); err != nil {
			return nil, err
		}
		if _, ok := changed[protocol.SettingServiceAccepting]; ok {
			tx.Changes().Service = true
		}
	}
	return &protocol.SettingsPatchResult{Settings: merged}, nil
}

func settingEqual(a, b any) bool {
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(ja) == string(jb)
}

// ---- data.*（SPEC §13.4） ----

func validateDataExport(_ *Env, p *protocol.DataExportParams) error {
	if p.Cursor != nil && (*p.Cursor == "" || len(*p.Cursor) > 128) {
		return protocol.BadRequest("cursor", "导出游标不合法")
	}
	return nil
}

// handleDataExport 实现 data.export（SPEC §6.5.4、§13.4）：分片返回导出 JSON 文本，服务不写任何用户路径。
func handleDataExport(ctx context.Context, env *Env, p *protocol.DataExportParams) (*protocol.DataExportResult, error) {
	if err := needCore(env); err != nil {
		return nil, err
	}
	var res *protocol.DataExportResult
	err := env.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		var err error
		res, err = env.Core.DataLife.Export(ctx, tx, p)
		return err
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func validateDataClear(_ *Env, p *protocol.DataClearParams) error {
	if p.Confirm != protocol.DataClearConfirm {
		return protocol.BadRequest("confirm", "confirm 应为 CLEAR")
	}
	return nil
}

// handleDataClear 实现 data.clear（SPEC §6.5.4、§13.4）：在幂等写事务里执行 core.DataLife.Clear，提交后删除成果与上传文件、
// 全部备份、截断日志，再 wal_checkpoint(TRUNCATE) 与 VACUUM；最后断开现有订阅，让 App 重新取快照。
// 提交后的文件清理失败只记日志（待删除表里剩下的文件由下次保留期清理重试），不影响结果。
func handleDataClear(ctx context.Context, env *Env, p *protocol.DataClearParams) (*protocol.MutationResult, error) {
	if err := needCore(env); err != nil {
		return nil, err
	}
	executed := false
	raw, err := env.Core.Mutator.Mutate(ctx, env.Principal, env.Method, env.RequestID, env.RawParams,
		func(ctx context.Context, tx store.WriteTx) (any, error) {
			if err := env.Core.DataLife.Clear(ctx, tx, env.Principal, p); err != nil {
				return nil, err
			}
			executed = true
			return &protocol.MutationResult{}, nil
		})
	if err != nil {
		return nil, err
	}
	res := &protocol.MutationResult{}
	if err := json.Unmarshal(raw, res); err != nil {
		return nil, err
	}
	if !executed {
		// 同一 request_id 的幂等重放：清除早已完成，之后的新数据不能再被删（§5.6）。
		return res, nil
	}
	purge := DataClearLogPurge
	if purge == nil {
		purge = func() error { return truncateLogs(env.Config.Paths.DataDir) }
	}
	if err := core.PostClear(context.WithoutCancel(ctx), env.Core, purge); err != nil {
		slog.Warn("清除提交后清理失败", "err", err)
	}
	hubFor(env.Core).resetAll()
	return res, nil
}

// truncateLogs 截断 <data_dir>/logs 下的当前日志并删除轮转出的历史文件（SPEC §13.4）。
// 服务日志以追加方式打开，截断后后续写入从文件开头继续。
func truncateLogs(dataDir string) error {
	if dataDir == "" {
		return nil
	}
	dir := platform.LogDir(dataDir)
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	d := os.NewFile(uintptr(fd), dir)
	defer d.Close()
	entries, err := d.ReadDir(-1)
	if err != nil {
		return err
	}
	var first error
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			continue
		}
		if name == platform.LogFileName {
			var logFD int
			logFD, err = unix.Openat(fd, name, unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
			if err == nil {
				err = unix.Ftruncate(logFD, 0)
				unix.Close(logFD)
			}
		} else {
			suffix, ok := strings.CutPrefix(name, platform.LogFileName+".")
			n, parseErr := strconv.Atoi(suffix)
			if !ok || parseErr != nil || n < 1 || strconv.Itoa(n) != suffix {
				continue
			}
			err = unix.Unlinkat(fd, name, 0)
		}
		if err != nil && first == nil {
			first = err
		}
	}
	return first
}

// ---- debug.test_item、log.tail ----

func validateDebugTestItem(_ *Env, p *protocol.DebugTestItemParams) error {
	if strings.TrimSpace(p.SourceID) == "" {
		return protocol.BadRequest("source_id", "缺少 source_id")
	}
	return nil
}

// handleDebugTestItem 实现 debug.test_item（SPEC §6.5.4、§10、M-31）：只计算资格，不创建事项。来源不存在时 NOT_FOUND。
func handleDebugTestItem(ctx context.Context, env *Env, p *protocol.DebugTestItemParams) (*protocol.DebugTestItemResult, error) {
	if err := needCore(env); err != nil {
		return nil, err
	}
	var res *protocol.DebugTestItemResult
	err := env.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		src, err := tx.Source(p.SourceID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && src.Status == protocol.SourceRemoved) {
			return protocol.NewError(protocol.CodeNotFound, "")
		}
		if err != nil {
			return err
		}
		res, err = env.Core.Eligibility.TestItem(ctx, tx, p.SourceID)
		return err
	})
	if err != nil {
		return nil, err
	}
	if res.Eligible == nil {
		res.Eligible = protocol.List[protocol.ClientRef]{}
	}
	return res, nil
}

func validateLogTail(_ *Env, p *protocol.LogTailParams) error {
	if p.Limit != nil && (*p.Limit < 1 || *p.Limit > LogTailMax) {
		return protocol.BadRequest("limit", "limit 应为 1–500")
	}
	return nil
}

// handleLogTail 实现 log.tail（SPEC §6.5.4、§15）：最近 limit 条活动记录，按时间升序。
func handleLogTail(ctx context.Context, env *Env, p *protocol.LogTailParams) (*protocol.LogTailResult, error) {
	if err := needCore(env); err != nil {
		return nil, err
	}
	limit := LogTailDefault
	if p.Limit != nil {
		limit = *p.Limit
	}
	res := &protocol.LogTailResult{Lines: protocol.List[protocol.LogLine]{}}
	err := env.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		entries, err := tx.EventLog(limit)
		if err != nil {
			return err
		}
		for _, e := range entries {
			res.Lines = append(res.Lines, logLine(e))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func logLine(e store.EventLogEntry) protocol.LogLine {
	return protocol.LogLine{At: protocol.NewTime(e.At), Text: e.Text}
}
