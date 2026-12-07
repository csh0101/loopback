package store

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// AM-041 W0：候选事务接口与行类型。只冻结签名；SQL 读写、清除和导出在 W1 接入。
// 现有 ReadTx / WriteTx 不变，研究 handler 通过类型断言取得下列扩展接口。

// ResearchCandidateState 是候选组状态（SPEC §4.2）。
type ResearchCandidateState string

// ResearchCandidateState 取值。
const (
	ResearchCandidateNew      ResearchCandidateState = "new"
	ResearchCandidateIgnored  ResearchCandidateState = "ignored"
	ResearchCandidateLaunched ResearchCandidateState = "launched"
)

// ResearchCandidate 是候选组行（SPEC §4.2）。它不是 Item，不持有租约，也不占事项序号。
type ResearchCandidate struct {
	Seq            int64
	ID             string
	State          ResearchCandidateState
	Title          string
	Version        int64
	ItemSeq        *int64
	DuplicateCount int
	FirstSeenAt    time.Time
	LastAddedAt    time.Time
	IgnoredAt      *time.Time
	LaunchedAt     *time.Time
}

// ResearchFavorite 是规范化后的收藏行（SPEC §4.2）。不保存正文、摘要、封面或原始 JSON。
type ResearchFavorite struct {
	ID           string
	CandidateSeq int64
	Ord          int
	FoloRef      string
	DedupKey     string
	URL          *string
	Title        string
	AuthorLabel  *string
	PublishedAt  *time.Time
	FavoritedAt  time.Time
	ReceivedAt   time.Time
}

// ResearchCandidateQuery 限定候选状态与条数。零值表示全部状态、不限条数；列表按 last_added_at 降序。
type ResearchCandidateQuery struct {
	States []ResearchCandidateState
	Limit  int
}

// ResearchReader 是候选、收藏、游标和活动记录的只读接缝（AM-041）。
// 单条查找不存在返回 ErrNotFound；逻辑上应唯一却出现多行返回 ErrDuplicate。
type ResearchReader interface {
	ResearchCandidate(id string) (*ResearchCandidate, error)
	ResearchCandidateBySeq(seq int64) (*ResearchCandidate, error)
	ResearchFavoriteByFoloRef(foloRef string) (*ResearchFavorite, error)
	ResearchFavoriteByDedupKey(dedupKey string) (*ResearchFavorite, error)
	ListResearchCandidates(q ResearchCandidateQuery) ([]*ResearchCandidate, error)
	ListResearchFavorites(candidateSeq int64) ([]*ResearchFavorite, error)
	CountResearchCandidates(state ResearchCandidateState) (int, error)
	// EventLogFiltered 按内部 research 标记过滤后再取 limit 条；includeResearch=false 时可见条数可少于 limit。
	EventLogFiltered(limit int, includeResearch bool) ([]EventLogEntry, error)
}

// ResearchReadTx 在现有只读事务上增加研究读取能力（AM-041）。
type ResearchReadTx interface {
	ReadTx
	ResearchReader
}

// ResearchWriteTx 在现有单写事务上增加候选、收藏、研究活动记录和清除能力（AM-041）。
// 写方法与现有事务同一风格：自动登记 ChangeSet；任一步失败由调用方回滚整个事务。
type ResearchWriteTx interface {
	WriteTx
	ResearchReader

	InsertResearchCandidate(c *ResearchCandidate) error
	UpdateResearchCandidate(c *ResearchCandidate) error
	// DeleteResearchCandidate 删除候选并级联删除收藏；用于 data.clear，不是“处理完消失”的日常路径。
	DeleteResearchCandidate(seq int64) error
	InsertResearchFavorite(f *ResearchFavorite) error
	UpdateResearchFavorite(f *ResearchFavorite) error
	DeleteResearchFavorite(id string) error
	// AppendResearchEventLog 写 research=1 的内部活动记录；线上 LogLine 不变。
	AppendResearchEventLog(at time.Time, text string) error
	// DeleteMeta 删除非托管 Meta 键；W1 的 data.clear 用它清空 folo.sync.*。
	DeleteMeta(key string) error
	// ClearResearchData 删除全部状态的候选、收藏及两个同步 Meta 键；不删除事项。
	ClearResearchData() error
}

// ResearchMetaCursor 与 ResearchMetaSyncedAt 是持久化同步游标和最近成功同步时间（AM-041 / I-R-12）。
const (
	ResearchMetaCursor   = "folo.sync.cursor"
	ResearchMetaSyncedAt = "folo.sync.synced_at"
)

// ResearchJSONSchemaVersion 是 items.research_json 的冻结版本（AM-041）。
const ResearchJSONSchemaVersion = 1

// ---- AM-041 F1：候选与收藏 SQL ----

const researchCandidateCols = `seq,id,state,title,version,item_seq,duplicate_count,first_seen_at,last_added_at,ignored_at,launched_at`

func scanResearchCandidate(r scanner) (*ResearchCandidate, error) {
	var (
		c                    ResearchCandidate
		itemSeq              sql.NullInt64
		ignored, launched    sql.NullString
		firstSeen, lastAdded string
	)
	if err := r.Scan(&c.Seq, &c.ID, &c.State, &c.Title, &c.Version, &itemSeq, &c.DuplicateCount, &firstSeen, &lastAdded, &ignored, &launched); err != nil {
		return nil, mapErr(err)
	}
	if itemSeq.Valid {
		v := itemSeq.Int64
		c.ItemSeq = &v
	}
	var err error
	if c.FirstSeenAt, err = parseTime(firstSeen); err != nil {
		return nil, err
	}
	if c.LastAddedAt, err = parseTime(lastAdded); err != nil {
		return nil, err
	}
	if c.IgnoredAt, err = parseTimePtr(ignored); err != nil {
		return nil, err
	}
	if c.LaunchedAt, err = parseTimePtr(launched); err != nil {
		return nil, err
	}
	return &c, nil
}

func researchItemSeqArg(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

const researchFavoriteCols = `id,candidate_seq,ord,folo_ref,dedup_key,url,title,author_label,published_at,favorited_at,received_at`

func scanResearchFavorite(r scanner) (*ResearchFavorite, error) {
	var (
		f                      ResearchFavorite
		url, author, published sql.NullString
		favorited, received    string
	)
	if err := r.Scan(&f.ID, &f.CandidateSeq, &f.Ord, &f.FoloRef, &f.DedupKey, &url, &f.Title, &author, &published, &favorited, &received); err != nil {
		return nil, mapErr(err)
	}
	f.URL, f.AuthorLabel = strPtr(url), strPtr(author)
	var err error
	if f.PublishedAt, err = parseTimePtr(published); err != nil {
		return nil, err
	}
	if f.FavoritedAt, err = parseTime(favorited); err != nil {
		return nil, err
	}
	if f.ReceivedAt, err = parseTime(received); err != nil {
		return nil, err
	}
	return &f, nil
}

func (t *readTx) ResearchCandidate(id string) (*ResearchCandidate, error) {
	return scanResearchCandidate(t.q.QueryRowContext(t.ctx, `SELECT `+researchCandidateCols+` FROM research_candidates WHERE id = ?`, id))
}

func (t *readTx) ResearchCandidateBySeq(seq int64) (*ResearchCandidate, error) {
	return scanResearchCandidate(t.q.QueryRowContext(t.ctx, `SELECT `+researchCandidateCols+` FROM research_candidates WHERE seq = ?`, seq))
}

func (t *readTx) researchFavoriteOne(query string, args ...any) (*ResearchFavorite, error) {
	rows, err := t.q.QueryContext(t.ctx, query+` LIMIT 2`, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []*ResearchFavorite
	for rows.Next() {
		f, err := scanResearchFavorite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	if err := mapErr(rows.Err()); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, ErrNotFound
	}
	if len(out) != 1 {
		return nil, ErrDuplicate
	}
	return out[0], nil
}

func (t *readTx) ResearchFavoriteByFoloRef(foloRef string) (*ResearchFavorite, error) {
	return t.researchFavoriteOne(`SELECT `+researchFavoriteCols+` FROM folo_favorites WHERE folo_ref = ?`, foloRef)
}

func (t *readTx) ResearchFavoriteByDedupKey(dedupKey string) (*ResearchFavorite, error) {
	return t.researchFavoriteOne(`SELECT `+researchFavoriteCols+` FROM folo_favorites WHERE dedup_key = ?`, dedupKey)
}

func (t *readTx) ListResearchCandidates(q ResearchCandidateQuery) ([]*ResearchCandidate, error) {
	query := `SELECT ` + researchCandidateCols + ` FROM research_candidates`
	var args []any
	if len(q.States) > 0 {
		query += ` WHERE ` + inList("state", q.States, &args)
	}
	query += ` ORDER BY last_added_at DESC, seq DESC`
	if q.Limit > 0 {
		query += ` LIMIT ` + strconv.Itoa(q.Limit)
	}
	rows, err := t.q.QueryContext(t.ctx, query, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []*ResearchCandidate
	for rows.Next() {
		c, err := scanResearchCandidate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, mapErr(rows.Err())
}

func (t *readTx) ListResearchFavorites(candidateSeq int64) ([]*ResearchFavorite, error) {
	rows, err := t.q.QueryContext(t.ctx, `SELECT `+researchFavoriteCols+` FROM folo_favorites WHERE candidate_seq = ? ORDER BY ord`, candidateSeq)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []*ResearchFavorite
	for rows.Next() {
		f, err := scanResearchFavorite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, mapErr(rows.Err())
}

func (t *readTx) CountResearchCandidates(state ResearchCandidateState) (int, error) {
	query := `SELECT count(*) FROM research_candidates`
	var args []any
	if state != "" {
		query += ` WHERE state = ?`
		args = append(args, string(state))
	}
	var n int
	if err := t.q.QueryRowContext(t.ctx, query, args...).Scan(&n); err != nil {
		return 0, mapErr(err)
	}
	return n, nil
}

func scanEventLog(r scanner) (EventLogEntry, error) {
	var e EventLogEntry
	var at string
	if err := r.Scan(&e.Seq, &at, &e.Text, &e.Research); err != nil {
		return e, mapErr(err)
	}
	var err error
	if e.At, err = parseTime(at); err != nil {
		return e, err
	}
	return e, nil
}

func (t *readTx) EventLogFiltered(limit int, includeResearch bool) ([]EventLogEntry, error) {
	q := `SELECT seq, at, text, research FROM event_log WHERE (research = 0 OR ?) ORDER BY seq DESC`
	if limit > 0 {
		q += ` LIMIT ` + strconv.Itoa(limit)
	}
	rows, err := t.q.QueryContext(t.ctx, `SELECT seq, at, text, research FROM (`+q+`) ORDER BY seq ASC`, includeResearch)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []EventLogEntry
	for rows.Next() {
		e, err := scanEventLog(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, mapErr(rows.Err())
}

func (t *writeTx) InsertResearchCandidate(c *ResearchCandidate) error {
	var seqArg any
	if c.Seq > 0 {
		seqArg = c.Seq
	}
	err := t.q.QueryRowContext(t.ctx, `INSERT INTO research_candidates(seq,id,state,title,version,item_seq,duplicate_count,first_seen_at,last_added_at,ignored_at,launched_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?) RETURNING seq`, seqArg, c.ID, string(c.State), c.Title, c.Version, researchItemSeqArg(c.ItemSeq), c.DuplicateCount,
		fmtTime(c.FirstSeenAt), fmtTime(c.LastAddedAt), timeArg(c.IgnoredAt), timeArg(c.LaunchedAt)).Scan(&c.Seq)
	if err != nil {
		return mapErr(err)
	}
	t.changes.ResearchCandidates = true
	return nil
}

func (t *writeTx) UpdateResearchCandidate(c *ResearchCandidate) error {
	res, err := t.q.ExecContext(t.ctx, `UPDATE research_candidates SET id=?,state=?,title=?,version=?,item_seq=?,duplicate_count=?,first_seen_at=?,last_added_at=?,ignored_at=?,launched_at=? WHERE seq=?`,
		c.ID, string(c.State), c.Title, c.Version, researchItemSeqArg(c.ItemSeq), c.DuplicateCount, fmtTime(c.FirstSeenAt), fmtTime(c.LastAddedAt), timeArg(c.IgnoredAt), timeArg(c.LaunchedAt), c.Seq)
	if err := affected(res, err); err != nil {
		return err
	}
	t.changes.ResearchCandidates = true
	return nil
}

func (t *writeTx) DeleteResearchCandidate(seq int64) error {
	res, err := t.q.ExecContext(t.ctx, `DELETE FROM research_candidates WHERE seq = ?`, seq)
	if err := affected(res, err); err != nil {
		return err
	}
	t.changes.ResearchCandidates = true
	return nil
}

func (t *writeTx) InsertResearchFavorite(f *ResearchFavorite) error {
	_, err := t.q.ExecContext(t.ctx, `INSERT INTO folo_favorites(id,candidate_seq,ord,folo_ref,dedup_key,url,title,author_label,published_at,favorited_at,received_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`, f.ID, f.CandidateSeq, f.Ord, f.FoloRef, f.DedupKey, strArg(f.URL), f.Title, strArg(f.AuthorLabel), timeArg(f.PublishedAt), fmtTime(f.FavoritedAt), fmtTime(f.ReceivedAt))
	if err != nil {
		return mapErr(err)
	}
	t.changes.ResearchCandidates = true
	return nil
}

func (t *writeTx) UpdateResearchFavorite(f *ResearchFavorite) error {
	res, err := t.q.ExecContext(t.ctx, `UPDATE folo_favorites SET candidate_seq=?,ord=?,folo_ref=?,dedup_key=?,url=?,title=?,author_label=?,published_at=?,favorited_at=?,received_at=? WHERE id=?`,
		f.CandidateSeq, f.Ord, f.FoloRef, f.DedupKey, strArg(f.URL), f.Title, strArg(f.AuthorLabel), timeArg(f.PublishedAt), fmtTime(f.FavoritedAt), fmtTime(f.ReceivedAt), f.ID)
	if err := affected(res, err); err != nil {
		return err
	}
	t.changes.ResearchCandidates = true
	return nil
}

func (t *writeTx) DeleteResearchFavorite(id string) error {
	res, err := t.q.ExecContext(t.ctx, `DELETE FROM folo_favorites WHERE id = ?`, id)
	if err := affected(res, err); err != nil {
		return err
	}
	t.changes.ResearchCandidates = true
	return nil
}

func (t *writeTx) AppendResearchEventLog(at time.Time, text string) error {
	var seq int64
	if err := t.q.QueryRowContext(t.ctx, `INSERT INTO event_log(at,text,research) VALUES(?,?,1) RETURNING seq`, fmtTime(at), text).Scan(&seq); err != nil {
		return mapErr(err)
	}
	if _, err := t.q.ExecContext(t.ctx, `DELETE FROM event_log WHERE seq < (SELECT seq FROM event_log ORDER BY seq DESC LIMIT 1 OFFSET 499)`); err != nil {
		return mapErr(err)
	}
	t.changes.Log = append(t.changes.Log, EventLogEntry{Seq: seq, At: at.UTC().Truncate(time.Millisecond), Text: text, Research: true})
	return nil
}

func (t *writeTx) DeleteMeta(key string) error {
	switch key {
	case MetaSchemaVersion, MetaInstanceID, MetaNextItemSeq, MetaEventCursor:
		return fmt.Errorf("store: %s is managed by the store", key)
	}
	_, err := t.q.ExecContext(t.ctx, `DELETE FROM meta WHERE key = ?`, key)
	return mapErr(err)
}

func (t *writeTx) ClearResearchData() error {
	for _, q := range []string{`DELETE FROM folo_favorites`, `DELETE FROM research_candidates`,
		`DELETE FROM meta WHERE key IN (?, ?)`} {
		args := []any{}
		if len(args) == 0 && strings.Contains(q, "IN") {
			args = append(args, ResearchMetaCursor, ResearchMetaSyncedAt)
		}
		if _, err := t.q.ExecContext(t.ctx, q, args...); err != nil {
			return mapErr(err)
		}
	}
	t.changes.ResearchCandidates = true
	return nil
}
