package store

import (
	"time"
)

// itemChildTables 是随事项一起删除的表（SPEC §13.4）。
var itemChildTables = []string{"timeline", "exchanges", "submissions", "leases", "artifacts", "uploads", "agent_events"}

// deleteItemsWhere 删除满足条件的事项及其关联记录，文件路径进入待删除表（SPEC §13.4 删除顺序）。
// cond 是针对 items 表的 WHERE 子句（不含 WHERE），返回删除数量。
func (t *writeTx) deleteItemsWhere(cond string, args ...any) (int, error) {
	rows, err := t.q.QueryContext(t.ctx, `SELECT seq FROM items WHERE `+cond+` ORDER BY seq`, args...)
	if err != nil {
		return 0, mapErr(err)
	}
	var seqs []int64
	for rows.Next() {
		var s int64
		if err := rows.Scan(&s); err != nil {
			rows.Close()
			return 0, mapErr(err)
		}
		seqs = append(seqs, s)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, mapErr(err)
	}
	rows.Close()
	if len(seqs) == 0 {
		return 0, nil
	}
	for _, seq := range seqs {
		if it, err := t.Item(seq); err == nil && researchJSONPresent(it) {
			t.changes.MarkResearchItem(seq)
		}
	}
	sub := `item_seq IN (SELECT seq FROM items WHERE ` + cond + `)`
	if err := t.queueItemFiles(`WHERE `+sub, args...); err != nil {
		return 0, err
	}
	for _, tbl := range itemChildTables {
		if _, err := t.q.ExecContext(t.ctx, `DELETE FROM `+tbl+` WHERE `+sub, args...); err != nil {
			return 0, mapErr(err)
		}
	}
	if _, err := t.q.ExecContext(t.ctx, `DELETE FROM items WHERE `+cond, args...); err != nil {
		return 0, mapErr(err)
	}
	for _, s := range seqs {
		delete(t.changes.Items, s)
		t.changes.MarkItemRemoved(s)
	}
	return len(seqs), nil
}

func (t *writeTx) deleteBefore(table, col string, before time.Time) (int, error) {
	if before.IsZero() {
		return 0, nil
	}
	res, err := t.q.ExecContext(t.ctx, `DELETE FROM `+table+` WHERE `+col+` < ?`, fmtTime(before))
	if err != nil {
		return 0, mapErr(err)
	}
	n, err := res.RowsAffected()
	return int(n), mapErr(err)
}

// Purge 按 SPEC §13.4 删除到期数据（保留期清理）。只删除 done 与 resolved 的事项（I-9），
// 成果文件与上传残留的路径写入待删除表，提交后由调用方删除文件。
func (t *writeTx) Purge(spec PurgeSpec) (PurgeResult, error) {
	var r PurgeResult
	var err error
	if !spec.DoneClosedBefore.IsZero() {
		if r.Items, err = t.deleteItemsWhere(`state = 'done' AND closed_at IS NOT NULL AND closed_at < ?`,
			fmtTime(spec.DoneClosedBefore)); err != nil {
			return r, err
		}
	}
	if !spec.ResolvedBefore.IsZero() {
		if r.Resolved, err = t.deleteItemsWhere(`state = 'resolved' AND COALESCE(closed_at, state_entered_at) < ?`,
			fmtTime(spec.ResolvedBefore)); err != nil {
			return r, err
		}
	}
	if r.EventLog, err = t.deleteBefore("event_log", "at", spec.EventLogBefore); err != nil {
		return r, err
	}
	if r.Idempotency, err = t.deleteBefore("idempotency", "created_at", spec.IdempotencyBefore); err != nil {
		return r, err
	}
	if r.AgentEvents, err = t.deleteBefore("agent_events", "at", spec.AgentEventsBefore); err != nil {
		return r, err
	}
	if r.Undo, err = t.deleteBefore("undo", "expires_at", spec.UndoExpiredBefore); err != nil {
		return r, err
	}
	if r.NotifyIntents, err = t.deleteBefore("notify_intents", "created_at", spec.NotifyIntentsBefore); err != nil {
		return r, err
	}
	if spec.NotifyIntentsKeepLast > 0 {
		res, err := t.q.ExecContext(t.ctx, `DELETE FROM notify_intents WHERE id NOT IN
			(SELECT id FROM notify_intents ORDER BY created_at DESC, id DESC LIMIT ?)`, spec.NotifyIntentsKeepLast)
		if err != nil {
			return r, mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return r, mapErr(err)
		}
		r.NotifyIntents += int(n)
	}
	return r, nil
}

// ClearAll 执行 SPEC §13.4「清除全部数据」的数据库部分：删除全部事项及时间线、问答、提交、租约、成果与上传记录
// （文件路径进入待删除表）、通知意图、活动记录、撤销、幂等、agent_events、飞书群索引；
// 保留客户端、来源、路由、设置、Outbound、Meta（含 next_item_seq，§4.2）。
// 提交后调用方还应删除待删除文件、调用 RemoveBackups，再调用 Store.Checkpoint（wal_checkpoint(TRUNCATE) 与 VACUUM）。
func (t *writeTx) ClearAll() error {
	if err := t.ClearResearchData(); err != nil {
		return err
	}
	if _, err := t.deleteItemsWhere(`1`); err != nil {
		return err
	}
	// 没有事项的上传残留（理论上不存在，防御性清理）。
	if err := t.queueItemFiles(`WHERE 1`); err != nil {
		return err
	}
	for _, tbl := range []string{"reserved_item_seqs", "uploads", "artifacts", "notify_intents", "event_log", "undo", "idempotency",
		"agent_events", "feishu_chats"} {
		if _, err := t.q.ExecContext(t.ctx, `DELETE FROM `+tbl); err != nil {
			return mapErr(err)
		}
	}
	t.changes.Log = nil
	t.changes.Notifies = nil
	t.changes.AgentEvents = nil
	return nil
}

// RemoveBackups 删除 dir 下全部迁移备份（SPEC §13.4 清除全部数据「全部备份」）。
func RemoveBackups(dir string) error {
	if err := removeBackupStage(dir); err != nil {
		return err
	}
	return PruneBackups(dir, 0)
}
