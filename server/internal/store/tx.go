package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
)

// ErrClosed：Store 已关闭。
var ErrClosed = errClosed

// querier 是 *sql.Conn 与 *sql.Tx 的公共部分。
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// txq 是事务内执行语句的接口。QueryRowContext 返回 scanner，以便写事务失效后（§16 F9）直接报告失效原因。
type txq interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) scanner
}

// plainQ 把 *sql.Tx 适配为 txq（只读事务）。
type plainQ struct{ q querier }

func (p plainQ) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return p.q.ExecContext(ctx, query, args...)
}

func (p plainQ) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return p.q.QueryContext(ctx, query, args...)
}

func (p plainQ) QueryRowContext(ctx context.Context, query string, args ...any) scanner {
	return p.q.QueryRowContext(ctx, query, args...)
}

// readTx 实现 ReadTx（SPEC §13.1）。在 Write 中它跑在写连接上，能读到本事务尚未提交的写入。
type readTx struct {
	ctx    context.Context
	q      txq
	cursor int64
}

var _ ReadTx = (*readTx)(nil)

// writeTx 实现 WriteTx（SPEC §5 第 1–7 步）。
type writeTx struct {
	readTx
	s       *sqlStore
	changes ChangeSet
	spDepth int
	// poison 非 nil 表示事务已被 SQLite 整体回滚或状态不明（§16 F9），之后不再执行任何语句，Write 返回它。
	poison error
}

// observe 记录语句错误；会导致整个事务回滚的错误让事务失效。
func (t *writeTx) observe(err error) {
	if t.poison == nil && txFatal(err) {
		t.poison = mapErr(err)
	}
}

// failure 返回 Write 应报告的错误：事务已失效时优先报告失效原因（例如 ErrFull），否则原样返回 err。
func (t *writeTx) failure(err error) error {
	t.observe(err)
	if t.poison != nil {
		return t.poison
	}
	return err
}

var _ WriteTx = (*writeTx)(nil)

// ---- 编解码辅助 ----

func fmtTime(t time.Time) string { return t.UTC().Format(protocol.TimeLayout) }

func timeArg(t *time.Time) any {
	if t == nil {
		return nil
	}
	return fmtTime(*t)
}

func strArg(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("store: bad time %q: %w", s, err)
	}
	return t.UTC(), nil
}

func parseTimePtr(ns sql.NullString) (*time.Time, error) {
	if !ns.Valid {
		return nil, nil
	}
	t, err := parseTime(ns.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func strPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	s := ns.String
	return &s
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func toJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("store: encode: %w", err)
	}
	return string(b), nil
}

// fromJSON 解码 JSON，数字保留为 json.Number（与 protocol.Settings、TimelineData 一致，§6.4）。
func fromJSON(s string, v any) error {
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("store: decode: %w", err)
	}
	return nil
}

func inList[T ~string](col string, vals []T, args *[]any) string {
	ph := make([]string, len(vals))
	for i, v := range vals {
		ph[i] = "?"
		*args = append(*args, string(v))
	}
	return col + " IN (" + strings.Join(ph, ",") + ")"
}

// ---- Meta ----

// Cursor 见 ReadTx（SPEC §6.7）。
func (t *readTx) Cursor() int64 { return t.cursor }

// Meta 读取 Meta 键（SPEC §4.1.12）。
func (t *readTx) Meta(key string) (string, bool, error) {
	var v string
	err := t.q.QueryRowContext(t.ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, mapErr(err)
	}
	return v, true, nil
}

func (t *readTx) metaInt(key string) (int64, error) {
	v, ok, err := t.Meta(key)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, fmt.Errorf("%w: meta %s missing", ErrCorrupt, key)
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: meta %s=%q", ErrCorrupt, key, v)
	}
	return n, nil
}

// SetMeta 写入 Meta 键（SPEC §4.1.12）。
func (t *writeTx) SetMeta(key, value string) error {
	switch key {
	case MetaSchemaVersion, MetaInstanceID, MetaNextItemSeq, MetaEventCursor:
		return fmt.Errorf("store: %s is managed by the store", key)
	}
	return t.setMeta(key, value)
}

func (t *writeTx) setMeta(key, value string) error {
	_, err := t.q.ExecContext(t.ctx, `INSERT INTO meta(key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return mapErr(err)
}

// NextItemSeq 分配新的事项序号（SPEC §4.2：永不复用）。
func (t *writeTx) NextItemSeq() (int64, error) {
	n, err := t.advanceItemSequence()
	if err != nil {
		return 0, err
	}
	if _, err := t.q.ExecContext(t.ctx, `INSERT INTO reserved_item_seqs(seq) VALUES (?)`, n); err != nil {
		return 0, mapErr(err)
	}
	return n, nil
}

func (t *writeTx) advanceItemSequence() (int64, error) {
	n, err := t.metaInt(MetaNextItemSeq)
	if err != nil {
		return 0, err
	}
	if n <= 0 || n == math.MaxInt64 {
		return 0, fmt.Errorf("%w: item sequence exhausted or invalid", ErrCorrupt)
	}
	if err := t.setMeta(MetaNextItemSeq, strconv.FormatInt(n+1, 10)); err != nil {
		return 0, err
	}
	return n, nil
}

// Changes 见 WriteTx。
func (t *writeTx) Changes() *ChangeSet { return &t.changes }

// Savepoint 在 SAVEPOINT 中执行 fn（SPEC §5.6）。fn 出错时只回滚 fn 内的写入和 ChangeSet 登记，原样返回该错误。
// 例外（§16 F9）：磁盘满、I/O 错误等会让 SQLite 回滚整个事务的错误不能只回滚 savepoint，
// 此时整个事务失效，之后的写方法都返回该错误，Write 最终回滚并返回它（errors.Is(err, ErrFull) 等）。
func (t *writeTx) Savepoint(fn func(tx WriteTx) error) error {
	if t.poison != nil {
		return t.poison
	}
	t.spDepth++
	name := "sp" + strconv.Itoa(t.spDepth)
	defer func() {
		t.spDepth--
		if p := recover(); p != nil {
			t.poison = errors.New("store: panic in savepoint")
			panic(p)
		}
	}()
	if _, err := t.q.ExecContext(t.ctx, "SAVEPOINT "+name); err != nil {
		return mapErr(err)
	}
	saved := t.changes.clone()
	if err := fn(t); err != nil {
		t.changes = saved
		t.observe(err)
		if t.poison != nil {
			return t.poison
		}
		if _, rbErr := t.q.ExecContext(t.ctx, "ROLLBACK TO "+name); rbErr != nil {
			if t.poison == nil {
				t.poison = fmt.Errorf("store: savepoint rollback failed: %w", mapErr(rbErr))
			}
			return t.poison
		}
		if _, rbErr := t.q.ExecContext(t.ctx, "RELEASE "+name); rbErr != nil {
			if t.poison == nil {
				t.poison = fmt.Errorf("store: savepoint release failed: %w", mapErr(rbErr))
			}
			return t.poison
		}
		return err
	}
	if _, err := t.q.ExecContext(t.ctx, "RELEASE "+name); err != nil {
		return mapErr(err)
	}
	return nil
}

func cloneMap[K comparable](m map[K]bool) map[K]bool {
	if m == nil {
		return nil
	}
	out := make(map[K]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// clone 深拷贝变更集（Savepoint 回滚登记用）。
func (c ChangeSet) clone() ChangeSet {
	out := c
	out.Items = cloneMap(c.Items)
	out.RemovedItems = cloneMap(c.RemovedItems)
	out.ResearchItems = cloneMap(c.ResearchItems)
	out.Clients = cloneMap(c.Clients)
	out.RemovedClients = cloneMap(c.RemovedClients)
	out.Sources = cloneMap(c.Sources)
	out.Log = append([]EventLogEntry(nil), c.Log...)
	out.Notifies = append([]string(nil), c.Notifies...)
	out.AgentEvents = append([]AgentEvent(nil), c.AgentEvents...)
	return out
}

// ---- Item ----

const itemCols = `seq, kind, state, title, summary, origin_json, ref_key, assignee_client_id, holder_client_id,
	executor_client_id, lease_hash, claim_gen, round, plan_json, progress_text, progress_at, progress_rev,
	rework_feedback, resume_json, snooze_until, snooze_option, snooze_label, snooze_resume_state, wait_on_label,
	alert_code, alert_subject_id, alert_message, alert_affected_json, tracked, reminded_round, created_at,
	updated_at, state_entered_at, group_entered_at, closed_at, close_reason, version, research_json`

type scanner interface{ Scan(dest ...any) error }

func scanItem(r scanner) (*Item, error) {
	var (
		it                                                   Item
		originJSON, planJSON                                 string
		assignee, holder, executor, leaseHash, rework        sql.NullString
		progressAt, resumeJSON, snUntil, snOption, snLabel   sql.NullString
		snResume, waitOn, alCode, alSubject, alMsg, alAffect sql.NullString
		created, updated, stateAt, groupAt                   string
		closedAt, closeReason                                sql.NullString
		research                                             sql.NullString
		tracked                                              int
	)
	err := r.Scan(&it.Seq, &it.Kind, &it.State, &it.Title, &it.Summary, &originJSON, &it.RefKey, &assignee, &holder,
		&executor, &leaseHash, &it.ClaimGen, &it.Round, &planJSON, &it.ProgressText, &progressAt, &it.ProgressRev,
		&rework, &resumeJSON, &snUntil, &snOption, &snLabel, &snResume, &waitOn,
		&alCode, &alSubject, &alMsg, &alAffect, &tracked, &it.RemindedRound, &created,
		&updated, &stateAt, &groupAt, &closedAt, &closeReason, &it.Version, &research)
	if err != nil {
		return nil, mapErr(err)
	}
	if err := fromJSON(originJSON, &it.Origin); err != nil {
		return nil, err
	}
	if err := fromJSON(planJSON, &it.Plan); err != nil {
		return nil, err
	}
	it.AssigneeClientID, it.HolderClientID, it.ExecutorClientID = strPtr(assignee), strPtr(holder), strPtr(executor)
	it.LeaseHash, it.ReworkFeedback, it.WaitOnLabel = strPtr(leaseHash), strPtr(rework), strPtr(waitOn)
	it.Tracked = tracked != 0
	if it.ProgressAt, err = parseTimePtr(progressAt); err != nil {
		return nil, err
	}
	if resumeJSON.Valid {
		it.Resume = new(protocol.Resume)
		if err := fromJSON(resumeJSON.String, it.Resume); err != nil {
			return nil, err
		}
	}
	if snLabel.Valid {
		sn := &Snooze{Label: snLabel.String, ResumeState: protocol.State(snResume.String)}
		if sn.Until, err = parseTimePtr(snUntil); err != nil {
			return nil, err
		}
		if snOption.Valid {
			o := protocol.SnoozeOption(snOption.String)
			sn.Option = &o
		}
		it.Snooze = sn
	}
	if alCode.Valid {
		al := &Alert{Code: protocol.AlertCode(alCode.String), SubjectID: alSubject.String, Message: alMsg.String}
		if alAffect.Valid {
			if err := fromJSON(alAffect.String, &al.Affected); err != nil {
				return nil, err
			}
		}
		it.Alert = al
	}
	for _, p := range []struct {
		dst *time.Time
		s   string
	}{{&it.CreatedAt, created}, {&it.UpdatedAt, updated}, {&it.StateEnteredAt, stateAt}, {&it.GroupEnteredAt, groupAt}} {
		if *p.dst, err = parseTime(p.s); err != nil {
			return nil, err
		}
	}
	if it.ClosedAt, err = parseTimePtr(closedAt); err != nil {
		return nil, err
	}
	if closeReason.Valid {
		cr := protocol.CloseReason(closeReason.String)
		it.CloseReason = &cr
	}
	if research.Valid && research.String != "" && research.String != "null" {
		it.ResearchJSON = json.RawMessage(research.String)
	}
	return &it, nil
}

// itemArgs 返回与 itemCols 顺序一致的参数。
func itemArgs(it *Item) ([]any, error) {
	if it.Kind == protocol.KindAlert && (it.Alert == nil || it.Alert.Code == "") {
		return nil, errors.New("store: missing alert identity")
	}
	if it.RefKey != "" && (it.Origin.SourceID == nil || *it.Origin.SourceID == "") {
		return nil, errors.New("store: missing source for ref key")
	}
	origin, err := toJSON(it.Origin)
	if err != nil {
		return nil, err
	}
	plan, err := toJSON(it.Plan)
	if err != nil {
		return nil, err
	}
	var resume any
	if it.Resume != nil {
		s, err := toJSON(it.Resume)
		if err != nil {
			return nil, err
		}
		resume = s
	}
	var snUntil, snOption, snLabel, snResume any
	if sn := it.Snooze; sn != nil {
		snUntil, snLabel, snResume = timeArg(sn.Until), sn.Label, string(sn.ResumeState)
		if sn.Option != nil {
			snOption = string(*sn.Option)
		}
	}
	var alCode, alSubject, alMsg, alAffect any
	if al := it.Alert; al != nil {
		alCode, alSubject, alMsg = string(al.Code), al.SubjectID, al.Message
		s, err := toJSON(al.Affected)
		if err != nil {
			return nil, err
		}
		alAffect = s
	}
	var closeReason any
	if it.CloseReason != nil {
		closeReason = string(*it.CloseReason)
	}
	return []any{it.Seq, string(it.Kind), string(it.State), it.Title, it.Summary, origin, it.RefKey,
		strArg(it.AssigneeClientID), strArg(it.HolderClientID), strArg(it.ExecutorClientID), strArg(it.LeaseHash),
		it.ClaimGen, it.Round, plan, it.ProgressText, timeArg(it.ProgressAt), it.ProgressRev,
		strArg(it.ReworkFeedback), resume, snUntil, snOption, snLabel, snResume, strArg(it.WaitOnLabel),
		alCode, alSubject, alMsg, alAffect, boolInt(it.Tracked), it.RemindedRound, fmtTime(it.CreatedAt),
		fmtTime(it.UpdatedAt), fmtTime(it.StateEnteredAt), fmtTime(it.GroupEnteredAt), timeArg(it.ClosedAt),
		closeReason, it.Version, researchJSONArg(it)}, nil
}

func sourceIDArg(it *Item) any {
	if it.Origin.SourceID == nil {
		return nil
	}
	return *it.Origin.SourceID
}

func researchJSONArg(it *Item) any {
	if !researchJSONPresent(it) {
		return nil
	}
	return string(it.ResearchJSON)
}

func researchJSONPresent(it *Item) bool {
	return len(it.ResearchJSON) > 0 && !bytes.Equal(bytes.TrimSpace(it.ResearchJSON), []byte("null"))
}

// Item 按序号读取事项（SPEC §4.1.1）。
func (t *readTx) Item(seq int64) (*Item, error) {
	return scanItem(t.q.QueryRowContext(t.ctx, `SELECT `+itemCols+` FROM items WHERE seq = ?`, seq))
}

// ItemByRef 按 (origin.source_id, ref_key) 查事项（SPEC §5.6、§9.5.2、§16 F12）。
func (t *readTx) ItemByRef(sourceID, refKey string) (*Item, error) {
	if refKey == "" {
		return nil, ErrNotFound
	}
	return scanItem(t.q.QueryRowContext(t.ctx,
		`SELECT `+itemCols+` FROM items WHERE origin_source_id = ? AND ref_key = ?`, sourceID, refKey))
}

// ListItems 按条件列出事项（SPEC §6.5.4、§13.4、§18.7）。
func (t *readTx) ListItems(q ItemQuery) ([]*Item, error) {
	var where []string
	var args []any
	if len(q.States) > 0 {
		where = append(where, inList("state", q.States, &args))
	}
	if len(q.Kinds) > 0 {
		where = append(where, inList("kind", q.Kinds, &args))
	}
	for _, f := range []struct{ col, v string }{
		{"holder_client_id", q.HolderClientID}, {"assignee_client_id", q.AssigneeID},
		{"executor_client_id", q.ExecutorID}, {"origin_source_id", q.SourceID},
	} {
		if f.v != "" {
			where = append(where, f.col+" = ?")
			args = append(args, f.v)
		}
	}
	if q.ExcludeResearch {
		where = append(where, "(research_json IS NULL OR research_json = 'null')")
	}
	if q.Tracked != nil {
		where = append(where, "tracked = ?")
		args = append(args, boolInt(*q.Tracked))
	}
	if !q.SnoozeDueBefore.IsZero() {
		where = append(where, "state = 'snoozed' AND snooze_until IS NOT NULL AND snooze_until <= ?")
		args = append(args, fmtTime(q.SnoozeDueBefore))
	}
	if !q.ClosedBefore.IsZero() {
		where = append(where, "closed_at IS NOT NULL AND closed_at < ?")
		args = append(args, fmtTime(q.ClosedBefore))
	}
	order := "seq ASC"
	if q.ArchiveBefore != nil {
		c := fmtTime(q.ArchiveBefore.ClosedAt.Time)
		where = append(where, "state = 'done' AND closed_at IS NOT NULL AND (closed_at < ? OR (closed_at = ? AND seq < ?))")
		args = append(args, c, c, q.ArchiveBefore.Seq)
		order = "closed_at DESC, seq DESC"
	}
	if q.OrderByClosedDesc {
		order = "closed_at DESC, seq DESC"
	}
	query := `SELECT ` + itemCols + ` FROM items`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY " + order
	if q.Limit > 0 {
		query += " LIMIT " + strconv.Itoa(q.Limit)
	}
	rows, err := t.q.QueryContext(t.ctx, query, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []*Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, mapErr(rows.Err())
}

// CountGroups 返回各分组计数（SPEC §6.4 Counts、§5.2）。
func (t *readTx) CountGroups() (protocol.Counts, error) {
	var c protocol.Counts
	rows, err := t.q.QueryContext(t.ctx, `SELECT state, count(*) FROM items GROUP BY state`)
	if err != nil {
		return c, mapErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return c, mapErr(err)
		}
		switch protocol.GroupOf(protocol.State(st)) {
		case protocol.GroupNeed:
			c.Need += n
		case protocol.GroupPending:
			c.Pending += n
		case protocol.GroupRunning:
			c.Running += n
		case protocol.GroupLater:
			c.Later += n
		}
	}
	return c, mapErr(rows.Err())
}

// InsertItem 插入事项（SPEC §4.1.1）。it.Seq 为 0 时自动分配；next_item_seq 始终保持大于已用的最大序号（§4.2）。
func (t *writeTx) InsertItem(it *Item) error {
	reserved := false
	if it.Seq == 0 {
		seq, err := t.advanceItemSequence()
		if err != nil {
			return err
		}
		it.Seq = seq
	} else {
		next, err := t.metaInt(MetaNextItemSeq)
		if err != nil {
			return err
		}
		if it.Seq < 0 || it.Seq == math.MaxInt64 {
			return errors.New("store: invalid item sequence")
		}
		if it.Seq < next {
			if err := t.q.QueryRowContext(t.ctx, `SELECT EXISTS(SELECT 1 FROM reserved_item_seqs WHERE seq=?)`, it.Seq).Scan(&reserved); err != nil {
				return mapErr(err)
			}
			if !reserved {
				return ErrDuplicate
			}
		}
		if it.Seq >= next {
			if err := t.setMeta(MetaNextItemSeq, strconv.FormatInt(it.Seq+1, 10)); err != nil {
				return err
			}
		}
	}
	args, err := itemArgs(it)
	if err != nil {
		return err
	}
	args = append(args, sourceIDArg(it))
	_, err = t.q.ExecContext(t.ctx, `INSERT INTO items (`+itemCols+`, origin_source_id)
		VALUES (`+strings.Repeat("?,", 38)+`?)`, args...)
	if err != nil {
		return mapErr(err)
	}
	if reserved {
		if _, err := t.q.ExecContext(t.ctx, `DELETE FROM reserved_item_seqs WHERE seq=?`, it.Seq); err != nil {
			return mapErr(err)
		}
	}
	t.changes.MarkItem(it.Seq)
	if len(it.ResearchJSON) > 0 && researchJSONPresent(it) {
		t.changes.MarkResearchItem(it.Seq)
	}
	return nil
}

// UpdateItem 整行保存事项（SPEC §4.1.1）。version、progress_rev 由调用方维护（I-5）。
func (t *writeTx) UpdateItem(it *Item) error {
	args, err := itemArgs(it)
	if err != nil {
		return err
	}
	cols := strings.Split(itemCols, ",")
	sets := make([]string, 0, len(cols))
	for _, c := range cols[1:] {
		sets = append(sets, strings.TrimSpace(c)+" = ?")
	}
	sets = append(sets, "origin_source_id = ?")
	upd := append(args[1:], sourceIDArg(it), it.Seq)
	res, err := t.q.ExecContext(t.ctx, `UPDATE items SET `+strings.Join(sets, ", ")+` WHERE seq = ?`, upd...)
	if err := affected(res, err); err != nil {
		return err
	}
	t.changes.MarkItem(it.Seq)
	if len(it.ResearchJSON) > 0 && researchJSONPresent(it) {
		t.changes.MarkResearchItem(it.Seq)
	}
	return nil
}

func affected(res sql.Result, err error) error {
	if err != nil {
		return mapErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return mapErr(err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteItem 删除事项及其时间线、问答、提交、租约、成果与上传记录、agent_events；
// 成果文件与上传残留的路径进入待删除表（SPEC §13.4 删除顺序）。
func (t *writeTx) DeleteItem(seq int64) error {
	if it, err := t.Item(seq); err == nil && researchJSONPresent(it) {
		t.changes.MarkResearchItem(seq)
	}
	if err := t.queueItemFiles(`WHERE item_seq = ?`, seq); err != nil {
		return err
	}
	for _, tbl := range []string{"timeline", "exchanges", "submissions", "leases", "artifacts", "uploads", "agent_events"} {
		if _, err := t.q.ExecContext(t.ctx, `DELETE FROM `+tbl+` WHERE item_seq = ?`, seq); err != nil {
			return mapErr(err)
		}
	}
	res, err := t.q.ExecContext(t.ctx, `DELETE FROM items WHERE seq = ?`, seq)
	if err := affected(res, err); err != nil {
		return err
	}
	delete(t.changes.Items, seq)
	t.changes.MarkItemRemoved(seq)
	return nil
}

// queueItemFiles 把匹配条件的成果文件与上传残留路径写入待删除表（SPEC §13.4）。
func (t *writeTx) queueItemFiles(where string, args ...any) error {
	now := fmtTime(time.Now())
	for _, q := range []string{
		`INSERT OR IGNORE INTO file_deletions(path, queued_at) SELECT stored_path, ? FROM artifacts ` + where + ` AND stored_path <> ''`,
		`INSERT OR IGNORE INTO file_deletions(path, queued_at) SELECT part_path, ? FROM uploads ` + where + ` AND part_path <> ''`,
	} {
		if _, err := t.q.ExecContext(t.ctx, q, append([]any{now}, args...)...); err != nil {
			return mapErr(err)
		}
	}
	return nil
}

// ---- Timeline ----

// Timeline 返回事项的全部时间线，按 seq 升序（SPEC §4.1.7）。
func (t *readTx) Timeline(itemSeq int64) ([]TimelineEvent, error) {
	rows, err := t.q.QueryContext(t.ctx, `SELECT item_seq, seq, at, actor, type, text, data_json, cursor
		FROM timeline WHERE item_seq = ? ORDER BY seq`, itemSeq)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []TimelineEvent
	for rows.Next() {
		var ev TimelineEvent
		var at, data string
		if err := rows.Scan(&ev.ItemSeq, &ev.Seq, &at, &ev.Actor, &ev.Type, &ev.Text, &data, &ev.Cursor); err != nil {
			return nil, mapErr(err)
		}
		if ev.At, err = parseTime(at); err != nil {
			return nil, err
		}
		if err := fromJSON(data, &ev.Data); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, mapErr(rows.Err())
}

// AppendTimeline 追加时间线事件，分配 ev.Seq，填写 ev.Cursor（SPEC §4.1.7、§5 第 3 步、§5.7）。
func (t *writeTx) AppendTimeline(ev *TimelineEvent) error {
	if err := t.q.QueryRowContext(t.ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM timeline WHERE item_seq = ?`,
		ev.ItemSeq).Scan(&ev.Seq); err != nil {
		return mapErr(err)
	}
	ev.Cursor = t.cursor
	data := ev.Data
	if data == nil {
		data = protocol.Object{}
	}
	dj, err := toJSON(data)
	if err != nil {
		return err
	}
	if _, err := t.q.ExecContext(t.ctx, `INSERT INTO timeline(item_seq, seq, at, actor, type, text, data_json, cursor)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, ev.ItemSeq, ev.Seq, fmtTime(ev.At), ev.Actor, string(ev.Type), ev.Text, dj,
		ev.Cursor); err != nil {
		return mapErr(err)
	}
	t.changes.MarkItem(ev.ItemSeq)
	return nil
}

// DeleteTimelineByCursor 删除某事项由指定事务追加的时间线事件（SPEC §5.7 撤销）。
func (t *writeTx) DeleteTimelineByCursor(itemSeq int64, cursor int64) error {
	if _, err := t.q.ExecContext(t.ctx, `DELETE FROM timeline WHERE item_seq = ? AND cursor = ?`, itemSeq, cursor); err != nil {
		return mapErr(err)
	}
	t.changes.MarkItem(itemSeq)
	return nil
}

// ---- Exchange ----

// Exchanges 返回某轮问答；round=0 表示全部，按 (round, seq) 升序（SPEC §4.1.3）。
func (t *readTx) Exchanges(itemSeq int64, round int) ([]Exchange, error) {
	q := `SELECT item_seq, round, seq, question, choices_json, asked_at, answer, answered_at, withdrawn
		FROM exchanges WHERE item_seq = ?`
	args := []any{itemSeq}
	if round != 0 {
		q += ` AND round = ?`
		args = append(args, round)
	}
	rows, err := t.q.QueryContext(t.ctx, q+` ORDER BY round, seq`, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []Exchange
	for rows.Next() {
		var ex Exchange
		var choices, asked string
		var answer, answeredAt sql.NullString
		var withdrawn int
		if err := rows.Scan(&ex.ItemSeq, &ex.Round, &ex.Seq, &ex.Question, &choices, &asked, &answer, &answeredAt,
			&withdrawn); err != nil {
			return nil, mapErr(err)
		}
		if err := fromJSON(choices, &ex.Choices); err != nil {
			return nil, err
		}
		if ex.AskedAt, err = parseTime(asked); err != nil {
			return nil, err
		}
		if ex.AnsweredAt, err = parseTimePtr(answeredAt); err != nil {
			return nil, err
		}
		ex.Answer, ex.Withdrawn = strPtr(answer), withdrawn != 0
		out = append(out, ex)
	}
	return out, mapErr(rows.Err())
}

// InsertExchange 插入问答（SPEC §4.1.3）。ex.Seq 为 0 时分配为该事项该轮的下一个序号。
func (t *writeTx) InsertExchange(ex *Exchange) error {
	if ex.Seq == 0 {
		if err := t.q.QueryRowContext(t.ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM exchanges WHERE item_seq = ? AND round = ?`,
			ex.ItemSeq, ex.Round).Scan(&ex.Seq); err != nil {
			return mapErr(err)
		}
	}
	choices, err := toJSON(ex.Choices)
	if err != nil {
		return err
	}
	if _, err := t.q.ExecContext(t.ctx, `INSERT INTO exchanges(item_seq, round, seq, question, choices_json, asked_at,
		answer, answered_at, withdrawn) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, ex.ItemSeq, ex.Round, ex.Seq, ex.Question,
		choices, fmtTime(ex.AskedAt), strArg(ex.Answer), timeArg(ex.AnsweredAt), boolInt(ex.Withdrawn)); err != nil {
		return mapErr(err)
	}
	t.changes.MarkItem(ex.ItemSeq)
	return nil
}

// UpdateExchange 保存问答（SPEC §4.1.3），按 (item, round, seq) 定位。
func (t *writeTx) UpdateExchange(ex *Exchange) error {
	choices, err := toJSON(ex.Choices)
	if err != nil {
		return err
	}
	res, err := t.q.ExecContext(t.ctx, `UPDATE exchanges SET question = ?, choices_json = ?, asked_at = ?, answer = ?,
		answered_at = ?, withdrawn = ? WHERE item_seq = ? AND round = ? AND seq = ?`, ex.Question, choices,
		fmtTime(ex.AskedAt), strArg(ex.Answer), timeArg(ex.AnsweredAt), boolInt(ex.Withdrawn), ex.ItemSeq, ex.Round, ex.Seq)
	if err := affected(res, err); err != nil {
		return err
	}
	t.changes.MarkItem(ex.ItemSeq)
	return nil
}

// ---- Submission ----

// Submissions 返回最近 limit 轮的提交，新的在前；limit<=0 表示全部（SPEC §4.1.4）。
func (t *readTx) Submissions(itemSeq int64, limit int) ([]Submission, error) {
	q := `SELECT item_seq, round, summary, artifact_ids_json, submitted_at, submitted_by FROM submissions
		WHERE item_seq = ? ORDER BY round DESC`
	if limit > 0 {
		q += " LIMIT " + strconv.Itoa(limit)
	}
	rows, err := t.q.QueryContext(t.ctx, q, itemSeq)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []Submission
	for rows.Next() {
		var s Submission
		var ids, at string
		if err := rows.Scan(&s.ItemSeq, &s.Round, &s.Summary, &ids, &at, &s.SubmittedBy); err != nil {
			return nil, mapErr(err)
		}
		if err := fromJSON(ids, &s.ArtifactIDs); err != nil {
			return nil, err
		}
		if s.SubmittedAt, err = parseTime(at); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, mapErr(rows.Err())
}

// InsertSubmission 插入提交（SPEC §4.1.4：每轮至多一次，重复返回 ErrDuplicate）。
func (t *writeTx) InsertSubmission(s *Submission) error {
	ids, err := toJSON(s.ArtifactIDs)
	if err != nil {
		return err
	}
	if _, err := t.q.ExecContext(t.ctx, `INSERT INTO submissions(item_seq, round, summary, artifact_ids_json, submitted_at,
		submitted_by) VALUES (?, ?, ?, ?, ?, ?)`, s.ItemSeq, s.Round, s.Summary, ids, fmtTime(s.SubmittedAt),
		s.SubmittedBy); err != nil {
		return mapErr(err)
	}
	t.changes.MarkItem(s.ItemSeq)
	return nil
}

// ---- Lease ----

const leaseCols = `item_seq, client_id, lease_hash, claim_gen, issued_at, ended_at, end_reason`

func scanLease(r scanner) (*Lease, error) {
	var l Lease
	var issued string
	var ended, reason sql.NullString
	if err := r.Scan(&l.ItemSeq, &l.ClientID, &l.LeaseHash, &l.ClaimGen, &issued, &ended, &reason); err != nil {
		return nil, mapErr(err)
	}
	var err error
	if l.IssuedAt, err = parseTime(issued); err != nil {
		return nil, err
	}
	if l.EndedAt, err = parseTimePtr(ended); err != nil {
		return nil, err
	}
	if reason.Valid {
		r := protocol.LeaseEndReason(reason.String)
		l.EndReason = &r
	}
	return &l, nil
}

// LeaseByHash 按租约哈希查租约记录（SPEC §5.9）。
func (t *readTx) LeaseByHash(itemSeq int64, leaseHash string) (*Lease, error) {
	return scanLease(t.q.QueryRowContext(t.ctx, `SELECT `+leaseCols+` FROM leases WHERE item_seq = ? AND lease_hash = ?`,
		itemSeq, leaseHash))
}

// ActiveLease 返回事项当前有效的租约（SPEC §5.9、I-2）。
func (t *readTx) ActiveLease(itemSeq int64) (*Lease, error) {
	return scanLease(t.q.QueryRowContext(t.ctx, `SELECT `+leaseCols+` FROM leases WHERE item_seq = ? AND ended_at IS NULL`,
		itemSeq))
}

// LeasesOf 返回某客户端在某事项上的全部租约，按签发时间升序（SPEC §5.11）。
func (t *readTx) LeasesOf(itemSeq int64, clientID string) ([]Lease, error) {
	rows, err := t.q.QueryContext(t.ctx, `SELECT `+leaseCols+` FROM leases WHERE item_seq = ? AND client_id = ?
		ORDER BY issued_at, claim_gen`, itemSeq, clientID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []Lease
	for rows.Next() {
		l, err := scanLease(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *l)
	}
	return out, mapErr(rows.Err())
}

func reasonArg(r *protocol.LeaseEndReason) any {
	if r == nil {
		return nil
	}
	return string(*r)
}

// InsertLease 插入租约记录（SPEC §4.1.6）。同一事项已有有效租约时返回 ErrDuplicate（I-2）。
func (t *writeTx) InsertLease(l *Lease) error {
	if _, err := t.q.ExecContext(t.ctx, `INSERT INTO leases(`+leaseCols+`) VALUES (?, ?, ?, ?, ?, ?, ?)`, l.ItemSeq,
		l.ClientID, l.LeaseHash, l.ClaimGen, fmtTime(l.IssuedAt), timeArg(l.EndedAt), reasonArg(l.EndReason)); err != nil {
		return mapErr(err)
	}
	t.changes.MarkItem(l.ItemSeq)
	return nil
}

// UpdateLease 保存租约记录（SPEC §4.1.6、§5.7 撤销时清空 end_reason），按 (item, lease_hash) 定位。
func (t *writeTx) UpdateLease(l *Lease) error {
	res, err := t.q.ExecContext(t.ctx, `UPDATE leases SET client_id = ?, claim_gen = ?, issued_at = ?, ended_at = ?,
		end_reason = ? WHERE item_seq = ? AND lease_hash = ?`, l.ClientID, l.ClaimGen, fmtTime(l.IssuedAt),
		timeArg(l.EndedAt), reasonArg(l.EndReason), l.ItemSeq, l.LeaseHash)
	if err := affected(res, err); err != nil {
		return err
	}
	t.changes.MarkItem(l.ItemSeq)
	return nil
}

// ---- Artifact / Upload ----

const artifactCols = `id, item_seq, round, claim_gen, uploader_client_id, name, size, sha256, uti, exec_bit,
	open_policy, stored_path, state, missing, created_at, orphaned_at`

func scanArtifact(r scanner) (*Artifact, error) {
	var a Artifact
	var orphaned sql.NullString
	var execBit, missing int
	var created string
	if err := r.Scan(&a.ID, &a.ItemSeq, &a.Round, &a.ClaimGen, &a.UploaderClientID, &a.Name, &a.Size, &a.SHA256, &a.UTI,
		&execBit, &a.OpenPolicy, &a.StoredPath, &a.State, &missing, &created, &orphaned); err != nil {
		return nil, mapErr(err)
	}
	a.ExecBit, a.Missing = execBit != 0, missing != 0
	var err error
	if a.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	if a.OrphanedAt, err = parseTimePtr(orphaned); err != nil {
		return nil, err
	}
	return &a, nil
}

// Artifact 按 ID 读取成果记录（SPEC §4.1.5）。
func (t *readTx) Artifact(id string) (*Artifact, error) {
	return scanArtifact(t.q.QueryRowContext(t.ctx, `SELECT `+artifactCols+` FROM artifacts WHERE id = ?`, id))
}

// ListArtifacts 按条件列出成果记录，按 (created_at, id) 升序（SPEC §4.1.5、§13.3）。零值字段不限制。
func (t *readTx) ListArtifacts(q ArtifactQuery) ([]*Artifact, error) {
	var where []string
	var args []any
	if q.ItemSeq != 0 {
		where, args = append(where, "item_seq = ?"), append(args, q.ItemSeq)
	}
	if q.Round != 0 {
		where, args = append(where, "round = ?"), append(args, q.Round)
	}
	if q.ClaimGen != 0 {
		where, args = append(where, "claim_gen = ?"), append(args, q.ClaimGen)
	}
	if q.UploaderClientID != "" {
		where, args = append(where, "uploader_client_id = ?"), append(args, q.UploaderClientID)
	}
	if len(q.States) > 0 {
		where = append(where, inList("state", q.States, &args))
	}
	query := `SELECT ` + artifactCols + ` FROM artifacts`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	rows, err := t.q.QueryContext(t.ctx, query+" ORDER BY created_at, id", args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []*Artifact
	for rows.Next() {
		a, err := scanArtifact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, mapErr(rows.Err())
}

// PendingBytes 返回某客户端尚未挂接的成果总字节（SPEC §6.5.2 配额）：
// 尚未 commit 的上传按声明的 size 预占，加上 state 为 uploading 或 committed 的成果。orphaned 不计。
func (t *readTx) PendingBytes(clientID string) (int64, error) {
	var n int64
	err := t.q.QueryRowContext(t.ctx, `SELECT
		(SELECT COALESCE(SUM(size), 0) FROM uploads WHERE client_id = ? AND committed_artifact_id = '') +
		(SELECT COALESCE(SUM(size), 0) FROM artifacts WHERE uploader_client_id = ? AND state IN ('uploading', 'committed'))`,
		clientID, clientID).Scan(&n)
	return n, mapErr(err)
}

// InsertArtifact 插入成果记录（SPEC §13.3 第 3 步）。
func (t *writeTx) InsertArtifact(a *Artifact) error {
	if _, err := t.q.ExecContext(t.ctx, `INSERT INTO artifacts(`+artifactCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		a.ID, a.ItemSeq, a.Round, a.ClaimGen, a.UploaderClientID, a.Name, a.Size, a.SHA256, a.UTI, boolInt(a.ExecBit),
		string(a.OpenPolicy), a.StoredPath, string(a.State), boolInt(a.Missing), fmtTime(a.CreatedAt), timeArg(a.OrphanedAt)); err != nil {
		return mapErr(err)
	}
	t.changes.MarkItem(a.ItemSeq)
	return nil
}

// UpdateArtifact 保存成果记录（SPEC §13.3、§16 F14）。
func (t *writeTx) UpdateArtifact(a *Artifact) error {
	res, err := t.q.ExecContext(t.ctx, `UPDATE artifacts SET item_seq = ?, round = ?, claim_gen = ?, uploader_client_id = ?,
		name = ?, size = ?, sha256 = ?, uti = ?, exec_bit = ?, open_policy = ?, stored_path = ?, state = ?, missing = ?,
		created_at = ?, orphaned_at = ? WHERE id = ?`, a.ItemSeq, a.Round, a.ClaimGen, a.UploaderClientID, a.Name, a.Size, a.SHA256, a.UTI,
		boolInt(a.ExecBit), string(a.OpenPolicy), a.StoredPath, string(a.State), boolInt(a.Missing), fmtTime(a.CreatedAt), timeArg(a.OrphanedAt), a.ID)
	if err := affected(res, err); err != nil {
		return err
	}
	t.changes.MarkItem(a.ItemSeq)
	return nil
}

// DeleteArtifact 删除成果记录（SPEC §13.3 清理）。文件路径由调用方用 QueueFileDeletion 登记。
func (t *writeTx) DeleteArtifact(id string) error {
	var seq int64
	if err := t.q.QueryRowContext(t.ctx, `DELETE FROM artifacts WHERE id = ? RETURNING item_seq`, id).Scan(&seq); err != nil {
		return mapErr(err)
	}
	t.changes.MarkItem(seq)
	return nil
}

const uploadCols = `id, item_seq, claim_gen, client_id, name, size, sha256, exec_bit, received, part_path,
	committed_artifact_id, created_at`

func scanUpload(r scanner) (*Upload, error) {
	var u Upload
	var execBit int
	var created string
	if err := r.Scan(&u.ID, &u.ItemSeq, &u.ClaimGen, &u.ClientID, &u.Name, &u.Size, &u.SHA256, &execBit, &u.Received,
		&u.PartPath, &u.CommittedArtifactID, &created); err != nil {
		return nil, mapErr(err)
	}
	u.ExecBit = execBit != 0
	var err error
	if u.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	return &u, nil
}

// Upload 按 ID 读取进行中的上传（SPEC §13.1 uploads、§6.5.2）。
func (t *readTx) Upload(id string) (*Upload, error) {
	return scanUpload(t.q.QueryRowContext(t.ctx, `SELECT `+uploadCols+` FROM uploads WHERE id = ?`, id))
}

// ListUploads 列出 created_at 早于 createdBefore 的上传；零值表示全部（SPEC §13.3 清理、F2）。
func (t *readTx) ListUploads(createdBefore time.Time) ([]*Upload, error) {
	q := `SELECT ` + uploadCols + ` FROM uploads`
	var args []any
	if !createdBefore.IsZero() {
		q += ` WHERE created_at < ?`
		args = append(args, fmtTime(createdBefore))
	}
	rows, err := t.q.QueryContext(t.ctx, q+` ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []*Upload
	for rows.Next() {
		u, err := scanUpload(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, mapErr(rows.Err())
}

// InsertUpload 插入上传记录（SPEC §6.5.2 artifacts.begin）。
func (t *writeTx) InsertUpload(u *Upload) error {
	_, err := t.q.ExecContext(t.ctx, `INSERT INTO uploads(`+uploadCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`, u.ID, u.ItemSeq,
		u.ClaimGen, u.ClientID, u.Name, u.Size, u.SHA256, boolInt(u.ExecBit), u.Received, u.PartPath, u.CommittedArtifactID,
		fmtTime(u.CreatedAt))
	return mapErr(err)
}

// UpdateUpload 保存上传记录（SPEC §6.5.2 chunk、commit）。
func (t *writeTx) UpdateUpload(u *Upload) error {
	res, err := t.q.ExecContext(t.ctx, `UPDATE uploads SET item_seq = ?, claim_gen = ?, client_id = ?, name = ?, size = ?,
		sha256 = ?, exec_bit = ?, received = ?, part_path = ?, committed_artifact_id = ?, created_at = ? WHERE id = ?`,
		u.ItemSeq, u.ClaimGen, u.ClientID, u.Name, u.Size, u.SHA256, boolInt(u.ExecBit), u.Received, u.PartPath,
		u.CommittedArtifactID, fmtTime(u.CreatedAt), u.ID)
	return affected(res, err)
}

// DeleteUpload 删除上传记录（SPEC §13.3）。.part 文件由调用方用 QueueFileDeletion 登记。
func (t *writeTx) DeleteUpload(id string) error {
	res, err := t.q.ExecContext(t.ctx, `DELETE FROM uploads WHERE id = ?`, id)
	return affected(res, err)
}

// ---- Client ----

const clientCols = `id, kind, name, display_name, letter, state, token_hash, credential_gen, reissue_code_hash,
	reissue_expires_at, created_at, approved_at, last_seen_at, client_version, offline_since, offline_notified`

func scanClient(r scanner) (*Client, error) {
	var c Client
	var reissueHash, reissueExp, approved, lastSeen, offlineSince sql.NullString
	var created string
	var notified int
	if err := r.Scan(&c.ID, &c.Kind, &c.Name, &c.DisplayName, &c.Letter, &c.State, &c.TokenHash, &c.CredentialGen,
		&reissueHash, &reissueExp, &created, &approved, &lastSeen, &c.ClientVersion, &offlineSince, &notified); err != nil {
		return nil, mapErr(err)
	}
	c.ReissueCodeHash, c.OfflineNotified = strPtr(reissueHash), notified != 0
	var err error
	if c.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	for _, p := range []struct {
		dst **time.Time
		s   sql.NullString
	}{{&c.ReissueExpiresAt, reissueExp}, {&c.ApprovedAt, approved}, {&c.LastSeenAt, lastSeen}, {&c.OfflineSince, offlineSince}} {
		if *p.dst, err = parseTimePtr(p.s); err != nil {
			return nil, err
		}
	}
	return &c, nil
}

func clientArgs(c *Client) []any {
	return []any{c.ID, string(c.Kind), c.Name, c.DisplayName, c.Letter, string(c.State), c.TokenHash, c.CredentialGen,
		strArg(c.ReissueCodeHash), timeArg(c.ReissueExpiresAt), fmtTime(c.CreatedAt), timeArg(c.ApprovedAt),
		timeArg(c.LastSeenAt), c.ClientVersion, timeArg(c.OfflineSince), boolInt(c.OfflineNotified)}
}

// Client 按 ID 读取客户端（SPEC §4.1.8）。
func (t *readTx) Client(id string) (*Client, error) {
	return scanClient(t.q.QueryRowContext(t.ctx, `SELECT `+clientCols+` FROM clients WHERE id = ?`, id))
}

// ClientByName 返回该名字下 pending 或 approved 的记录；没有时返回最近创建的一条（SPEC §4.1.8、§6.3）。
func (t *readTx) ClientByName(name string) (*Client, error) {
	return scanClient(t.q.QueryRowContext(t.ctx, `SELECT `+clientCols+` FROM clients WHERE name = ?
		ORDER BY (state IN ('pending', 'approved')) DESC, created_at DESC, id DESC LIMIT 1`, name))
}

// ClientByTokenHash 按凭据哈希查客户端（SPEC §6.3、§17.2）。空哈希返回 ErrNotFound。
func (t *readTx) ClientByTokenHash(tokenHash string) (*Client, error) {
	if tokenHash == "" {
		return nil, ErrNotFound
	}
	return scanClient(t.q.QueryRowContext(t.ctx, `SELECT `+clientCols+` FROM clients WHERE token_hash = ?
		ORDER BY created_at DESC, id DESC LIMIT 1`, tokenHash))
}

// ListClients 按条件列出客户端，按 (created_at, id) 升序（SPEC §4.1.8）。
func (t *readTx) ListClients(q ClientQuery) ([]*Client, error) {
	var where []string
	var args []any
	if len(q.Kinds) > 0 {
		where = append(where, inList("kind", q.Kinds, &args))
	}
	if len(q.States) > 0 {
		where = append(where, inList("state", q.States, &args))
	}
	query := `SELECT ` + clientCols + ` FROM clients`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	rows, err := t.q.QueryContext(t.ctx, query+" ORDER BY created_at, id", args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []*Client
	for rows.Next() {
		c, err := scanClient(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, mapErr(rows.Err())
}

func (t *writeTx) markClient(c *Client) {
	if c.State == protocol.ClientRemoved {
		delete(t.changes.Clients, c.ID)
		t.changes.MarkClientRemoved(c.ID)
		return
	}
	t.changes.MarkClient(c.ID)
}

// InsertClient 插入客户端（SPEC §4.1.8、§6.3）。同名 pending/approved 已存在时返回 ErrDuplicate。
func (t *writeTx) InsertClient(c *Client) error {
	if _, err := t.q.ExecContext(t.ctx, `INSERT INTO clients(`+clientCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		clientArgs(c)...); err != nil {
		return mapErr(err)
	}
	t.markClient(c)
	return nil
}

// UpdateClient 保存客户端（SPEC §4.1.8）。state 变为 removed 时登记为 RemovedClients。
func (t *writeTx) UpdateClient(c *Client) error {
	args := clientArgs(c)
	res, err := t.q.ExecContext(t.ctx, `UPDATE clients SET kind = ?, name = ?, display_name = ?, letter = ?, state = ?,
		token_hash = ?, credential_gen = ?, reissue_code_hash = ?, reissue_expires_at = ?, created_at = ?, approved_at = ?,
		last_seen_at = ?, client_version = ?, offline_since = ?, offline_notified = ? WHERE id = ?`,
		append(args[1:], c.ID)...)
	if err := affected(res, err); err != nil {
		return err
	}
	t.markClient(c)
	return nil
}

// ---- Source / Route / Settings ----

const sourceCols = `id, type, display_name, letter, status, status_message, status_since, last_event_at, config_json`

func scanSource(r scanner) (*Source, error) {
	var s Source
	var since, cfg string
	var lastEvent sql.NullString
	if err := r.Scan(&s.ID, &s.Type, &s.DisplayName, &s.Letter, &s.Status, &s.StatusMessage, &since, &lastEvent,
		&cfg); err != nil {
		return nil, mapErr(err)
	}
	var err error
	if s.StatusSince, err = parseTime(since); err != nil {
		return nil, err
	}
	if s.LastEventAt, err = parseTimePtr(lastEvent); err != nil {
		return nil, err
	}
	if err := fromJSON(cfg, &s.Config); err != nil {
		return nil, err
	}
	return &s, nil
}

// Source 按 ID 读取来源（SPEC §4.1.9）。
func (t *readTx) Source(id string) (*Source, error) {
	return scanSource(t.q.QueryRowContext(t.ctx, `SELECT `+sourceCols+` FROM sources WHERE id = ?`, id))
}

// ListSources 列出全部来源，按 id 升序（SPEC §4.1.9）。
func (t *readTx) ListSources() ([]*Source, error) {
	rows, err := t.q.QueryContext(t.ctx, `SELECT `+sourceCols+` FROM sources ORDER BY id`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []*Source
	for rows.Next() {
		s, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, mapErr(rows.Err())
}

// UpsertSource 插入或整行保存来源（SPEC §4.1.9）。Config 不得含密钥（§17.4），由调用方保证。
func (t *writeTx) UpsertSource(s *Source) error {
	cfg := s.Config
	if cfg == nil {
		cfg = protocol.Object{}
	}
	cj, err := toJSON(cfg)
	if err != nil {
		return err
	}
	if _, err := t.q.ExecContext(t.ctx, `INSERT INTO sources(`+sourceCols+`) VALUES (?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET type = excluded.type, display_name = excluded.display_name, letter = excluded.letter,
		status = excluded.status, status_message = excluded.status_message, status_since = excluded.status_since,
		last_event_at = excluded.last_event_at, config_json = excluded.config_json`, s.ID, string(s.Type), s.DisplayName,
		s.Letter, s.Status, s.StatusMessage, fmtTime(s.StatusSince), timeArg(s.LastEventAt), cj); err != nil {
		return mapErr(err)
	}
	t.changes.MarkSource(s.ID)
	return nil
}

// Routes 返回全部路由，按 (source_id, client_id) 升序（SPEC §4.1.10、§10）。
func (t *readTx) Routes() ([]protocol.Route, error) {
	rows, err := t.q.QueryContext(t.ctx, `SELECT source_id, client_id FROM routes ORDER BY source_id, client_id`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []protocol.Route
	for rows.Next() {
		var r protocol.Route
		if err := rows.Scan(&r.SourceID, &r.ClientID); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, r)
	}
	return out, mapErr(rows.Err())
}

// RouteAgents 返回某来源路由到的智能体 client_id，升序（SPEC §5.8 routes(source)）。
func (t *readTx) RouteAgents(sourceID string) ([]string, error) {
	rows, err := t.q.QueryContext(t.ctx, `SELECT client_id FROM routes WHERE source_id = ? ORDER BY client_id`, sourceID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, id)
	}
	return out, mapErr(rows.Err())
}

// AddRoute 添加路由（SPEC §4.1.10）。已存在时返回 ErrDuplicate。
func (t *writeTx) AddRoute(r protocol.Route) error {
	if _, err := t.q.ExecContext(t.ctx, `INSERT INTO routes(source_id, client_id) VALUES (?, ?)`, r.SourceID,
		r.ClientID); err != nil {
		return mapErr(err)
	}
	t.changes.Routes = true
	return nil
}

// RemoveRoute 删除路由（SPEC §4.1.10）。不存在时返回 ErrNotFound。
func (t *writeTx) RemoveRoute(r protocol.Route) error {
	res, err := t.q.ExecContext(t.ctx, `DELETE FROM routes WHERE source_id = ? AND client_id = ?`, r.SourceID, r.ClientID)
	if err := affected(res, err); err != nil {
		return err
	}
	t.changes.Routes = true
	return nil
}

// RemoveRoutesOf 删除涉及某来源或某智能体的全部路由（SPEC T23、§9.3）。空串的一侧不参与匹配。
func (t *writeTx) RemoveRoutesOf(sourceID, clientID string) error {
	res, err := t.q.ExecContext(t.ctx, `DELETE FROM routes WHERE (? <> '' AND source_id = ?) OR (? <> '' AND client_id = ?)`,
		sourceID, sourceID, clientID, clientID)
	if err != nil {
		return mapErr(err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		t.changes.Routes = true
	}
	return nil
}

// Settings 返回已保存的用户设置（SPEC §14.2）。没有保存过的键不出现，默认值由调用方补齐。
func (t *readTx) Settings() (protocol.Settings, error) {
	rows, err := t.q.QueryContext(t.ctx, `SELECT key, value_json FROM settings ORDER BY key`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var buf bytes.Buffer
	buf.WriteByte('{')
	first := true
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, mapErr(err)
		}
		kj, _ := json.Marshal(k)
		if !first {
			buf.WriteByte(',')
		}
		first = false
		buf.Write(kj)
		buf.WriteByte(':')
		buf.WriteString(v)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	buf.WriteByte('}')
	var s protocol.Settings
	if err := s.UnmarshalJSON(buf.Bytes()); err != nil {
		return nil, fmt.Errorf("store: settings: %w", err)
	}
	return s, nil
}

// PutSettings 按键写入用户设置（SPEC §14.2）：s 中出现的键被覆盖，未出现的键保持不变。
func (t *writeTx) PutSettings(s protocol.Settings) error {
	for k, v := range s {
		switch v.(type) {
		case bool, string, json.Number, int, int64, float64:
		default:
			return fmt.Errorf("store: setting %q: unsupported value type %T", k, v)
		}
		vj, err := toJSON(v)
		if err != nil {
			return err
		}
		if _, err := t.q.ExecContext(t.ctx, `INSERT INTO settings(key, value_json) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json`, k, vj); err != nil {
			return mapErr(err)
		}
	}
	t.changes.Settings = true
	return nil
}

// ---- Outbound ----

const outboundCols = `id, item_seq, kind, text_sha256, state, provider_message_id, error, created_at, updated_at`

func scanOutbound(r scanner) (*Outbound, error) {
	var o Outbound
	var pmid, e sql.NullString
	var created, updated string
	if err := r.Scan(&o.ID, &o.ItemSeq, &o.Kind, &o.TextSHA256, &o.State, &pmid, &e, &created, &updated); err != nil {
		return nil, mapErr(err)
	}
	o.ProviderMessageID, o.Error = strPtr(pmid), strPtr(e)
	var err error
	if o.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	if o.UpdatedAt, err = parseTime(updated); err != nil {
		return nil, err
	}
	return &o, nil
}

// Outbound 按 ID（request_id）读取对外发送记录（SPEC §4.1.11、§9.7）。
func (t *readTx) Outbound(id string) (*Outbound, error) {
	return scanOutbound(t.q.QueryRowContext(t.ctx, `SELECT `+outboundCols+` FROM outbound WHERE id = ?`, id))
}

// ListOutbound 列出某状态的对外发送记录；state 为空表示全部（SPEC §4.1.11、§16 F5）。
func (t *readTx) ListOutbound(state OutboundState) ([]*Outbound, error) {
	q := `SELECT ` + outboundCols + ` FROM outbound`
	var args []any
	if state != "" {
		q += ` WHERE state = ?`
		args = append(args, string(state))
	}
	rows, err := t.q.QueryContext(t.ctx, q+` ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []*Outbound
	for rows.Next() {
		o, err := scanOutbound(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, mapErr(rows.Err())
}

// InsertOutbound 插入对外发送记录（SPEC §4.1.11）。同一 id 已存在时返回 ErrDuplicate。
func (t *writeTx) InsertOutbound(o *Outbound) error {
	_, err := t.q.ExecContext(t.ctx, `INSERT INTO outbound(`+outboundCols+`) VALUES (?,?,?,?,?,?,?,?,?)`, o.ID, o.ItemSeq,
		o.Kind, o.TextSHA256, string(o.State), strArg(o.ProviderMessageID), strArg(o.Error), fmtTime(o.CreatedAt),
		fmtTime(o.UpdatedAt))
	return mapErr(err)
}

// UpdateOutbound 保存对外发送记录（SPEC §4.1.11、§9.7）。
func (t *writeTx) UpdateOutbound(o *Outbound) error {
	res, err := t.q.ExecContext(t.ctx, `UPDATE outbound SET item_seq = ?, kind = ?, text_sha256 = ?, state = ?,
		provider_message_id = ?, error = ?, created_at = ?, updated_at = ? WHERE id = ?`, o.ItemSeq, o.Kind, o.TextSHA256,
		string(o.State), strArg(o.ProviderMessageID), strArg(o.Error), fmtTime(o.CreatedAt), fmtTime(o.UpdatedAt), o.ID)
	return affected(res, err)
}

// ---- Undo / Idempotency ----

// Undo 按 token 读取撤销记录（SPEC §4.1.12、§5.7）。过期判断由调用方做。
func (t *readTx) Undo(token string) (*UndoRecord, error) {
	var u UndoRecord
	var payload sql.NullString
	var created, expires string
	if err := t.q.QueryRowContext(t.ctx, `SELECT token, action, payload, created_at, expires_at FROM undo WHERE token = ?`,
		token).Scan(&u.Token, &u.Action, &payload, &created, &expires); err != nil {
		return nil, mapErr(err)
	}
	if payload.Valid {
		u.Payload = json.RawMessage(payload.String)
	}
	var err error
	if u.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	if u.ExpiresAt, err = parseTime(expires); err != nil {
		return nil, err
	}
	return &u, nil
}

// InsertUndo 插入撤销记录（SPEC §5.7）。
func (t *writeTx) InsertUndo(u *UndoRecord) error {
	var payload any
	if u.Payload != nil {
		payload = string(u.Payload)
	}
	_, err := t.q.ExecContext(t.ctx, `INSERT INTO undo(token, action, payload, created_at, expires_at) VALUES (?,?,?,?,?)`,
		u.Token, u.Action, payload, fmtTime(u.CreatedAt), fmtTime(u.ExpiresAt))
	return mapErr(err)
}

// DeleteUndo 删除撤销记录（SPEC §5.7：撤销成功后作废）。不存在时返回 ErrNotFound。
func (t *writeTx) DeleteUndo(token string) error {
	res, err := t.q.ExecContext(t.ctx, `DELETE FROM undo WHERE token = ?`, token)
	return affected(res, err)
}

// Idempotency 按 (client_key, request_id) 读取幂等记录（SPEC §5.6）。
func (t *readTx) Idempotency(clientKey, requestID string) (*IdempotencyRecord, error) {
	var r IdempotencyRecord
	var result sql.NullString
	var isErr int
	var created string
	if err := t.q.QueryRowContext(t.ctx, `SELECT client_key, request_id, method, params_sha256, result, is_error, created_at
		FROM idempotency WHERE client_key = ? AND request_id = ?`, clientKey, requestID).Scan(&r.ClientKey, &r.RequestID,
		&r.Method, &r.ParamsSHA256, &result, &isErr, &created); err != nil {
		return nil, mapErr(err)
	}
	if result.Valid {
		r.Result = json.RawMessage(result.String)
	}
	r.IsError = isErr != 0
	var err error
	if r.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	return &r, nil
}

// PutIdempotency 写入幂等记录（SPEC §5.6）。同一 key 已存在时返回 ErrDuplicate。
func (t *writeTx) PutIdempotency(r *IdempotencyRecord) error {
	var result any
	if r.Result != nil {
		result = string(r.Result)
		if !r.IsError && (r.Method == protocol.MethodTasksClaim || r.Method == protocol.MethodTasksTrack) {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(r.Result, &fields); err != nil || fields == nil {
				return errors.New("store: expected claim/track result object")
			}
			fields["lease"] = json.RawMessage(`""`)
			redacted, err := json.Marshal(fields)
			if err != nil {
				return err
			}
			result = string(redacted)
		}
	}
	_, err := t.q.ExecContext(t.ctx, `INSERT INTO idempotency(client_key, request_id, method, params_sha256, result, is_error,
		created_at) VALUES (?,?,?,?,?,?,?)`, r.ClientKey, r.RequestID, string(r.Method), r.ParamsSHA256, result,
		boolInt(r.IsError), fmtTime(r.CreatedAt))
	return mapErr(err)
}

// ---- NotifyIntent ----

const notifyCols = `id, category, item_seq, collapse_key, title, body, state, created_at, pushed_at`

func scanNotify(r scanner) (*NotifyIntent, error) {
	var n NotifyIntent
	var itemSeq sql.NullInt64
	var created string
	var pushed sql.NullString
	if err := r.Scan(&n.ID, &n.Category, &itemSeq, &n.CollapseKey, &n.Title, &n.Body, &n.State, &created, &pushed); err != nil {
		return nil, mapErr(err)
	}
	if itemSeq.Valid {
		v := itemSeq.Int64
		n.ItemSeq = &v
	}
	var err error
	if n.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	if n.PushedAt, err = parseTimePtr(pushed); err != nil {
		return nil, err
	}
	return &n, nil
}

func int64Arg(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

// NotifyIntent 按 ID 读取通知意图（SPEC §4.1.12、§12）。
func (t *readTx) NotifyIntent(id string) (*NotifyIntent, error) {
	return scanNotify(t.q.QueryRowContext(t.ctx, `SELECT `+notifyCols+` FROM notify_intents WHERE id = ?`, id))
}

// ListNotifyIntents 按条件列出通知意图，按 (created_at, id) 升序（SPEC §12.4）。
func (t *readTx) ListNotifyIntents(q NotifyQuery) ([]*NotifyIntent, error) {
	var where []string
	var args []any
	if len(q.States) > 0 {
		where = append(where, inList("state", q.States, &args))
	}
	if !q.CreatedBefore.IsZero() {
		where, args = append(where, "created_at < ?"), append(args, fmtTime(q.CreatedBefore))
	}
	query := `SELECT ` + notifyCols + ` FROM notify_intents`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY created_at, id"
	if q.Limit > 0 {
		query += " LIMIT " + strconv.Itoa(q.Limit)
	}
	rows, err := t.q.QueryContext(t.ctx, query, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []*NotifyIntent
	for rows.Next() {
		n, err := scanNotify(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, mapErr(rows.Err())
}

// InsertNotifyIntent 按 collapse_key 插入或忽略（SPEC §12.1）。新插入且为 pending 时登记到 ChangeSet.Notifies。
func (t *writeTx) InsertNotifyIntent(n *NotifyIntent) (bool, error) {
	res, err := t.q.ExecContext(t.ctx, `INSERT INTO notify_intents(`+notifyCols+`) VALUES (?,?,?,?,?,?,?,?,?)
		ON CONFLICT(collapse_key) DO NOTHING`, n.ID, n.Category, int64Arg(n.ItemSeq), n.CollapseKey, n.Title, n.Body,
		string(n.State), fmtTime(n.CreatedAt), timeArg(n.PushedAt))
	if err != nil {
		return false, mapErr(err)
	}
	k, err := res.RowsAffected()
	if err != nil {
		return false, mapErr(err)
	}
	if k == 0 {
		return false, nil
	}
	if n.State == IntentPending {
		t.changes.Notifies = append(t.changes.Notifies, n.ID)
	}
	return true, nil
}

// UpdateNotifyIntent 保存通知意图（SPEC §12.4）。
func (t *writeTx) UpdateNotifyIntent(n *NotifyIntent) error {
	res, err := t.q.ExecContext(t.ctx, `UPDATE notify_intents SET category = ?, item_seq = ?, collapse_key = ?, title = ?,
		body = ?, state = ?, created_at = ?, pushed_at = ? WHERE id = ?`, n.Category, int64Arg(n.ItemSeq), n.CollapseKey,
		n.Title, n.Body, string(n.State), fmtTime(n.CreatedAt), timeArg(n.PushedAt), n.ID)
	return affected(res, err)
}

// ---- AgentEvents ----

// AgentEvents 返回 cursor > afterCursor 的、与该智能体和事项有关的事件，按 cursor 升序（SPEC §6.7、§18.4）。
func (t *readTx) AgentEvents(itemSeq int64, clientID string, afterCursor int64) ([]AgentEvent, error) {
	rows, err := t.q.QueryContext(t.ctx, `SELECT cursor, item_seq, client_id, reason, at FROM agent_events
		WHERE item_seq = ? AND client_id = ? AND cursor > ? ORDER BY cursor, id`, itemSeq, clientID, afterCursor)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []AgentEvent
	for rows.Next() {
		var e AgentEvent
		var at string
		if err := rows.Scan(&e.Cursor, &e.ItemSeq, &e.ClientID, &e.Reason, &at); err != nil {
			return nil, mapErr(err)
		}
		if e.At, err = parseTime(at); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, mapErr(rows.Err())
}

// AppendAgentEvent 追加智能体事件（SPEC §6.7）。e.Cursor 一律填为本事务的 event_cursor。
func (t *writeTx) AppendAgentEvent(e *AgentEvent) error {
	e.Cursor = t.cursor
	if _, err := t.q.ExecContext(t.ctx, `INSERT INTO agent_events(cursor, item_seq, client_id, reason, at) VALUES (?,?,?,?,?)`,
		e.Cursor, e.ItemSeq, e.ClientID, string(e.Reason), fmtTime(e.At)); err != nil {
		return mapErr(err)
	}
	t.changes.AgentEvents = append(t.changes.AgentEvents, *e)
	return nil
}

// ---- FeishuChat ----

const chatCols = `chat_id, label, label_refreshed_at, watermark_time, watermark_message_id, msg_count`

func scanChat(r scanner) (*FeishuChat, error) {
	var c FeishuChat
	var refreshed, wm sql.NullString
	if err := r.Scan(&c.ChatID, &c.Label, &refreshed, &wm, &c.WatermarkMessageID, &c.MsgCount); err != nil {
		return nil, mapErr(err)
	}
	var err error
	if c.LabelRefreshedAt, err = parseTimePtr(refreshed); err != nil {
		return nil, err
	}
	if c.WatermarkTime, err = parseTimePtr(wm); err != nil {
		return nil, err
	}
	return &c, nil
}

// FeishuChat 读取飞书群索引（SPEC §4.1.12、§9.4.3）。
func (t *readTx) FeishuChat(chatID string) (*FeishuChat, error) {
	return scanChat(t.q.QueryRowContext(t.ctx, `SELECT `+chatCols+` FROM feishu_chats WHERE chat_id = ?`, chatID))
}

// ListFeishuChats 列出全部飞书群索引，按 chat_id 升序（SPEC §9.4.3）。
func (t *readTx) ListFeishuChats() ([]*FeishuChat, error) {
	rows, err := t.q.QueryContext(t.ctx, `SELECT `+chatCols+` FROM feishu_chats ORDER BY chat_id`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []*FeishuChat
	for rows.Next() {
		c, err := scanChat(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, mapErr(rows.Err())
}

// UpsertFeishuChat 插入或整行保存飞书群索引（SPEC §9.4.3）。
func (t *writeTx) UpsertFeishuChat(c *FeishuChat) error {
	_, err := t.q.ExecContext(t.ctx, `INSERT INTO feishu_chats(`+chatCols+`) VALUES (?,?,?,?,?,?)
		ON CONFLICT(chat_id) DO UPDATE SET label = excluded.label, label_refreshed_at = excluded.label_refreshed_at,
		watermark_time = excluded.watermark_time, watermark_message_id = excluded.watermark_message_id,
		msg_count = excluded.msg_count`, c.ChatID, c.Label, timeArg(c.LabelRefreshedAt), timeArg(c.WatermarkTime),
		c.WatermarkMessageID, c.MsgCount)
	return mapErr(err)
}

// ---- EventLog / file deletions ----

// EventLog 返回最近 limit 条活动记录，按时间升序；limit<=0 表示全部（SPEC §15）。
func (t *readTx) EventLog(limit int) ([]EventLogEntry, error) {
	q := `SELECT seq, at, text FROM event_log ORDER BY seq DESC`
	if limit > 0 {
		q += " LIMIT " + strconv.Itoa(limit)
	}
	rows, err := t.q.QueryContext(t.ctx, `SELECT seq, at, text FROM (`+q+`) ORDER BY seq ASC`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []EventLogEntry
	for rows.Next() {
		var e EventLogEntry
		var at string
		if err := rows.Scan(&e.Seq, &at, &e.Text); err != nil {
			return nil, mapErr(err)
		}
		if e.At, err = parseTime(at); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, mapErr(rows.Err())
}

// AppendEventLog 追加活动记录（SPEC §15），登记到 ChangeSet.Log。
func (t *writeTx) AppendEventLog(at time.Time, text string) error {
	var seq int64
	if err := t.q.QueryRowContext(t.ctx, `INSERT INTO event_log(at, text) VALUES (?, ?) RETURNING seq`, fmtTime(at),
		text).Scan(&seq); err != nil {
		return mapErr(err)
	}
	if _, err := t.q.ExecContext(t.ctx, `DELETE FROM event_log WHERE seq < (SELECT seq FROM event_log ORDER BY seq DESC LIMIT 1 OFFSET 499)`); err != nil {
		return mapErr(err)
	}
	t.changes.Log = append(t.changes.Log, EventLogEntry{Seq: seq, At: at.UTC().Truncate(time.Millisecond), Text: text})
	return nil
}

// PendingFileDeletions 返回待删除的文件路径，按登记顺序（SPEC §13.4 删除顺序）。
func (t *readTx) PendingFileDeletions() ([]string, error) {
	rows, err := t.q.QueryContext(t.ctx, `SELECT path FROM file_deletions ORDER BY queued_at, path`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, p)
	}
	return out, mapErr(rows.Err())
}

// QueueFileDeletion 登记待删除文件（SPEC §13.4）。重复登记无害。
func (t *writeTx) QueueFileDeletion(path string) error {
	_, err := t.q.ExecContext(t.ctx, `INSERT OR IGNORE INTO file_deletions(path, queued_at) VALUES (?, ?)`, path,
		fmtTime(time.Now()))
	return mapErr(err)
}

// ClearFileDeletion 文件删除成功后移除登记（SPEC §13.4）。不存在时无害。
func (t *writeTx) ClearFileDeletion(path string) error {
	_, err := t.q.ExecContext(t.ctx, `DELETE FROM file_deletions WHERE path = ?`, path)
	return mapErr(err)
}
