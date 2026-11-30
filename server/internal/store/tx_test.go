package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
)

// TestOpen_Pragmas：打开后 WAL、外键、busy_timeout=5000、secure_delete=ON 都生效，首次建库写入 Meta 初始值
// （SPEC §13.1、§4.1.12）。
func TestOpen_Pragmas(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	check := func(name string, q querier, want string) {
		t.Helper()
		var got string
		if err := q.QueryRowContext(ctx, "PRAGMA "+name).Scan(&got); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got != want {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
	}
	check("journal_mode", st.wconn, "wal")
	check("foreign_keys", st.wconn, "1")
	check("busy_timeout", st.wconn, "5000")
	check("secure_delete", st.wconn, "1")
	rc, err := st.rdb.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	check("journal_mode", rc, "wal")
	check("foreign_keys", rc, "1")
	check("busy_timeout", rc, "5000")
	check("secure_delete", rc, "1")
	check("query_only", rc, "1")
	check("user_version", st.wconn, strconv.Itoa(SchemaVersion))

	mustRead(t, st, func(tx ReadTx) error {
		for k, want := range map[string]string{MetaSchemaVersion: strconv.Itoa(SchemaVersion), MetaNextItemSeq: "1",
			MetaEventCursor: "0"} {
			if v, ok, err := tx.Meta(k); err != nil || !ok || v != want {
				t.Fatalf("meta %s = %q %v %v", k, v, ok, err)
			}
		}
		id, ok, err := tx.Meta(MetaInstanceID)
		if err != nil || !ok || len(id) != len("inst_")+26 || id[:5] != "inst_" {
			t.Fatalf("instance_id = %q", id)
		}
		if tx.Cursor() != 0 {
			t.Fatalf("cursor = %d", tx.Cursor())
		}
		return nil
	})
	if fi, err := os.Stat(st.opts.Path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("db mode = %v, %v", fi.Mode(), err)
	}
}

// TestOpen_InstanceIDStable：重新打开不改变 instance_id，也不重置 cursor 与序号（SPEC §4.1.12、§4.2）。
func TestOpen_InstanceIDStable(t *testing.T) {
	dir := testDataDir(t)
	opts := testOptions(dir)
	st := openTest(t, opts)
	insertItem(t, st, "a")
	var id1 string
	mustRead(t, st, func(tx ReadTx) error { id1, _, _ = tx.Meta(MetaInstanceID); return nil })
	st.Close()
	st = openTest(t, opts)
	mustRead(t, st, func(tx ReadTx) error {
		if id, _, _ := tx.Meta(MetaInstanceID); id != id1 {
			t.Fatalf("instance_id changed %q → %q", id1, id)
		}
		if tx.Cursor() != 1 {
			t.Fatalf("cursor = %d", tx.Cursor())
		}
		return nil
	})
	if seq := insertItem(t, st, "b"); seq != 2 {
		t.Fatalf("seq = %d", seq)
	}
}

// TestTx_CursorMonotonic：每个提交成功的写事务 cursor 恰好加 1；失败的事务不推进（SPEC §6.7、§5 第 6 步）。
func TestTx_CursorMonotonic(t *testing.T) {
	st := newStore(t)
	var last int64
	for i := 1; i <= 5; i++ {
		var inTx int64
		c := mustWrite(t, st, func(tx WriteTx) error { inTx = tx.Cursor(); return nil })
		if c.Cursor != int64(i) || inTx != c.Cursor || c.Cursor <= last {
			t.Fatalf("commit %d: cursor %d (in tx %d, last %d)", i, c.Cursor, inTx, last)
		}
		last = c.Cursor
		if i == 3 {
			boom := errors.New("boom")
			if _, err := st.Write(context.Background(), func(tx WriteTx) error {
				if err := tx.InsertItem(sampleItem("rolled back")); err != nil {
					return err
				}
				return boom
			}); !errors.Is(err, boom) {
				t.Fatalf("err = %v", err)
			}
		}
	}
	mustRead(t, st, func(tx ReadTx) error {
		if tx.Cursor() != 5 {
			t.Fatalf("cursor = %d", tx.Cursor())
		}
		if items, _ := tx.ListItems(ItemQuery{}); len(items) != 0 {
			t.Fatalf("rolled back item persisted: %v", items)
		}
		if v, _, _ := tx.Meta(MetaNextItemSeq); v != "1" {
			t.Fatalf("next_item_seq after rollback = %s", v)
		}
		return nil
	})
}

// TestTx_RollbackOnError：fn 出错时回滚全部写入，原样返回错误，不调用回调（SPEC §5、§16 F9 事务回滚）。
func TestTx_RollbackOnError(t *testing.T) {
	st := newStore(t)
	called := false
	st.SetAfterCommit(func(Commit) { called = true })
	want := errors.New("business error")
	_, err := st.Write(context.Background(), func(tx WriteTx) error {
		if err := tx.InsertItem(sampleItem("x")); err != nil {
			return err
		}
		if err := tx.AppendEventLog(t0, "x"); err != nil {
			return err
		}
		return want
	})
	if err != want {
		t.Fatalf("err = %v", err)
	}
	if called {
		t.Fatal("AfterCommit called on rollback")
	}
	mustRead(t, st, func(tx ReadTx) error {
		if log, _ := tx.EventLog(0); len(log) != 0 {
			t.Fatalf("log = %v", log)
		}
		return nil
	})
}

// TestTx_BeforeCommitHook：BeforeCommit 返回错误时事务回滚（SPEC §19 U-05、D-06 注入点）。
func TestTx_BeforeCommitHook(t *testing.T) {
	dir := testDataDir(t)
	opts := testOptions(dir)
	fail := true
	opts.BeforeCommit = func() error {
		if fail {
			return errors.New("injected")
		}
		return nil
	}
	st := openTest(t, opts)
	if _, err := st.Write(context.Background(), func(tx WriteTx) error { return tx.InsertItem(sampleItem("x")) }); err == nil {
		t.Fatal("expected injected error")
	}
	fail = false
	c := mustWrite(t, st, func(tx WriteTx) error { return tx.InsertItem(sampleItem("y")) })
	if c.Cursor != 1 {
		t.Fatalf("cursor = %d", c.Cursor)
	}
	mustRead(t, st, func(tx ReadTx) error {
		it, err := tx.Item(1)
		if err != nil || it.Title != "y" {
			t.Fatalf("item = %+v %v", it, err)
		}
		return nil
	})
}

// TestTx_Savepoint：savepoint 内出错只回滚其内的写入与 ChangeSet 登记；外层照常提交（SPEC §5.6）。
func TestTx_Savepoint(t *testing.T) {
	st := newStore(t)
	inner := errors.New("inner")
	c := mustWrite(t, st, func(tx WriteTx) error {
		if err := tx.InsertItem(sampleItem("outer")); err != nil {
			return err
		}
		err := tx.Savepoint(func(tx WriteTx) error {
			it := sampleItem("inner")
			if err := tx.InsertItem(it); err != nil {
				return err
			}
			if err := tx.AppendEventLog(t0, "inner log"); err != nil {
				return err
			}
			tx.Changes().Service = true
			// 嵌套 savepoint：成功的内层随外层 savepoint 一起回滚。
			if err := tx.Savepoint(func(tx WriteTx) error { return tx.AddRoute(protocol.Route{SourceID: "s", ClientID: "c"}) }); err != nil {
				return err
			}
			return inner
		})
		if err != inner {
			t.Fatalf("savepoint err = %v", err)
		}
		// 成功的 savepoint 保留写入。
		return tx.Savepoint(func(tx WriteTx) error { return tx.AppendEventLog(t0, "kept") })
	})
	if !c.Changes.Items[1] || c.Changes.Items[2] || c.Changes.Service || c.Changes.Routes {
		t.Fatalf("changes = %+v", c.Changes)
	}
	if len(c.Changes.Log) != 1 || c.Changes.Log[0].Text != "kept" {
		t.Fatalf("log changes = %+v", c.Changes.Log)
	}
	mustRead(t, st, func(tx ReadTx) error {
		items, _ := tx.ListItems(ItemQuery{})
		if len(items) != 1 || items[0].Title != "outer" {
			t.Fatalf("items = %v", items)
		}
		if r, _ := tx.Routes(); len(r) != 0 {
			t.Fatalf("routes = %v", r)
		}
		log, _ := tx.EventLog(0)
		if len(log) != 1 || log[0].Text != "kept" {
			t.Fatalf("log = %v", log)
		}
		return nil
	})
	// savepoint 回滚的序号不会再用：InsertItem 在 savepoint 内分配了 2，回滚后 next_item_seq 也回到 2。
	if seq := insertItem(t, st, "next"); seq != 2 {
		t.Fatalf("seq = %d", seq)
	}
}

// TestTx_AfterCommitOrder：并发写入时，回调按 cursor 严格递增的顺序、逐个执行（SPEC §6.6 第 5 步、§18.4）。
func TestTx_AfterCommitOrder(t *testing.T) {
	st := newStore(t)
	var mu sync.Mutex
	var seen []int64
	var active int32
	st.SetAfterCommit(func(c Commit) {
		if atomic.AddInt32(&active, 1) != 1 {
			t.Error("callbacks overlap")
		}
		mu.Lock()
		seen = append(seen, c.Cursor)
		mu.Unlock()
		time.Sleep(100 * time.Microsecond)
		atomic.AddInt32(&active, -1)
	})
	const workers, per = 8, 25
	var wg sync.WaitGroup
	results := make(chan int64, workers*per)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < per; i++ {
				c, err := st.Write(context.Background(), func(tx WriteTx) error {
					return tx.AppendEventLog(t0, fmt.Sprintf("w%d-%d", w, i))
				})
				if err != nil {
					t.Error(err)
					return
				}
				results <- c.Cursor
			}
		}(w)
	}
	wg.Wait()
	close(results)
	got := map[int64]bool{}
	for c := range results {
		if got[c] {
			t.Fatalf("duplicate cursor %d", c)
		}
		got[c] = true
	}
	if len(seen) != workers*per {
		t.Fatalf("callbacks = %d", len(seen))
	}
	for i, c := range seen {
		if c != int64(i+1) {
			t.Fatalf("callback %d got cursor %d", i, c)
		}
	}
}

// TestTx_AfterCommitCanRead：回调里可以用 Read 读到刚提交的数据，不会死锁（SPEC §6.6、§6.7）。
func TestTx_AfterCommitCanRead(t *testing.T) {
	st := newStore(t)
	var readCursor int64 = -1
	var title string
	st.SetAfterCommit(func(c Commit) {
		_ = st.Read(context.Background(), func(tx ReadTx) error {
			readCursor = tx.Cursor()
			for seq := range c.Changes.Items {
				it, err := tx.Item(seq)
				if err != nil {
					t.Error(err)
					return err
				}
				title = it.Title
			}
			return nil
		})
	})
	c := mustWrite(t, st, func(tx WriteTx) error { return tx.InsertItem(sampleItem("刚提交")) })
	if readCursor != c.Cursor || title != "刚提交" {
		t.Fatalf("read in callback: cursor %d title %q", readCursor, title)
	}
}

// TestTx_SingleWriter：写事务严格串行，同时最多一个 fn 在执行（SPEC §13.1 单写入通道）。
func TestTx_SingleWriter(t *testing.T) {
	st := newStore(t)
	var active, maxActive int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := st.Write(context.Background(), func(tx WriteTx) error {
				n := atomic.AddInt32(&active, 1)
				for {
					m := atomic.LoadInt32(&maxActive)
					if n <= m || atomic.CompareAndSwapInt32(&maxActive, m, n) {
						break
					}
				}
				// 读-改-写：串行时计数不会丢。
				v, _, err := tx.Meta("counter")
				if err != nil {
					return err
				}
				n2, _ := strconv.Atoi(v)
				time.Sleep(200 * time.Microsecond)
				atomic.AddInt32(&active, -1)
				return tx.SetMeta("counter", strconv.Itoa(n2+1))
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if maxActive != 1 {
		t.Fatalf("max concurrent writers = %d", maxActive)
	}
	mustRead(t, st, func(tx ReadTx) error {
		if v, _, _ := tx.Meta("counter"); v != "16" {
			t.Fatalf("counter = %s", v)
		}
		return nil
	})
}

// TestTx_ReadSnapshot：ReadTx 内所有查询属于同一快照，Cursor 与读到的数据对应同一时刻；
// 读事务进行中，写事务照常提交、不被阻塞（SPEC §6.6 rev 时刻的一致快照、§13.1 读并发）。
func TestTx_ReadSnapshot(t *testing.T) {
	st := newStore(t)
	insertItem(t, st, "before")
	inRead := make(chan struct{})
	written := make(chan Commit)
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := st.Read(context.Background(), func(tx ReadTx) error {
			if tx.Cursor() != 1 {
				t.Errorf("cursor = %d", tx.Cursor())
			}
			items, _ := tx.ListItems(ItemQuery{})
			close(inRead)
			c := <-written // 写事务已在读事务中途提交
			if c.Cursor != 2 {
				t.Errorf("writer cursor = %d", c.Cursor)
			}
			items2, _ := tx.ListItems(ItemQuery{})
			counts, _ := tx.CountGroups()
			v, _, _ := tx.Meta(MetaEventCursor)
			if len(items) != 1 || len(items2) != 1 || counts.Need != 1 || v != "1" {
				t.Errorf("snapshot moved: %d %d %+v cursor=%s", len(items), len(items2), counts, v)
			}
			if _, err := tx.Item(2); !isNotFound(err) {
				t.Errorf("item 2 visible in old snapshot: %v", err)
			}
			return nil
		})
		if err != nil {
			t.Error(err)
		}
	}()
	<-inRead
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := st.Write(ctx, func(tx WriteTx) error { return tx.InsertItem(sampleItem("after")) })
	if err != nil {
		t.Fatalf("writer blocked by reader: %v", err)
	}
	written <- c
	<-done
	mustRead(t, st, func(tx ReadTx) error {
		if tx.Cursor() != 2 {
			t.Fatalf("cursor = %d", tx.Cursor())
		}
		if items, _ := tx.ListItems(ItemQuery{}); len(items) != 2 {
			t.Fatalf("items = %d", len(items))
		}
		return nil
	})
}

// TestTx_ConcurrentReads：多个读事务可以同时进行，并且与写事务并发（SPEC §13.1）。
func TestTx_ConcurrentReads(t *testing.T) {
	st := newStore(t)
	insertItem(t, st, "a")
	const readers = 6
	var inside sync.WaitGroup
	inside.Add(readers)
	release := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := st.Read(context.Background(), func(tx ReadTx) error {
				if _, err := tx.Item(1); err != nil {
					return err
				}
				inside.Done()
				<-release // 全部读者同时停留在各自的事务里
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	waitOrFail(t, &inside, "readers did not run concurrently")
	if _, err := st.Write(context.Background(), func(tx WriteTx) error { return tx.InsertItem(sampleItem("b")) }); err != nil {
		t.Fatal(err)
	}
	close(release)
	wg.Wait()
}

func waitOrFail(t *testing.T, wg *sync.WaitGroup, msg string) {
	t.Helper()
	ch := make(chan struct{})
	go func() { wg.Wait(); close(ch) }()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal(msg)
	}
}

// TestTx_ReadIsReadOnly：只读事务里无法写入（SPEC §13.1 写操作全部经单写入通道）。
func TestTx_ReadIsReadOnly(t *testing.T) {
	st := newStore(t)
	err := st.Read(context.Background(), func(tx ReadTx) error {
		if w, ok := tx.(WriteTx); ok {
			return w.SetMeta("x", "y")
		}
		_, err := tx.(*readTx).q.ExecContext(context.Background(), `INSERT INTO meta(key, value) VALUES ('x', 'y')`)
		return err
	})
	if err == nil {
		t.Fatal("write inside Read succeeded")
	}
}

// TestTx_WriteSeesOwnWrites：写事务里的读方法能读到本事务未提交的写入；Cursor() 返回提交后的值（SPEC §6.7）。
func TestTx_WriteSeesOwnWrites(t *testing.T) {
	st := newStore(t)
	mustWrite(t, st, func(tx WriteTx) error {
		it := sampleItem("own")
		if err := tx.InsertItem(it); err != nil {
			return err
		}
		got, err := tx.Item(it.Seq)
		if err != nil || got.Title != "own" {
			t.Fatalf("own write invisible: %v %v", got, err)
		}
		if tx.Cursor() != 1 {
			t.Fatalf("cursor in tx = %d", tx.Cursor())
		}
		return nil
	})
}

// TestTx_ContextCanceledBeforeWrite：等待写入通道时 ctx 取消，返回 ctx 错误（SPEC §5）。
func TestTx_ContextCanceledBeforeWrite(t *testing.T) {
	st := newStore(t)
	hold := make(chan struct{})
	started := make(chan struct{})
	go func() {
		_, _ = st.Write(context.Background(), func(tx WriteTx) error { close(started); <-hold; return nil })
	}()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := st.Write(ctx, func(tx WriteTx) error { return nil })
	close(hold)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}

// TestTx_QuietWrite：WriteQuiet 不推进 event_cursor、不调用回调（AM-002 P00-05 heartbeat 节流落库）。
func TestTx_QuietWrite(t *testing.T) {
	st := newStore(t)
	called := 0
	st.SetAfterCommit(func(Commit) { called++ })
	mustWrite(t, st, func(tx WriteTx) error { return nil })
	var q QuietWriter = st
	if err := q.WriteQuiet(context.Background(), func(tx WriteTx) error {
		if tx.Cursor() != 1 {
			t.Fatalf("quiet cursor = %d", tx.Cursor())
		}
		return tx.SetMeta("last_seen", "x")
	}); err != nil {
		t.Fatal(err)
	}
	mustRead(t, st, func(tx ReadTx) error {
		if tx.Cursor() != 1 {
			t.Fatalf("cursor = %d", tx.Cursor())
		}
		if v, _, _ := tx.Meta("last_seen"); v != "x" {
			t.Fatal("quiet write lost")
		}
		return nil
	})
	if called != 1 {
		t.Fatalf("callbacks = %d", called)
	}
}

// TestTx_Closed：关闭后读写返回错误，重复关闭无害。
func TestTx_Closed(t *testing.T) {
	st := newStore(t)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Write(context.Background(), func(tx WriteTx) error { return nil }); !errors.Is(err, ErrClosed) {
		t.Fatalf("write err = %v", err)
	}
	if err := st.Read(context.Background(), func(tx ReadTx) error { return nil }); !errors.Is(err, ErrClosed) {
		t.Fatalf("read err = %v", err)
	}
}

// TestOpen_PathWithSpecialChars：数据目录含空格、?、# 时正常打开，-wal、-shm 与主文件都是 0600（SPEC §14.1、§17.2）。
func TestOpen_PathWithSpecialChars(t *testing.T) {
	dir := filepath.Join(testDataDir(t), "Application Support", "a?b#c%d")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	opts := testOptions(dir)
	st := openTest(t, opts)
	insertItem(t, st, "x")
	for _, p := range []string{opts.Path, opts.Path + "-wal", opts.Path + "-shm"} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode %v", p, fi.Mode().Perm())
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 3 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("unexpected files %v", names)
	}
	st.Close()
	st = openTest(t, opts)
	mustRead(t, st, func(tx ReadTx) error {
		if _, err := tx.Item(1); err != nil {
			t.Fatal(err)
		}
		return nil
	})
}

// TestTx_ContextAlreadyCanceled：ctx 已取消时 Write 一律不执行 fn（SPEC §5）。
func TestTx_ContextAlreadyCanceled(t *testing.T) {
	st := newStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for i := 0; i < 200; i++ {
		ran := false
		if _, err := st.Write(ctx, func(tx WriteTx) error { ran = true; return nil }); !errors.Is(err, context.Canceled) || ran {
			t.Fatalf("iteration %d: err=%v ran=%v", i, err, ran)
		}
	}
}
