package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// BusyTimeoutMS 是每个连接的 busy_timeout（SPEC §13.1）。
const BusyTimeoutMS = 5000

// readPoolSize 是并发只读连接的上限（SPEC §13.1「读操作可以并发」）。
const readPoolSize = 16

// PresenceWriter persists a throttled heartbeat without publishing a revision (SPEC §6.3, AM-002).
type PresenceWriter interface {
	TouchLastSeen(ctx context.Context, clientID string, at time.Time) error
}

// sqlStore 是 Store 的 SQLite 实现（SPEC §5 第 1–7 步、§13.1）。
type sqlStore struct {
	opts Options

	wdb   *sql.DB   // 写库：只有一个连接
	wconn *sql.Conn // 单写入通道独占的连接，BEGIN IMMEDIATE / COMMIT 手动执行
	rdb   *sql.DB   // 读库：query_only 的连接池

	sem chan struct{} // 单写入通道（容量 1）

	mu     sync.Mutex
	after  func(Commit)
	closed bool
}

var _ Store = (*sqlStore)(nil)
var _ PresenceWriter = (*sqlStore)(nil)

// fileURI 把路径转成 SQLite URI 文件名，路径中的空格、?、#、% 都被转义（SPEC §14.1 data_dir 可含空格）。
func fileURI(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return "file:" + (&url.URL{Path: abs}).EscapedPath(), nil
}

// dsn 组装连接串（SPEC §13.1）：busy_timeout=5000ms、外键、secure_delete=ON、synchronous=FULL；
// readOnly=true 时以只读模式打开。
func dsn(path string, readOnly bool) (string, error) {
	uri, err := fileURI(path)
	if err != nil {
		return "", err
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout("+strconv.Itoa(BusyTimeoutMS)+")")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "secure_delete(ON)")
	q.Add("_pragma", "synchronous(FULL)")
	if readOnly {
		q.Set("mode", "ro")
		q.Add("_pragma", "query_only(1)")
	}
	return uri + "?" + q.Encode(), nil
}

// openWith 是 Open 的实现，migs 可由测试替换（SPEC §13.1、§13.2、§16 F8、§18.1）。
func openWith(ctx context.Context, opts Options, migs []migration) (Store, error) {
	if opts.Path == "" {
		return nil, fmt.Errorf("%w: empty path", ErrCorrupt)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.BackupDir == "" {
		opts.BackupDir = filepath.Join(filepath.Dir(opts.Path), "backups")
	}
	if err := os.MkdirAll(filepath.Dir(opts.Path), 0o700); err != nil {
		return nil, openFailure(err)
	}
	target := len(migs)

	// 第一步：不改动文件，先做 quick_check 与版本检查（§16 F8：不覆盖、不删除原文件；§13.2 版本过新拒绝写入）。
	version, fresh, err := probe(ctx, opts.Path, target)
	if err != nil {
		return nil, err
	}
	if version > target {
		return nil, fmt.Errorf("%w: database version %d, program supports %d", ErrTooNew, version, target)
	}

	if fresh {
		// 先以 0600 建空文件：SQLite 按主文件的权限创建 -wal、-shm（§17.2 数据只给本用户读写）。空文件即空库。
		f, err := os.OpenFile(opts.Path, os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			return nil, openFailure(err)
		}
		f.Close()
	}
	// §17.2：数据文件只给本用户读写；已有文件也收紧（尽力而为，-wal/-shm 随主文件权限创建）。
	_ = os.Chmod(opts.Path, 0o600)
	// 确认本用户能以读写方式打开：否则 SQLite 会静默退化为只读（例如文件属于 root），直到第一次写才失败（AM-006 P01-2）。
	if f, err := os.OpenFile(opts.Path, os.O_RDWR|syscall.O_NONBLOCK, 0); err != nil {
		return nil, openFailure(err)
	} else {
		f.Close()
	}
	wdsn, err := dsn(opts.Path, false)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	wdb, err := sql.Open("sqlite", wdsn)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	wdb.SetMaxOpenConns(1)
	wdb.SetMaxIdleConns(1)
	wdb.SetConnMaxLifetime(0)
	wdb.SetConnMaxIdleTime(0)
	wconn, err := wdb.Conn(ctx)
	if err != nil {
		wdb.Close()
		return nil, openFailure(err)
	}
	fail := func(e error) (Store, error) {
		wconn.Close()
		wdb.Close()
		return nil, e
	}

	if version < target {
		if !fresh {
			// §13.2：迁移前用 VACUUM INTO 生成一致备份（包括 WAL 中尚未 checkpoint 的事务）。
			if _, err := backupConsistent(ctx, wconn, opts.BackupDir, version, opts.Now()); err != nil {
				if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
					err = fmt.Errorf("%w: %w", ErrFull, err)
				}
				return fail(fmt.Errorf("%w: backup before migration: %w", ErrMigration, err))
			}
		}
		if err := migrate(ctx, wconn, migs, version); err != nil {
			return fail(err)
		}
	}

	var mode string
	if err := wconn.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil {
		return fail(openFailure(fmt.Errorf("journal_mode: %w", err)))
	} else if mode != "wal" {
		return fail(fmt.Errorf("%w: journal_mode=%q", ErrCorrupt, mode))
	}
	// 写入检查：目录不可写（建不了 -wal、-shm）、只读挂载等情况下取不到写锁（AM-006 P01-2）。
	if _, err := wconn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fail(openFailure(fmt.Errorf("write check: %w", err)))
	}
	if _, err := wconn.ExecContext(ctx, "ROLLBACK"); err != nil {
		return fail(openFailure(fmt.Errorf("write check: %w", err)))
	}

	rdsn, err := dsn(opts.Path, true)
	if err != nil {
		return fail(fmt.Errorf("%w: %v", ErrCorrupt, err))
	}
	rdb, err := sql.Open("sqlite", rdsn)
	if err != nil {
		return fail(fmt.Errorf("%w: %v", ErrCorrupt, err))
	}
	rdb.SetMaxOpenConns(readPoolSize)
	rdb.SetMaxIdleConns(4)
	if err := rdb.PingContext(ctx); err != nil {
		rdb.Close()
		return fail(openFailure(err))
	}
	return &sqlStore{opts: opts, wdb: wdb, wconn: wconn, rdb: rdb, sem: make(chan struct{}, 1)}, nil
}

// probe 以只读方式打开数据库做 PRAGMA quick_check，返回 user_version 以及是否为全新的空库（SPEC §16 F8、§13.2）。
// 只读连接不会写主文件（关闭时也不会把 WAL checkpoint 回主文件），所以损坏或版本过新的文件保持原样。
func probe(ctx context.Context, path string, target int) (version int, fresh bool, err error) {
	fi, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, true, nil
	} else if err != nil {
		return 0, false, openFailure(err)
	}
	if !fi.Mode().IsRegular() {
		return 0, false, fmt.Errorf("%w: %s is not a regular file", ErrUnavailable, path)
	}
	// 先确认本用户能读这个文件：权限不足不是损坏（AM-006 P01-2）。
	f, err := os.Open(path)
	if err != nil {
		return 0, false, openFailure(err)
	}
	f.Close()
	uri, err := fileURI(path)
	if err != nil {
		return 0, false, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout("+strconv.Itoa(BusyTimeoutMS)+")")
	db, err := sql.Open("sqlite", uri+"?"+q.Encode())
	if err != nil {
		return 0, false, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	rows, err := db.QueryContext(ctx, "PRAGMA quick_check")
	if err != nil {
		return 0, false, openFailure(fmt.Errorf("quick_check: %w", err))
	}
	var results []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			rows.Close()
			return 0, false, fmt.Errorf("%w: quick_check: %v", ErrCorrupt, err)
		}
		results = append(results, s)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, false, fmt.Errorf("%w: quick_check: %v", ErrCorrupt, err)
	}
	rows.Close()
	if len(results) != 1 || results[0] != "ok" {
		return 0, false, fmt.Errorf("%w: quick_check: %v", ErrCorrupt, results)
	}
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, false, fmt.Errorf("%w: user_version: %v", ErrCorrupt, err)
	}
	if version < 0 {
		return 0, false, fmt.Errorf("%w: negative database version %d", ErrCorrupt, version)
	}
	if version > 0 && version <= target {
		var storedVersion int
		var instance string
		var next, maxSeq, cursor int64
		err := db.QueryRowContext(ctx, `SELECT (SELECT value FROM meta WHERE key='schema_version'),
			(SELECT value FROM meta WHERE key='instance_id'), (SELECT value FROM meta WHERE key='next_item_seq'),
			(SELECT coalesce(max(seq),0) FROM items), (SELECT value FROM meta WHERE key='event_cursor')`).Scan(&storedVersion, &instance, &next, &maxSeq, &cursor)
		if err != nil || storedVersion != version || instance == "" || next <= maxSeq || cursor < 0 {
			return 0, false, fmt.Errorf("%w: inconsistent database metadata (version %d): %v", ErrCorrupt, version, err)
		}
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master").Scan(&n); err != nil {
		return 0, false, fmt.Errorf("%w: sqlite_master: %v", ErrCorrupt, err)
	}
	if version == 0 && n != 0 {
		return 0, false, fmt.Errorf("%w: unversioned nonempty database", ErrCorrupt)
	}
	return version, version == 0, nil
}

// SetAfterCommit 登记提交回调（SPEC §6.6 第 5 步、§18.4）。
func (s *sqlStore) SetAfterCommit(fn func(Commit)) {
	s.mu.Lock()
	s.after = fn
	s.mu.Unlock()
}

func (s *sqlStore) acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil { // select 在两者都就绪时随机选，先单独检查取消
		return err
	}
	select {
	case s.sem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		<-s.sem
		return errClosed
	}
	return nil
}

var errClosed = errors.New("store: closed")

// Write 在单写入通道里执行 fn（SPEC §5 第 1–7 步、§6.7、§13.1）。
func (s *sqlStore) Write(ctx context.Context, fn func(tx WriteTx) error) (Commit, error) {
	return s.write(ctx, fn, false)
}

// TouchLastSeen updates only the heartbeat field on the serialized writer (SPEC §6.3).
func (s *sqlStore) TouchLastSeen(ctx context.Context, clientID string, at time.Time) error {
	_, err := s.write(ctx, func(w WriteTx) error {
		t := w.(*writeTx)
		res, err := t.q.ExecContext(t.ctx, `UPDATE clients SET last_seen_at = ? WHERE id = ?`, fmtTime(at), clientID)
		return affected(res, err)
	}, true)
	return err
}

func (s *sqlStore) write(ctx context.Context, fn func(tx WriteTx) error, quiet bool) (c Commit, err error) {
	if err := s.acquire(ctx); err != nil {
		return Commit{}, err
	}
	defer func() { <-s.sem }()
	// 事务开始后不再响应取消：要么完整提交，要么在这里显式回滚（避免中途被中断而结果不明）。
	bg := context.WithoutCancel(ctx)
	if _, err := s.wconn.ExecContext(bg, "BEGIN IMMEDIATE"); err != nil {
		return Commit{}, mapErr(err)
	}
	open := true
	defer func() {
		if open {
			_, _ = s.wconn.ExecContext(bg, "ROLLBACK")
		}
	}()
	// 外层 savepoint 用来在提交前确认事务仍然存活：SQLITE_FULL、IOERR 等错误会让 SQLite 回滚整个事务，
	// 之后的语句会以自动提交方式执行。guard 在出现这类错误后拒绝执行任何语句（§16 F9：事务回滚）。
	if _, err := s.wconn.ExecContext(bg, "SAVEPOINT live"); err != nil {
		return Commit{}, mapErr(err)
	}
	tx := &writeTx{s: s}
	defer func() { tx.poison = sql.ErrTxDone }()
	tx.readTx = readTx{ctx: bg, q: &guard{c: s.wconn, t: tx}}
	cur, err := tx.metaInt(MetaEventCursor)
	if err != nil {
		return Commit{}, tx.failure(err)
	}
	if cur < 0 || cur == math.MaxInt64 {
		return Commit{}, fmt.Errorf("%w: invalid event cursor", ErrCorrupt)
	}
	if quiet {
		tx.cursor = cur
	} else {
		tx.cursor = cur + 1
	}
	if err := fn(tx); err != nil {
		return Commit{}, tx.failure(err)
	}
	if tx.poison != nil {
		return Commit{}, tx.poison
	}
	if _, err := tx.q.ExecContext(bg, "RELEASE live"); err != nil {
		return Commit{}, tx.failure(mapErr(err))
	}
	if !quiet {
		// §5 第 6 步：推进全局事件序号。
		if err := tx.setMeta(MetaEventCursor, strconv.FormatInt(tx.cursor, 10)); err != nil {
			return Commit{}, tx.failure(err)
		}
	}
	if s.opts.BeforeCommit != nil {
		if err := s.opts.BeforeCommit(); err != nil {
			return Commit{}, err
		}
	}
	if _, err := tx.q.ExecContext(bg, "COMMIT"); err != nil {
		return Commit{}, tx.failure(mapErr(err))
	}
	open = false
	tx.poison = sql.ErrTxDone
	if quiet {
		return Commit{}, nil
	}
	c = Commit{Cursor: tx.cursor, Changes: tx.changes}
	s.mu.Lock()
	after := s.after
	s.mu.Unlock()
	if after != nil {
		// 仍持有写入通道：回调按 cursor 递增的顺序执行（§6.6、§18.4）。
		after(c)
	}
	return c, nil
}

// Read 在只读事务里执行 fn（SPEC §6.6、§6.7、§13.1）。第一条语句读取 event_cursor，
// 从这一刻起整个事务看到同一个 WAL 快照，Cursor() 与读到的数据对应同一时刻。
func (s *sqlStore) Read(ctx context.Context, fn func(tx ReadTx) error) error {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return errClosed
	}
	stx, err := s.rdb.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return mapErr(err)
	}
	defer stx.Rollback()
	tx := &readTx{ctx: ctx, q: plainQ{stx}}
	if tx.cursor, err = tx.metaInt(MetaEventCursor); err != nil {
		return err
	}
	return fn(tx)
}

// Checkpoint 执行 wal_checkpoint(TRUNCATE)、VACUUM，再 TRUNCATE 一次（SPEC §13.4 清除全部数据之后）。
// WAL 模式下 VACUUM 的结果先写进 WAL，所以最后一次 checkpoint 才把旧页彻底从磁盘上抹掉。
func (s *sqlStore) Checkpoint(ctx context.Context) error {
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer func() { <-s.sem }()
	if err := s.checkpointTruncate(ctx); err != nil {
		return err
	}
	if _, err := s.wconn.ExecContext(ctx, "VACUUM"); err != nil {
		return mapErr(err)
	}
	return s.checkpointTruncate(ctx)
}

func (s *sqlStore) checkpointTruncate(ctx context.Context) error {
	var busy, logFrames, done int
	if err := s.wconn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &done); err != nil {
		return mapErr(err)
	}
	if busy != 0 {
		return fmt.Errorf("store: wal_checkpoint(TRUNCATE) blocked by readers")
	}
	return nil
}

// Close 关闭数据库（SPEC §13.1）。会等待正在进行的写事务结束。
func (s *sqlStore) Close() error {
	s.sem <- struct{}{}
	defer func() { <-s.sem }()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	err := errors.Join(s.rdb.Close(), s.wconn.Close(), s.wdb.Close())
	return err
}

// openFailure 归类打开阶段的错误（SPEC §16 F8、AM-006 P01-2）：权限不足、路径不可访问、只读文件系统等
// 非损坏原因包装为 ErrUnavailable，其余包装为 ErrCorrupt。
// 磁盘满时同时包装 ErrFull（§16 F9），调用方可据此给出「磁盘空间不足」；ctx 取消时保留 ctx 的错误。
func openFailure(err error) error {
	mapped := mapErr(err)
	switch {
	case errors.Is(mapped, ErrFull):
		return fmt.Errorf("%w: %w", ErrUnavailable, mapped)
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return fmt.Errorf("%w: %w: %v", ErrUnavailable, ErrFull, err)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	case unavailableCause(err):
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return fmt.Errorf("%w: %v", ErrCorrupt, mapped)
}

// unavailableCause 报告 err 是否属于“无法访问”而不是“文件损坏”。
func unavailableCause(err error) bool {
	for _, e := range []error{fs.ErrPermission, syscall.ENOTDIR, syscall.ELOOP, syscall.EROFS, syscall.ENAMETOOLONG} {
		if errors.Is(err, e) {
			return true
		}
	}
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() & 0xff {
		case sqlite3.SQLITE_CANTOPEN, sqlite3.SQLITE_PERM, sqlite3.SQLITE_AUTH, sqlite3.SQLITE_READONLY,
			sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED:
			return true
		}
	}
	return false
}

// mapErr 把驱动错误折算为本包的哨兵错误（SPEC §16 F8、F9）：
// 查无此行 → ErrNotFound；SQLITE_FULL、写文件出错 → ErrFull；唯一约束 → ErrDuplicate；损坏 → ErrCorrupt。
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	var se *sqlite.Error
	if errors.As(err, &se) {
		code := se.Code()
		switch {
		case code&0xff == sqlite3.SQLITE_FULL, code == sqlite3.SQLITE_IOERR_WRITE, code == sqlite3.SQLITE_IOERR_FSYNC:
			return fmt.Errorf("%w: %v", ErrFull, err)
		case code == sqlite3.SQLITE_CONSTRAINT_UNIQUE, code == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
			return fmt.Errorf("%w: %v", ErrDuplicate, err)
		case code&0xff == sqlite3.SQLITE_CORRUPT, code&0xff == sqlite3.SQLITE_NOTADB:
			return fmt.Errorf("%w: %v", ErrCorrupt, err)
		}
	}
	return err
}

// guard 包装写连接（SPEC §16 F9）：一旦出现会让 SQLite 回滚整个事务的错误，之后本事务的语句一律拒绝执行，
// 避免它们以自动提交方式落盘。
type guard struct {
	c *sql.Conn
	t *writeTx
}

func (g *guard) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if g.t.poison != nil {
		return nil, g.t.poison
	}
	res, err := g.c.ExecContext(ctx, query, args...)
	g.t.observe(err)
	return res, err
}

func (g *guard) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if g.t.poison != nil {
		return nil, g.t.poison
	}
	rows, err := g.c.QueryContext(ctx, query, args...)
	g.t.observe(err)
	return rows, err
}

func (g *guard) QueryRowContext(ctx context.Context, query string, args ...any) scanner {
	if g.t.poison != nil {
		return errRow{g.t.poison}
	}
	return observedRow{r: g.c.QueryRowContext(ctx, query, args...), t: g.t}
}

// errRow 是失效事务里不执行语句的结果。
type errRow struct{ err error }

func (r errRow) Scan(...any) error { return r.err }

// observedRow 在 Scan 时检查错误是否让事务失效。
type observedRow struct {
	r *sql.Row
	t *writeTx
}

func (r observedRow) Scan(dest ...any) error {
	err := r.r.Scan(dest...)
	r.t.observe(err)
	return err
}

// txFatal 报告 err 是否会（或可能会）让 SQLite 回滚整个事务（https://sqlite.org/lang_transaction.html
// “Response To Errors Within A Transaction”）：FULL、IOERR、BUSY、NOMEM、INTERRUPT，以及损坏。
func txFatal(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrFull) || errors.Is(err, ErrCorrupt) {
		return true
	}
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() & 0xff {
		case sqlite3.SQLITE_FULL, sqlite3.SQLITE_IOERR, sqlite3.SQLITE_BUSY, sqlite3.SQLITE_NOMEM,
			sqlite3.SQLITE_INTERRUPT, sqlite3.SQLITE_CORRUPT, sqlite3.SQLITE_NOTADB:
			return true
		}
	}
	return false
}
