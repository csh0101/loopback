package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/oklog/ulid/v2"
)

// BackupKeep 是迁移前备份保留的份数（SPEC §13.2）。
const BackupKeep = 3

// migration 是一个编号递增、只能向前的迁移（SPEC §13.2）。第 i 个元素把版本从 i 升到 i+1。
type migration struct {
	name string
	up   func(ctx context.Context, q querier) error
}

// execAll 返回依次执行 stmts 的迁移函数。
func execAll(stmts ...string) func(ctx context.Context, q querier) error {
	return func(ctx context.Context, q querier) error {
		for _, s := range stmts {
			if _, err := q.ExecContext(ctx, s); err != nil {
				return fmt.Errorf("%s: %w", firstLine(s), err)
			}
		}
		return nil
	}
}

func firstLine(s string) string {
	for i, r := range s {
		if r == '\n' && i > 0 {
			return s[:i]
		}
	}
	return s
}

// migrations 是全部迁移，len(migrations) 必须等于 SchemaVersion（SPEC §13.2）。
var migrations = []migration{
	{name: "v1 initial schema (§4, §6.7 agent_events, §13.1 uploads, §13.4 file_deletions)", up: execAll(schemaV1...)},
	{name: "v2 item identities and open exchanges", up: execAll(
		`CREATE TABLE reserved_item_seqs (seq INTEGER PRIMARY KEY) STRICT`,
		`CREATE UNIQUE INDEX exchanges_open ON exchanges(item_seq) WHERE answer IS NULL AND withdrawn = 0`,
		`CREATE INDEX uploads_item ON uploads(item_seq)`,
	)},
	// v3（AM-006 P01-3）：成果作废时间，P09 据此在撤销窗口之后物理删除（§5.7、§13.3）。NULL 表示未作废。
	{name: "v3 artifacts.orphaned_at", up: execAll(
		`ALTER TABLE artifacts ADD COLUMN orphaned_at TEXT`,
	)},
	// v4（AM-041 W0 空壳）：研究候选、收藏、简报与活动可见性的结构先落地；
	// 候选事务、简报 tx 读写、清除/导出和 EnsureBuiltin(src_folo) 在 W1 接入。
	{name: "v4 folo research shell", up: execAll(
		`CREATE TABLE research_candidates (
			seq             INTEGER PRIMARY KEY,
			id              TEXT NOT NULL UNIQUE,
			state           TEXT NOT NULL,
			title           TEXT NOT NULL,
			version         INTEGER NOT NULL DEFAULT 1,
			item_seq        INTEGER REFERENCES items(seq) ON DELETE CASCADE,
			duplicate_count INTEGER NOT NULL DEFAULT 0,
			first_seen_at   TEXT NOT NULL,
			last_added_at   TEXT NOT NULL,
			ignored_at      TEXT,
			launched_at     TEXT
		) STRICT`,
		`CREATE UNIQUE INDEX research_candidates_item ON research_candidates(item_seq) WHERE item_seq IS NOT NULL`,
		`CREATE INDEX research_candidates_state ON research_candidates(state, last_added_at)`,
		`CREATE TABLE folo_favorites (
			id            TEXT PRIMARY KEY,
			candidate_seq INTEGER NOT NULL REFERENCES research_candidates(seq) ON DELETE CASCADE,
			ord           INTEGER NOT NULL,
			folo_ref      TEXT NOT NULL,
			dedup_key     TEXT NOT NULL,
			url           TEXT,
			title         TEXT NOT NULL,
			author_label  TEXT,
			published_at  TEXT,
			favorited_at  TEXT NOT NULL,
			received_at   TEXT NOT NULL
		) STRICT`,
		`CREATE UNIQUE INDEX folo_favorites_ref ON folo_favorites(folo_ref)`,
		`CREATE INDEX folo_favorites_dedup ON folo_favorites(dedup_key)`,
		`CREATE INDEX folo_favorites_candidate ON folo_favorites(candidate_seq, ord)`,
		`ALTER TABLE items ADD COLUMN research_json TEXT`,
		`ALTER TABLE event_log ADD COLUMN research INTEGER NOT NULL DEFAULT 0`,
	)},
}

// schemaV1 覆盖 SPEC §4 的全部实体，另加 agent_events（§6.7）、uploads（§13.1）、file_deletions（§13.4）。
// 时间一律存 UTC RFC 3339 毫秒字符串（§4.2），定长，可直接按字符串比较大小。
var schemaV1 = []string{
	`CREATE TABLE meta (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	) STRICT`,

	`CREATE TABLE items (
		seq                 INTEGER PRIMARY KEY,
		kind                TEXT    NOT NULL,
		state               TEXT    NOT NULL,
		title               TEXT    NOT NULL,
		summary             TEXT    NOT NULL,
		origin_json         TEXT    NOT NULL,
		origin_source_id    TEXT,
		ref_key             TEXT    NOT NULL DEFAULT '',
		assignee_client_id  TEXT,
		holder_client_id    TEXT,
		executor_client_id  TEXT,
		lease_hash          TEXT,
		claim_gen           INTEGER NOT NULL DEFAULT 0,
		round               INTEGER NOT NULL DEFAULT 1,
		plan_json           TEXT    NOT NULL DEFAULT 'null',
		progress_text       TEXT    NOT NULL DEFAULT '',
		progress_at         TEXT,
		progress_rev        INTEGER NOT NULL DEFAULT 0,
		rework_feedback     TEXT,
		resume_json         TEXT,
		snooze_until        TEXT,
		snooze_option       TEXT,
		snooze_label        TEXT,
		snooze_resume_state TEXT,
		wait_on_label       TEXT,
		alert_code          TEXT,
		alert_subject_id    TEXT,
		alert_message       TEXT,
		alert_affected_json TEXT,
		tracked             INTEGER NOT NULL DEFAULT 0,
		reminded_round      INTEGER NOT NULL DEFAULT 0,
		created_at          TEXT    NOT NULL,
		updated_at          TEXT    NOT NULL,
		state_entered_at    TEXT    NOT NULL,
		group_entered_at    TEXT    NOT NULL,
		closed_at           TEXT,
		close_reason        TEXT,
		version             INTEGER NOT NULL DEFAULT 0
	) STRICT`,
	// §5.6 items.push 去重、§16 F12：同一来源内 ref_key 唯一（空串不参与）。
	`CREATE UNIQUE INDEX items_ref ON items(origin_source_id, ref_key) WHERE ref_key <> ''`,
	// I-10：每个 (alert.code, alert.subject_id) 至多一个未解决的系统提醒。
	`CREATE UNIQUE INDEX items_open_alert ON items(alert_code, alert_subject_id)
		WHERE kind = 'alert' AND state <> 'resolved'`,
	`CREATE INDEX items_state ON items(state)`,
	`CREATE INDEX items_holder ON items(holder_client_id) WHERE holder_client_id IS NOT NULL`,
	`CREATE INDEX items_assignee ON items(assignee_client_id) WHERE assignee_client_id IS NOT NULL`,
	`CREATE INDEX items_executor ON items(executor_client_id) WHERE executor_client_id IS NOT NULL`,
	`CREATE INDEX items_source ON items(origin_source_id)`,
	`CREATE INDEX items_closed ON items(closed_at, seq) WHERE closed_at IS NOT NULL`,
	`CREATE INDEX items_snooze ON items(snooze_until) WHERE state = 'snoozed'`,

	`CREATE TABLE timeline (
		item_seq  INTEGER NOT NULL REFERENCES items(seq) ON DELETE CASCADE,
		seq       INTEGER NOT NULL,
		at        TEXT    NOT NULL,
		actor     TEXT    NOT NULL,
		type      TEXT    NOT NULL,
		text      TEXT    NOT NULL,
		data_json TEXT    NOT NULL,
		cursor    INTEGER NOT NULL,
		PRIMARY KEY (item_seq, seq)
	) STRICT, WITHOUT ROWID`,
	`CREATE INDEX timeline_cursor ON timeline(item_seq, cursor)`,

	`CREATE TABLE exchanges (
		item_seq     INTEGER NOT NULL REFERENCES items(seq) ON DELETE CASCADE,
		round        INTEGER NOT NULL,
		seq          INTEGER NOT NULL,
		question     TEXT    NOT NULL,
		choices_json TEXT    NOT NULL,
		asked_at     TEXT    NOT NULL,
		answer       TEXT,
		answered_at  TEXT,
		withdrawn    INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (item_seq, round, seq)
	) STRICT, WITHOUT ROWID`,

	`CREATE TABLE submissions (
		item_seq          INTEGER NOT NULL REFERENCES items(seq) ON DELETE CASCADE,
		round             INTEGER NOT NULL,
		summary           TEXT    NOT NULL,
		artifact_ids_json TEXT    NOT NULL,
		submitted_at      TEXT    NOT NULL,
		submitted_by      TEXT    NOT NULL,
		PRIMARY KEY (item_seq, round)
	) STRICT, WITHOUT ROWID`,

	`CREATE TABLE artifacts (
		id                 TEXT    PRIMARY KEY,
		item_seq           INTEGER NOT NULL REFERENCES items(seq) ON DELETE CASCADE,
		round              INTEGER NOT NULL,
		claim_gen          INTEGER NOT NULL,
		uploader_client_id TEXT    NOT NULL,
		name               TEXT    NOT NULL,
		size               INTEGER NOT NULL,
		sha256             TEXT    NOT NULL,
		uti                TEXT    NOT NULL,
		exec_bit           INTEGER NOT NULL DEFAULT 0,
		open_policy        TEXT    NOT NULL,
		stored_path        TEXT    NOT NULL,
		state              TEXT    NOT NULL,
		missing            INTEGER NOT NULL DEFAULT 0,
		created_at         TEXT    NOT NULL
	) STRICT`,
	`CREATE INDEX artifacts_item ON artifacts(item_seq, round, claim_gen)`,
	`CREATE INDEX artifacts_uploader ON artifacts(uploader_client_id, state)`,

	`CREATE TABLE uploads (
		id                    TEXT    PRIMARY KEY,
		item_seq              INTEGER NOT NULL REFERENCES items(seq) ON DELETE CASCADE,
		claim_gen             INTEGER NOT NULL,
		client_id             TEXT    NOT NULL,
		name                  TEXT    NOT NULL,
		size                  INTEGER NOT NULL,
		sha256                TEXT    NOT NULL,
		exec_bit              INTEGER NOT NULL DEFAULT 0,
		received              INTEGER NOT NULL DEFAULT 0,
		part_path             TEXT    NOT NULL,
		committed_artifact_id TEXT    NOT NULL DEFAULT '',
		created_at            TEXT    NOT NULL
	) STRICT`,
	`CREATE INDEX uploads_client ON uploads(client_id)`,
	`CREATE INDEX uploads_created ON uploads(created_at)`,

	`CREATE TABLE leases (
		item_seq   INTEGER NOT NULL REFERENCES items(seq) ON DELETE CASCADE,
		lease_hash TEXT    NOT NULL,
		client_id  TEXT    NOT NULL,
		claim_gen  INTEGER NOT NULL,
		issued_at  TEXT    NOT NULL,
		ended_at   TEXT,
		end_reason TEXT,
		PRIMARY KEY (item_seq, lease_hash)
	) STRICT, WITHOUT ROWID`,
	// I-2：一个事项同一时刻至多一个有效租约。
	`CREATE UNIQUE INDEX leases_active ON leases(item_seq) WHERE ended_at IS NULL`,
	`CREATE INDEX leases_client ON leases(item_seq, client_id)`,

	`CREATE TABLE clients (
		id                 TEXT    PRIMARY KEY,
		kind               TEXT    NOT NULL,
		name               TEXT    NOT NULL,
		display_name       TEXT    NOT NULL,
		letter             TEXT    NOT NULL,
		state              TEXT    NOT NULL,
		token_hash         TEXT    NOT NULL,
		credential_gen     INTEGER NOT NULL DEFAULT 1,
		reissue_code_hash  TEXT,
		reissue_expires_at TEXT,
		created_at         TEXT    NOT NULL,
		approved_at        TEXT,
		last_seen_at       TEXT,
		client_version     TEXT    NOT NULL DEFAULT '',
		offline_since      TEXT,
		offline_notified   INTEGER NOT NULL DEFAULT 0
	) STRICT`,
	// §4.1.8：name 在 pending 和 approved 的客户端中唯一。
	`CREATE UNIQUE INDEX clients_live_name ON clients(name) WHERE state IN ('pending', 'approved')`,
	`CREATE INDEX clients_name ON clients(name, created_at)`,
	`CREATE INDEX clients_token ON clients(token_hash)`,

	`CREATE TABLE sources (
		id             TEXT PRIMARY KEY,
		type           TEXT NOT NULL,
		display_name   TEXT NOT NULL,
		letter         TEXT NOT NULL,
		status         TEXT NOT NULL,
		status_message TEXT NOT NULL DEFAULT '',
		status_since   TEXT NOT NULL,
		last_event_at  TEXT,
		config_json    TEXT NOT NULL
	) STRICT`,

	`CREATE TABLE routes (
		source_id TEXT NOT NULL,
		client_id TEXT NOT NULL,
		PRIMARY KEY (source_id, client_id)
	) STRICT, WITHOUT ROWID`,
	`CREATE INDEX routes_client ON routes(client_id)`,

	`CREATE TABLE settings (
		key        TEXT PRIMARY KEY,
		value_json TEXT NOT NULL
	) STRICT`,

	`CREATE TABLE outbound (
		id                  TEXT    PRIMARY KEY,
		item_seq            INTEGER NOT NULL,
		kind                TEXT    NOT NULL,
		text_sha256         TEXT    NOT NULL,
		state               TEXT    NOT NULL,
		provider_message_id TEXT,
		error               TEXT,
		created_at          TEXT    NOT NULL,
		updated_at          TEXT    NOT NULL
	) STRICT`,
	`CREATE INDEX outbound_state ON outbound(state)`,

	`CREATE TABLE undo (
		token      TEXT PRIMARY KEY,
		action     TEXT NOT NULL,
		payload    TEXT,
		created_at TEXT NOT NULL,
		expires_at TEXT NOT NULL
	) STRICT`,
	`CREATE INDEX undo_expires ON undo(expires_at)`,

	`CREATE TABLE idempotency (
		client_key    TEXT    NOT NULL,
		request_id    TEXT    NOT NULL,
		method        TEXT    NOT NULL,
		params_sha256 TEXT    NOT NULL,
		result        TEXT,
		is_error      INTEGER NOT NULL DEFAULT 0,
		created_at    TEXT    NOT NULL,
		PRIMARY KEY (client_key, request_id)
	) STRICT, WITHOUT ROWID`,
	`CREATE INDEX idempotency_created ON idempotency(created_at)`,

	`CREATE TABLE notify_intents (
		id           TEXT    PRIMARY KEY,
		category     TEXT    NOT NULL,
		item_seq     INTEGER,
		collapse_key TEXT    NOT NULL UNIQUE,
		title        TEXT    NOT NULL,
		body         TEXT    NOT NULL,
		state        TEXT    NOT NULL,
		created_at   TEXT    NOT NULL,
		pushed_at    TEXT
	) STRICT`,
	`CREATE INDEX notify_intents_state ON notify_intents(state, created_at)`,
	`CREATE INDEX notify_intents_created ON notify_intents(created_at)`,

	`CREATE TABLE agent_events (
		id        INTEGER PRIMARY KEY,
		cursor    INTEGER NOT NULL,
		item_seq  INTEGER NOT NULL REFERENCES items(seq) ON DELETE CASCADE,
		client_id TEXT    NOT NULL,
		reason    TEXT    NOT NULL,
		at        TEXT    NOT NULL
	) STRICT`,
	`CREATE INDEX agent_events_lookup ON agent_events(item_seq, client_id, cursor)`,
	`CREATE INDEX agent_events_at ON agent_events(at)`,

	`CREATE TABLE feishu_chats (
		chat_id              TEXT    PRIMARY KEY,
		label                TEXT    NOT NULL DEFAULT '',
		label_refreshed_at   TEXT,
		watermark_time       TEXT,
		watermark_message_id TEXT    NOT NULL DEFAULT '',
		msg_count            INTEGER NOT NULL DEFAULT 0
	) STRICT`,

	`CREATE TABLE event_log (
		seq  INTEGER PRIMARY KEY AUTOINCREMENT,
		at   TEXT NOT NULL,
		text TEXT NOT NULL
	) STRICT`,
	`CREATE INDEX event_log_at ON event_log(at)`,

	`CREATE TABLE file_deletions (
		path      TEXT PRIMARY KEY,
		queued_at TEXT NOT NULL
	) STRICT`,
}

// migrate 在一个事务里把数据库从 from 升到 len(migs)（SPEC §13.2）：
// 任一步失败整体回滚，返回包装 ErrMigration 的错误。首次创建时写入 Meta 初始值（§4.1.12、§4.2）。
func migrate(ctx context.Context, c *sql.Conn, migs []migration, from int) (err error) {
	if _, err := c.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("%w: begin: %w", ErrMigration, mapErr(err))
	}
	defer func() {
		if err != nil {
			_, _ = c.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	for i := from; i < len(migs); i++ {
		if err := migs[i].up(ctx, c); err != nil {
			return fmt.Errorf("%w: migration %d (%s): %w", ErrMigration, i+1, migs[i].name, mapErr(err))
		}
	}
	target := len(migs)
	if _, err := c.ExecContext(ctx, "PRAGMA user_version = "+strconv.Itoa(target)); err != nil {
		return fmt.Errorf("%w: user_version: %w", ErrMigration, mapErr(err))
	}
	defaults := [][2]string{
		{MetaInstanceID, "inst_" + ulid.Make().String()},
		{MetaNextItemSeq, "1"},
		{MetaEventCursor, "0"},
	}
	for _, kv := range defaults {
		if _, err := c.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO NOTHING`, kv[0], kv[1]); err != nil {
			return fmt.Errorf("%w: meta: %w", ErrMigration, mapErr(err))
		}
	}
	if _, err := c.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, MetaSchemaVersion, strconv.Itoa(target)); err != nil {
		return fmt.Errorf("%w: meta: %w", ErrMigration, mapErr(err))
	}
	if _, err := c.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("%w: commit: %w", ErrMigration, mapErr(err))
	}
	return nil
}

// backupTimeLayout 是备份文件名里的 UTC 时间戳（SPEC §13.2）。
const backupTimeLayout = "20060102T150405.000Z"

var backupName = regexp.MustCompile(`^loopback-v(\d+)-(\d{8}T\d{6}\.\d{3}Z)(?:-(\d+))?\.db$`)

// backupConsistent 用 VACUUM INTO 生成一致备份 <dir>/loopback-v<old>-<UTC时间戳>.db（SPEC §13.2）。
// VACUUM INTO 读的是一个完整快照，包括 WAL 中尚未 checkpoint 的事务。c 必须不在事务中。返回备份文件路径。
// 之后清理旧备份：只保留最近 BackupKeep 份；
// 刚写的这份永远保留。清理失败时返回错误。
func backupConsistent(ctx context.Context, c *sql.Conn, dir string, oldVersion int, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	_ = os.Chmod(dir, 0o700)
	stamp := now.UTC().Format(backupTimeLayout)
	name := fmt.Sprintf("loopback-v%d-%s.db", oldVersion, stamp)
	// The daemon holds the data-directory lock. An interrupted VACUUM leaves only
	// this staging file, never a partial backup under a published name.
	stage := filepath.Join(dir, backupStage)
	if err := removeBackupStage(dir); err != nil {
		return "", err
	}
	f, err := os.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	defer os.Remove(stage)
	if _, err := c.ExecContext(ctx, "VACUUM INTO ?", stage); err != nil {
		return "", mapErr(err)
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	var path string
	for n := 1; ; n++ {
		path = filepath.Join(dir, name)
		err := os.Link(stage, path)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
		name = fmt.Sprintf("loopback-v%d-%s-%d.db", oldVersion, stamp, n)
	}
	d, err := os.Open(dir)
	if err != nil {
		return "", err
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return "", err
	}
	if err := pruneBackups(dir, BackupKeep, name); err != nil {
		return "", err
	}
	return path, nil
}

const backupStage = ".loopback-migration.tmp"

func removeBackupStage(dir string) error {
	for _, suffix := range []string{"-journal", "-shm", "-wal", ""} {
		err := os.Remove(filepath.Join(dir, backupStage+suffix))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

type backupFile struct {
	name    string
	version int
	stamp   string
	n       int
}

// ListBackups 返回 dir 下的迁移备份文件名，从旧到新（按版本、再按时间戳，SPEC §13.2）。目录不存在时返回空。
func ListBackups(dir string) ([]string, error) {
	files, err := listBackups(dir)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.name
	}
	return out, nil
}

func listBackups(dir string) ([]backupFile, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var files []backupFile
	for _, e := range entries {
		m := backupName.FindStringSubmatch(e.Name())
		if m == nil || !e.Type().IsRegular() {
			continue
		}
		n := 0
		if m[3] != "" {
			n, _ = strconv.Atoi(m[3])
		}
		v, _ := strconv.Atoi(m[1])
		files = append(files, backupFile{name: e.Name(), version: v, stamp: m[2], n: n})
	}
	// 迁移只能向前，版本号比时间戳更可靠（时钟可能回拨）：先按版本，再按时间戳。
	sort.Slice(files, func(i, j int) bool {
		if files[i].version != files[j].version {
			return files[i].version < files[j].version
		}
		if files[i].stamp != files[j].stamp {
			return files[i].stamp < files[j].stamp
		}
		if files[i].n != files[j].n {
			return files[i].n < files[j].n
		}
		return files[i].name < files[j].name
	})
	return files, nil
}

// PruneBackups 只保留 dir 下最近 keep 份迁移备份（SPEC §13.2）。keep<=0 时删除全部（§13.4 清除全部数据）。
// 只处理符合 loopback-v<N>-<时间戳>.db 命名的文件。
func PruneBackups(dir string, keep int) error { return pruneBackups(dir, keep, "") }

// pruneBackups 见 PruneBackups；keepName 非空时这个文件永远保留。
func pruneBackups(dir string, keep int, keepName string) error {
	files, err := listBackups(dir)
	if err != nil {
		return err
	}
	if keep < 0 {
		keep = 0
	}
	var errs []error
	remove := func(name string) {
		for _, suffix := range []string{"-wal", "-shm", "-journal", ""} {
			if err := os.Remove(filepath.Join(dir, name+suffix)); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
				return
			}
		}
	}
	var rest []backupFile
	for _, f := range files {
		if f.name != keepName {
			rest = append(rest, f)
		}
	}
	budget := keep
	if keepName != "" {
		budget--
	}
	for i := 0; i < len(rest)-budget; i++ {
		remove(rest[i].name)
	}
	return errors.Join(errs...)
}
