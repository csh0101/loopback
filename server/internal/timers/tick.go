package timers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// 计时器的固定参数。
const (
	// HousekeepInterval 是清理类工作的周期（过期上传与作废成果、过期的 pending 客户端、过期撤销记录、
	// 24 小时前的幂等记录与 agent_events，§18.7 最后一行）。启动时和检测到时间跳变后也立即执行一次。
	HousekeepInterval = 60 * time.Second
	// Remind24After 是 remind24 的等待时长（按墙钟计，§12.2）。
	Remind24After = 24 * time.Hour
	// defaultTick 是 clock.tick_seconds 缺省值（§14.1）。
	defaultTick = 5 * time.Second
)

// errNoop 让没有任何写入的巡检回滚，而不是提交一个空事务（见 recordingTx）。
var errNoop = errors.New("timers: nothing to do")

// stepError 是巡检中某一步的失败。各步在独立的 savepoint 里执行，一步失败不影响其他步骤（§18.7）。
type stepError struct {
	step string
	err  error
}

func (e stepError) Error() string { return "timers: " + e.step + ": " + e.err.Error() }
func (e stepError) Unwrap() error { return e.err }

func newTimers(c *core.Core, d Deps) *Timers {
	t := &Timers{core: c, deps: d, log: slog.Default(), stepErrs: map[string]string{}}
	if d.Presence != nil && c != nil && c.Store != nil {
		if w, ok := c.Store.(store.PresenceWriter); ok {
			d.Presence.mu.Lock()
			if d.Presence.writer == nil {
				d.Presence.writer = w
			}
			d.Presence.mu.Unlock()
		}
	}
	return t
}

// SetLogger 设置巡检失败与时间跳变的日志输出（SPEC §15）；nil 表示丢弃。缺省为 slog.Default()。
func (t *Timers) SetLogger(l *slog.Logger) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if l == nil {
		l = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	t.log = l
}

func (t *Timers) tickInterval() time.Duration {
	if t.core != nil && t.core.Config.ClockTickSeconds > 0 {
		return time.Duration(t.core.Config.ClockTickSeconds) * time.Second
	}
	return defaultTick
}

// run 实现 Run（SPEC §18.1、§18.7）。
func (t *Timers) run(ctx context.Context) error {
	if t.core == nil || t.core.Store == nil {
		return errors.New("timers: 没有可用的存储")
	}
	newTicker := t.newTicker
	if newTicker == nil {
		newTicker = func(d time.Duration) (<-chan time.Time, func()) {
			tk := time.NewTicker(d)
			return tk.C, tk.Stop
		}
	}
	ch, stop := newTicker(t.tickInterval())
	defer stop()
	t.report(ctx, t.tickOnce(ctx, true))
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
			t.report(ctx, t.tickOnce(ctx, false))
		}
	}
}

// tick 实现 Tick：执行一次巡检，返回全部步骤的错误。
func (t *Timers) tick(ctx context.Context, startup bool) error {
	return errors.Join(t.tickOnce(ctx, startup).errs...)
}

// tickResult 是一次巡检的结果：各步骤的错误，以及实际执行过的步骤（清理类步骤每分钟才执行一次）。
type tickResult struct {
	errs []error
	ran  map[string]bool
}

// report 把巡检错误写日志（§15）：同一步骤同样的错误只记一次；只有真正执行过、并且这次成功的步骤才记“恢复”。
// 关闭过程中的取消错误不记。
func (t *Timers) report(ctx context.Context, res tickResult) {
	if ctx.Err() != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	failed := map[string]bool{}
	for _, err := range res.errs {
		step := "tick"
		var se stepError
		if errors.As(err, &se) {
			step = se.step
		}
		if failed[step] {
			continue // 同一步骤的多条错误（例如多个事项）只按第一条记
		}
		failed[step] = true
		msg := err.Error()
		if t.stepErrs[step] != msg {
			t.stepErrs[step] = msg
			t.log.Warn("计时器巡检步骤失败", "step", step, "err", msg)
		}
	}
	for step := range t.stepErrs {
		if res.ran[step] && !failed[step] {
			delete(t.stepErrs, step)
			t.log.Info("计时器巡检步骤恢复", "step", step)
		}
	}
}

// observe 推进清醒时间并返回是否跳变；有 Presence 时与它共用同一份观测（§18.7）。
func (t *Timers) observe(now time.Time, mono time.Duration) bool {
	if p := t.deps.Presence; p != nil {
		return p.observe(now, mono)
	}
	return t.jump.observe(now, mono)
}

// pendingFileDeleter 是成果服务的可选能力（AM-011）：ExpireUploads 在巡检事务里只登记要删的文件，
// 物理删除由 DeletePendingFiles 在登记它们的事务提交之后完成。
type pendingFileDeleter interface {
	DeletePendingFiles(ctx context.Context) error
}

// safely 执行 fn，把 panic 转成错误：计时器调用的其他包出了问题时只让这一步失败，不让服务崩溃。
func safely(fn func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	return fn()
}

// tickOnce 是 §18.7 的一次巡检：
//
//  1. 比较墙钟与单调时钟，判断跳变，累计清醒时间（离线时长只计清醒时间）；
//  2. 在一个写事务里：唤醒到点的搁置（T18 + snooze_due）、remind24、离线通知、通知策略的周期入口
//     （免打扰结束汇总、合并摘要）、到期的保留期清理，以及每分钟一次的清理类工作；
//  3. 事务里没有任何写入时回滚，不推进 event_cursor；
//  4. 事务之后：提交成功时调用成果服务的 DeletePendingFiles 删除它登记的文件（AM-011，回滚或失败时不调用）；
//     事务没有失败时删除待删除表里的文件（§13.4 删除顺序）；把节流后的 last_seen_at 落库。
//
// 每一步在独立的 savepoint 里执行：一步失败只回滚这一步，其余照常提交（失败的步骤下个周期重试）；
// 步骤内部按事项、按客户端再各自隔离，一个事项失败不挡住其他事项。
// 到点判断全部基于当前墙钟重新查询，所以休眠或时间跳变后的第一个周期（不晚于 clock.wake_catchup_seconds）
// 就会补上错过的到点；重复由 collapse_key、reminded_round 与持久化的下次执行时间保证不会发生（§16 F16）。
// startup 为 true 时（Run 的第一次巡检）执行一次保留期清理（§13.4「服务启动时也执行一次」）；没执行成功就在后续周期补上。
func (t *Timers) tickOnce(ctx context.Context, startup bool) tickResult {
	res := tickResult{ran: map[string]bool{"tick": true}}
	if t.core == nil || t.core.Store == nil {
		res.errs = []error{errors.New("timers: 没有可用的存储")}
		return res
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	clk := t.core.Clock
	now, mono := clk.Now(), clk.Mono()
	if t.observe(now, mono) {
		t.log.Info("检测到时间跳变（休眠或系统时间被修改），重新计算所有到点", "wall", protocol.NewTime(now).String())
		t.housekept = false
	}
	if startup {
		t.startupRetention = true
	}
	housekeep := startup || !t.housekept || mono-t.lastHousekeep >= HousekeepInterval || mono < t.lastHousekeep
	firstPresence := !t.presenceSeeded

	var errs []error
	ran := map[string]bool{}
	retentionRan := false
	err := safely(func() error {
		_, err := t.core.Write(ctx, func(wtx store.WriteTx) error {
			errs, ran, retentionRan = nil, map[string]bool{}, false
			rec := newRecordingTx(wtx)
			set, err := loadSettings(rec)
			if err != nil {
				return err
			}
			step := func(name string, fn func(tx store.WriteTx, soft func(error)) error) {
				ran[name] = true
				soft := func(err error) { errs = append(errs, stepError{name, err}) }
				if err := safely(func() error {
					return rec.Savepoint(func(tx store.WriteTx) error { return fn(tx, soft) })
				}); err != nil {
					soft(err)
				}
			}
			step("snooze", func(tx store.WriteTx, soft func(error)) error { return t.wakeSnoozed(ctx, tx, now, soft) })
			step("remind24", func(tx store.WriteTx, soft func(error)) error { return t.remind24(ctx, tx, now, set, soft) })
			if t.deps.Presence != nil {
				step("presence", func(tx store.WriteTx, soft func(error)) error {
					return t.presence(ctx, tx, now, set, firstPresence, soft)
				})
			}
			if t.deps.Notify != nil {
				step("notify", func(tx store.WriteTx, _ func(error)) error { return t.deps.Notify.Tick(ctx, tx, now) })
			}
			step("retention", func(tx store.WriteTx, _ func(error)) error {
				r, err := t.retention(tx, now, t.startupRetention, set)
				if err == nil {
					retentionRan = r
				}
				return err
			})
			if housekeep {
				if t.deps.Artifacts != nil {
					step("uploads", func(tx store.WriteTx, _ func(error)) error { return t.deps.Artifacts.ExpireUploads(ctx, tx, now) })
				}
				step("clients", func(tx store.WriteTx, _ func(error)) error { return t.core.Clients.ExpirePending(ctx, tx, now) })
				step("purge", func(tx store.WriteTx, _ func(error)) error {
					_, err := tx.Purge(store.PurgeSpec{UndoExpiredBefore: now, IdempotencyBefore: now.Add(-24 * time.Hour),
						AgentEventsBefore: now.Add(-24 * time.Hour)})
					return err
				})
			}
			if !rec.wrote() {
				return errNoop
			}
			return nil
		})
		return err
	})
	committed := err == nil
	if err != nil && !errors.Is(err, errNoop) {
		// 整个事务失败（例如磁盘满）：各步的写入都没有生效，下个周期重试；各步骤都不算执行过。
		res.errs = append([]error{stepError{"tick", err}}, errs...)
		return res
	}
	res.errs = errs
	for k := range ran {
		res.ran[k] = true
	}
	if housekeep {
		t.lastHousekeep, t.housekept = mono, true
	}
	if t.deps.Presence != nil && ran["presence"] && !hasStepErr(errs, "presence") {
		t.presenceSeeded = true
	}
	if committed && retentionRan {
		t.startupRetention = false // 启动时的那一次已完成（没成功就在后续周期补上）
	}
	if committed {
		if d, ok := t.deps.Artifacts.(pendingFileDeleter); ok {
			res.ran["artifact_files"] = true
			if err := safely(func() error { return d.DeletePendingFiles(ctx) }); err != nil {
				res.errs = append(res.errs, stepError{"artifact_files", err})
			}
		}
	}
	// 待删除表里的文件（保留期清理登记的，以及之前周期删失败的）：只要本次事务没有失败就处理。
	if housekeep || retentionRan {
		res.ran["files"] = true
		if err := safely(func() error { return t.drainFiles(ctx) }); err != nil {
			res.errs = append(res.errs, stepError{"files", err})
		}
	}
	if p := t.deps.Presence; p != nil {
		res.ran["last_seen"] = true
		if err := safely(func() error { return p.flush(ctx) }); err != nil {
			res.errs = append(res.errs, stepError{"last_seen", err})
		}
	}
	return res
}

func hasStepErr(errs []error, step string) bool {
	for _, err := range errs {
		var se stepError
		if errors.As(err, &se) && se.step == step {
			return true
		}
	}
	return false
}

// ---- 各步骤 ----

// wakeSnoozed 唤醒 snooze.until ≤ now 的事项（§5.3 T18 到点、§18.7）。snooze_due 意图由 P03 的 WakeDue 登记。
// 每个事项单独一个 savepoint：一个失败只回滚它自己，错误经 soft 上报，不挡住其他事项。
func (t *Timers) wakeSnoozed(ctx context.Context, tx store.WriteTx, now time.Time, soft func(error)) error {
	items, err := tx.ListItems(store.ItemQuery{SnoozeDueBefore: now})
	if err != nil {
		return err
	}
	for _, it := range items {
		if err := safely(func() error {
			return tx.Savepoint(func(tx store.WriteTx) error { return t.core.Transitions.WakeDue(ctx, tx, it) })
		}); err != nil {
			soft(fmt.Errorf("%s: %w", it.ID(), err))
		}
	}
	return nil
}

// remind24 对 awaiting_review 满 24 小时（墙钟）、未被搁置、reminded_round < round 的事项登记 remind24 意图，
// 并在同一事务里设 reminded_round = round（§12.2）：意图记录被保留期清理删掉后也不会重复提醒（N-02）。
// notify.remind24 关闭时跳过，不标记。每个事项单独隔离。
func (t *Timers) remind24(ctx context.Context, tx store.WriteTx, now time.Time, set settings, soft func(error)) error {
	if !set.boolean(protocol.SettingNotifyRemind24) {
		return nil
	}
	items, err := tx.ListItems(store.ItemQuery{States: []protocol.State{protocol.StateAwaitingReview}})
	if err != nil {
		return err
	}
	for _, it := range items {
		if it.State != protocol.StateAwaitingReview || it.Snooze != nil || it.RemindedRound >= it.Round ||
			now.Sub(it.StateEnteredAt) < Remind24After {
			continue
		}
		err := safely(func() error {
			return tx.Savepoint(func(tx store.WriteTx) error {
				seq := it.Seq
				if err := t.core.Notifier.Intent(ctx, tx, core.Intent{Category: protocol.NotifyRemind24, ItemSeq: &seq,
					CollapseKey: fmt.Sprintf("remind24:%s:%d", it.ID(), it.Round),
					Title:       "「" + it.Title + "」已完成 24 小时，还在等你验收"}); err != nil {
					return err
				}
				it.RemindedRound = it.Round
				return tx.UpdateItem(it)
			})
		})
		if err != nil {
			soft(fmt.Errorf("%s: %w", it.ID(), err))
		}
	}
	return nil
}

// presence 维护离线时段（§4.1.8、§12.2、§16 F1、§18.7）：
//
//   - 在线：清空 offline_since 与 offline_notified（这一段离线结束）；
//   - 刚离线：offline_since = now，开始新的一段；
//   - 离线的清醒时长 ≥ notify.offline_alert_minutes、这一段还没通知过、并且它持有 in_progress 的事项：
//     登记 blocked 意图（collapse_key offline:<client>:<离线开始时间>），标记 offline_notified。
//
// 离线时段持久化在客户端行上，跨服务重启也是“同一段只通知一次”（N-07）。只改客户端，不改事项（I-4、N-08）。
// 客户端行的变化会广播 client.upserted，App 据此刷新在线状态（§18.7 broadcast presence changes）；
// 本进程第一次巡检时把全部已批准的智能体都登记为有变化，让重启前建立快照的 App 拿到正确的在线状态。
// 每个客户端单独一个 savepoint，一个失败不影响其他客户端。
func (t *Timers) presence(ctx context.Context, tx store.WriteTx, now time.Time, set settings, first bool, soft func(error)) error {
	p := t.deps.Presence
	clients, err := tx.ListClients(store.ClientQuery{States: []protocol.ClientState{protocol.ClientApproved, protocol.ClientPending}})
	if err != nil {
		return err
	}
	alertAfter := time.Duration(set.integer(protocol.SettingNotifyOfflineAlertMin, 30)) * time.Minute
	notifyOn := set.boolean(protocol.SettingNotifyFail)
	keep := map[string]bool{}
	for _, c := range clients {
		keep[c.ID] = true
		if c.Kind != protocol.ClientAgent || c.State != protocol.ClientApproved {
			continue
		}
		p.mu.Lock()
		p.seedLocked(c.ID, c.LastSeenAt, now)
		online := p.onlineLocked(c.ID)
		offlineFor := p.offlineForLocked(c.ID)
		p.mu.Unlock()
		err := safely(func() error {
			return tx.Savepoint(func(tx store.WriteTx) error {
				return t.presenceOne(ctx, tx, c, now, online, offlineFor, alertAfter, notifyOn, first)
			})
		})
		if err != nil {
			soft(fmt.Errorf("%s: %w", c.ID, err))
		}
	}
	p.forgetExcept(keep)
	return nil
}

func (t *Timers) presenceOne(ctx context.Context, tx store.WriteTx, c *store.Client, now time.Time, online bool,
	offlineFor, alertAfter time.Duration, notifyOn, first bool) error {
	changed := false
	if online {
		if c.OfflineSince != nil || c.OfflineNotified {
			c.OfflineSince, c.OfflineNotified = nil, false
			changed = true
		}
	} else {
		if c.OfflineSince == nil {
			since := now
			c.OfflineSince, c.OfflineNotified = &since, false
			changed = true
		}
		if !c.OfflineNotified && notifyOn && offlineFor >= alertAfter {
			items, err := tx.ListItems(store.ItemQuery{HolderClientID: c.ID, States: []protocol.State{protocol.StateInProgress}})
			if err != nil {
				return err
			}
			if len(items) > 0 {
				seq := items[0].Seq
				in := core.Intent{Category: protocol.NotifyBlocked, ItemSeq: &seq,
					CollapseKey: "offline:" + c.ID + ":" + protocol.NewTime(*c.OfflineSince).String(),
					Title:       fmt.Sprintf("%s 已离线 %d 分钟，任务已保留", c.DisplayName, int(offlineFor/time.Minute)),
					Body:        items[0].Title}
				if err := t.core.Notifier.Intent(ctx, tx, in); err != nil {
					return err
				}
				c.OfflineNotified = true
				changed = true
			}
		}
	}
	if changed {
		return tx.UpdateClient(c)
	}
	if first {
		tx.Changes().MarkClient(c.ID)
	}
	return nil
}

// retention 在到期时（或服务启动时）执行保留期清理（§13.4），并在同一事务里把下次执行时间设为下一个本地 03:30。
// 启动时的那一次不会把持久化的下次时间往回挪（时钟回拨后重启，当天已执行过的 03:30 不会再执行一次，D-03）。
func (t *Timers) retention(tx store.WriteTx, now time.Time, force bool, set settings) (bool, error) {
	sched := RetentionSchedule(t.core.Clock.Location())
	due, repair, err := sched.Due(tx, now)
	if err != nil {
		return false, err
	}
	if !due && !force {
		if repair {
			return false, sched.Advance(tx, now)
		}
		return false, nil
	}
	if _, err := tx.Purge(RetentionSpec(now, set.str(protocol.SettingPrivacyRetention, "30d"))); err != nil {
		return false, err
	}
	if !due && !repair {
		if existing, ok, err := sched.NextAt(tx); err == nil && ok && existing.After(sched.Next(now)) {
			// 下次时间仍在将来，保持不变；但要让这次执行算作写入（Purge 可能什么都没删）。
			return true, tx.SetMeta(store.MetaNextRetentionAt, protocol.NewTime(existing).String())
		}
	}
	return true, sched.Advance(tx, now)
}

// RetentionSpec 返回 now 时刻保留期清理的截止时间（SPEC §13.4）：retention 为 privacy.retention
// （7d、30d、90d；forever 或无法识别时不删除已闭环事项）；resolved 提醒与通知意图 7 天、活动记录 30 天、
// 幂等记录与 agent_events 24 小时、过期的撤销记录；通知意图最多保留 1000 条（§12.4）。
// 上传残留由成果服务的 ExpireUploads 清理。
func RetentionSpec(now time.Time, retention string) store.PurgeSpec {
	const day = 24 * time.Hour
	spec := store.PurgeSpec{
		ResolvedBefore:        now.Add(-7 * day),
		EventLogBefore:        now.Add(-30 * day),
		IdempotencyBefore:     now.Add(-day),
		AgentEventsBefore:     now.Add(-day),
		UndoExpiredBefore:     now,
		NotifyIntentsBefore:   now.Add(-7 * day),
		NotifyIntentsKeepLast: 1000,
	}
	switch retention {
	case "7d":
		spec.DoneClosedBefore = now.Add(-7 * day)
	case "30d":
		spec.DoneClosedBefore = now.Add(-30 * day)
	case "90d":
		spec.DoneClosedBefore = now.Add(-90 * day)
	}
	return spec
}

// deletableDirs 是可以删除文件的数据目录子目录：成果文件与上传残留（§13.3）。数据库、备份等一律不碰。
var deletableDirs = []string{"artifacts", "uploads"}

// drainFiles 删除待删除表里的文件，成功（或文件已不存在）后移除登记；失败的下次重试（§13.4 删除顺序）。
// 只删除 <data_dir>/artifacts、<data_dir>/uploads 之内的文件（解析符号链接后判断）；其他路径保留登记、
// 不触碰文件，并记一次日志。
func (t *Timers) drainFiles(ctx context.Context) error {
	dataDir := t.core.Config.Paths.DataDir
	if dataDir == "" {
		return nil
	}
	var paths []string
	if err := t.core.Store.Read(ctx, func(tx store.ReadTx) error {
		var err error
		paths, err = tx.PendingFileDeletions()
		return err
	}); err != nil {
		return err
	}
	if len(paths) == 0 {
		return nil
	}
	roots := deletionRoots(dataDir)
	var done []string
	var errs []error
	for _, p := range paths {
		target, root, gone, err := resolveDeletion(dataDir, roots, p)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if root == "" {
			if t.rejected == nil {
				t.rejected = map[string]bool{}
			}
			if !t.rejected[p] {
				t.rejected[p] = true
				t.log.Warn("待删除文件不在成果或上传目录内，未删除", "path", p)
			}
			continue
		}
		if !gone {
			if err := os.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
				continue
			}
			removeEmptyParents(root, filepath.Dir(target))
		}
		done = append(done, p)
	}
	if len(done) > 0 {
		if _, err := t.core.Store.Write(ctx, func(tx store.WriteTx) error {
			for _, p := range done {
				if err := tx.ClearFileDeletion(p); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// deletionRoots 返回可删除目录的字面路径与解析符号链接后的路径（macOS 的 /var → /private/var 等）。
func deletionRoots(dataDir string) []string {
	bases := []string{filepath.Clean(dataDir)}
	if r, err := filepath.EvalSymlinks(dataDir); err == nil && r != bases[0] {
		bases = append(bases, r)
	}
	var roots []string
	for _, b := range bases {
		for _, d := range deletableDirs {
			roots = append(roots, filepath.Join(b, d))
		}
	}
	return roots
}

// resolveDeletion 把登记的路径（相对路径按 data_dir 解析）规范化、解析上级目录的符号链接，
// 返回实际要删的路径与它所在的可删除目录；root 为空表示不在可删除目录内。gone 表示上级目录已不存在。
func resolveDeletion(dataDir string, roots []string, p string) (target, root string, gone bool, err error) {
	if !filepath.IsAbs(p) {
		p = filepath.Join(dataDir, p)
	}
	p = filepath.Clean(p)
	parent, err := filepath.EvalSymlinks(filepath.Dir(p))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		parent, gone, err = filepath.Dir(p), true, nil
	case err != nil:
		return "", "", false, err
	}
	target = filepath.Join(parent, filepath.Base(p))
	for _, r := range roots {
		if strictlyInside(r, target) {
			return target, r, gone, nil
		}
	}
	return target, "", gone, nil
}

// strictlyInside 报告 p 是否严格位于 dir 之内（两者都已规范化）。
func strictlyInside(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// removeEmptyParents 删除文件后顺带删掉空的上级目录（例如 artifacts/<item>/r<round>），保留可删除目录本身。
// 非空目录 os.Remove 会失败，直接停止。
func removeEmptyParents(root, dir string) {
	for strictlyInside(root, dir) {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

// ---- 用户设置 ----

// settings 是用户设置的只读视图，缺失的键取 §14.2 默认值。
type settings protocol.Settings

func loadSettings(tx store.ReadTx) (settings, error) {
	s, err := tx.Settings()
	if err != nil {
		return nil, err
	}
	out := settings(config.DefaultSettings())
	for k, v := range s {
		out[k] = v
	}
	return out, nil
}

func (s settings) boolean(key string) bool {
	b, ok := s[key].(bool)
	return ok && b
}

func (s settings) str(key, def string) string {
	if v, ok := s[key].(string); ok {
		return v
	}
	return def
}

func (s settings) integer(key string, def int64) int64 {
	switch v := s[key].(type) {
	case int:
		return int64(v)
	case int64:
		return v
	case float64:
		if v >= math.MinInt64 && v <= math.MaxInt64 {
			return int64(v)
		}
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
	}
	return def
}
