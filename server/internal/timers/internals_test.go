package timers

import (
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/store"
)

// recordingTx 必须覆盖 store.WriteTx 的每个写方法，否则新增的写方法会绕过“有写入”的记录，
// 导致巡检把真实写入当成空事务回滚（§18.7）。
func TestRecordingTxCoversAllWriteMethods(t *testing.T) {
	fset := token.NewFileSet()
	defined := map[string]bool{}
	for _, f := range []string{"rectx.go", "rectx_gen.go"} {
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Recv == nil || len(fd.Recv.List) != 1 {
				continue
			}
			if star, ok := fd.Recv.List[0].Type.(*ast.StarExpr); ok {
				if id, ok := star.X.(*ast.Ident); ok && id.Name == "recordingTx" {
					defined[fd.Name.Name] = true
				}
			}
		}
	}
	read := reflect.TypeFor[store.ReadTx]()
	write := reflect.TypeFor[store.WriteTx]()
	for i := 0; i < write.NumMethod(); i++ {
		m := write.Method(i).Name
		if _, isRead := read.MethodByName(m); isRead || m == "Changes" {
			continue
		}
		if !defined[m] {
			t.Errorf("recordingTx does not override store.WriteTx.%s", m)
		}
	}
}

// §13.4、§12.3、F16：持久化调度的到期、推进与回拨修复。
func TestD03_ScheduleDue(t *testing.T) {
	e := newEnv(t, time.UTC)
	s := Schedule{Key: "test_next", MaxAhead: 48 * time.Hour,
		Next: func(now time.Time) time.Time { return NextRetentionAt(now, time.UTC) }}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	check := func(at time.Time, wantDue, wantRepair bool) {
		t.Helper()
		e.read(func(tx store.ReadTx) error {
			due, repair, err := s.Due(tx, at)
			if err != nil || due != wantDue || repair != wantRepair {
				t.Errorf("Due(%v) = %v %v %v, want %v %v", at, due, repair, err, wantDue, wantRepair)
			}
			return nil
		})
	}
	check(now, true, false) // 未设置：到期
	e.write(func(tx store.WriteTx) error { return s.Advance(tx, now) })
	next := time.Date(2026, 12, 2, 3, 30, 0, 0, time.UTC)
	check(next.Add(-time.Second), false, false)
	check(next, true, false)
	check(now.Add(-24*time.Hour), false, false) // 小幅回拨：保持
	check(now.Add(-72*time.Hour), false, true)  // 大幅回拨：修复
	e.write(func(tx store.WriteTx) error { return tx.SetMeta("test_next", "garbage") })
	check(now, true, false)
	ds := DigestSchedule(time.UTC, "hourly")
	if ds.Key != store.MetaNextDigestAt || !ds.Next(now).Equal(now.Add(time.Hour)) {
		t.Fatalf("digest schedule = %+v", ds)
	}
	if got := DigestSchedule(time.UTC, "daily_18").Next(now); !got.Equal(time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC)) {
		t.Fatalf("daily_18 next = %v", got)
	}
}

// 时间跳变检测（§18.7、F16）：墙钟与单调时钟的偏差超过 60 秒才算跳变；跳变的那段不计入清醒时间。
func TestN07_AwakeClock(t *testing.T) {
	clk := core.NewFakeClock(p10T0, nil)
	var a awakeClock
	a.observe(clk.Now(), clk.Mono())
	clk.Advance(time.Minute)
	if a.observe(clk.Now(), clk.Mono()) || a.total != time.Minute {
		t.Fatalf("normal: total %v", a.total)
	}
	clk.SetWall(clk.Now().Add(59 * time.Second)) // 小于阈值：不算跳变，按单调时钟计
	clk.Advance(5 * time.Second)
	if a.observe(clk.Now(), clk.Mono()) || a.total != time.Minute+5*time.Second {
		t.Fatalf("below threshold: total %v", a.total)
	}
	clk.Sleep(time.Hour)
	clk.Advance(5 * time.Second)
	if !a.observe(clk.Now(), clk.Mono()) || a.total != time.Minute+5*time.Second {
		t.Fatalf("sleep: total %v", a.total)
	}
	clk.SetWall(clk.Now().Add(-2 * time.Hour)) // 回拨
	clk.Advance(5 * time.Second)
	if !a.observe(clk.Now(), clk.Mono()) {
		t.Fatal("backward jump not detected")
	}
}

// Presence 可被多个请求并发调用（go test -race）。
func TestN07_PresenceConcurrent(t *testing.T) {
	clk := core.NewFakeClock(p10T0, nil)
	p := NewPresence(clk, 10*time.Minute)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				p.Touch(agentID)
				end := p.BeginWait(agentID)
				_ = p.Online(agentID)
				end()
				p.observe(clk.Now(), clk.Mono())
			}
		}()
	}
	wg.Wait()
	if !p.Online(agentID) {
		t.Fatal("offline after activity")
	}
	clk.Advance(10*time.Minute + time.Second)
	if p.Online(agentID) {
		t.Fatal("online after offline_after without activity")
	}
}
