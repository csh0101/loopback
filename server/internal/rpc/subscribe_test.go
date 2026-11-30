package rpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// ---- 读模型：按 §6.6 把快照与增量应用到一份状态，用于比对衔接是否无缺口、无重复 ----

type uiModel struct {
	rev      int64
	lastSeq  int64
	items    map[string]string
	states   map[string]protocol.State
	counts   protocol.Counts
	clients  map[string]string
	sources  map[string]string
	routes   string
	settings string
	service  string
	log      []string
	notifies []protocol.Notify
}

func canon(t testing.TB, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func newModel() *uiModel {
	return &uiModel{items: map[string]string{}, states: map[string]protocol.State{}, clients: map[string]string{}, sources: map[string]string{}}
}

func (m *uiModel) putItem(t testing.TB, v protocol.ItemView) {
	m.items[v.ID] = canon(t, v)
	m.states[v.ID] = v.State
}

// applySnapshot 读入一组快照事件；所有快照事件的 seq 必须等于 rev（AM-002 P00-03）。
func applySnapshot(t testing.TB, evs []protocol.Event, maxLine int) *uiModel {
	t.Helper()
	m := newModel()
	if len(evs) < 3 || evs[0].Event != protocol.EventSnapshotBegin || evs[len(evs)-1].Event != protocol.EventSnapshotEnd ||
		evs[len(evs)-2].Event != protocol.EventSnapshotMeta {
		t.Fatalf("bad snapshot framing: %d events", len(evs))
	}
	for i, ev := range evs {
		if n := len(canon(t, ev)); maxLine > 0 && n > maxLine {
			t.Fatalf("snapshot event %d (%s) is %d bytes > %d", i, ev.Event, n, maxLine)
		}
		switch ev.Event {
		case protocol.EventSnapshotBegin:
			var d protocol.SnapshotBeginData
			mustDecode(t, ev.Data, &d)
			m.rev, m.lastSeq, m.counts = d.Rev, d.Rev, d.Counts
		case protocol.EventSnapshotItems:
			var d protocol.SnapshotItemsData
			mustDecode(t, ev.Data, &d)
			if len(d.Items) == 0 || len(d.Items) > protocol.SnapshotMaxItemsPerChunk {
				t.Fatalf("chunk with %d items", len(d.Items))
			}
			for _, it := range d.Items {
				if _, dup := m.items[it.ID]; dup {
					t.Fatalf("item %s appears twice in snapshot", it.ID)
				}
				m.putItem(t, it)
			}
		case protocol.EventSnapshotMeta:
			var d protocol.SnapshotMetaData
			mustDecode(t, ev.Data, &d)
			for _, c := range d.Clients {
				m.clients[c.ID] = canon(t, c)
			}
			for _, s := range d.Sources {
				m.sources[s.ID] = canon(t, s)
			}
			m.routes, m.settings, m.service = canon(t, d.Routes), canon(t, d.Settings), canon(t, d.Service)
			for _, l := range d.Log {
				m.log = append(m.log, canon(t, l))
			}
		case protocol.EventSnapshotEnd:
			var d protocol.SnapshotEndData
			mustDecode(t, ev.Data, &d)
			if d.Rev != m.rev {
				t.Fatalf("snapshot.end rev %d != %d", d.Rev, m.rev)
			}
		default:
			t.Fatalf("unexpected %s inside snapshot", ev.Event)
		}
		if ev.Seq != m.rev {
			t.Fatalf("snapshot event %s seq %d != rev %d", ev.Event, ev.Seq, m.rev)
		}
	}
	return m
}

func mustDecode(t testing.TB, b []byte, v any) {
	t.Helper()
	if err := protocol.DecodeWire(b, v); err != nil {
		t.Fatalf("decode %s: %v", b, err)
	}
}

// applyDelta 应用一条增量：seq 必须大于 rev，且不小于上一条（事务内相等，事务间递增）。
func (m *uiModel) applyDelta(t testing.TB, ev protocol.Event) {
	t.Helper()
	if ev.Seq <= m.rev {
		t.Fatalf("delta %s seq %d <= rev %d (duplicate of snapshot)", ev.Event, ev.Seq, m.rev)
	}
	if ev.Seq < m.lastSeq {
		t.Fatalf("delta %s seq %d went backwards from %d", ev.Event, ev.Seq, m.lastSeq)
	}
	m.lastSeq = ev.Seq
	switch ev.Event {
	case protocol.EventItemUpserted:
		var d protocol.ItemUpsertedData
		mustDecode(t, ev.Data, &d)
		m.putItem(t, d.Item)
	case protocol.EventItemRemoved:
		var d protocol.ItemRemovedData
		mustDecode(t, ev.Data, &d)
		delete(m.items, d.ItemID)
		delete(m.states, d.ItemID)
	case protocol.EventCountsChanged:
		var d protocol.CountsChangedData
		mustDecode(t, ev.Data, &d)
		m.counts = d.Counts
	case protocol.EventClientUpserted:
		var d protocol.ClientUpsertedData
		mustDecode(t, ev.Data, &d)
		m.clients[d.Client.ID] = canon(t, d.Client)
	case protocol.EventClientRemoved:
		var d protocol.ClientRemovedData
		mustDecode(t, ev.Data, &d)
		delete(m.clients, d.ClientID)
	case protocol.EventSourceUpserted:
		var d protocol.SourceUpsertedData
		mustDecode(t, ev.Data, &d)
		m.sources[d.Source.ID] = canon(t, d.Source)
	case protocol.EventRoutesChanged:
		var d protocol.RoutesChangedData
		mustDecode(t, ev.Data, &d)
		m.routes = canon(t, d.Routes)
	case protocol.EventSettingsChanged:
		var d protocol.SettingsChangedData
		mustDecode(t, ev.Data, &d)
		m.settings = canon(t, d.Settings)
	case protocol.EventServiceChanged:
		var d protocol.ServiceChangedData
		mustDecode(t, ev.Data, &d)
		m.service = canon(t, d.Service)
	case protocol.EventLogAppended:
		var d protocol.LogAppendedData
		mustDecode(t, ev.Data, &d)
		m.log = append(m.log, canon(t, d.Line))
	case protocol.EventNotify:
		var d protocol.NotifyData
		mustDecode(t, ev.Data, &d)
		m.notifies = append(m.notifies, d.Notify)
	default:
		t.Fatalf("unexpected delta %s", ev.Event)
	}
}

func open(s protocol.State) bool { return s != protocol.StateDone && s != protocol.StateResolved }

// sameAs 比对增量维护的读模型与一份新快照：未闭环事项完全一致，新快照里的已闭环事项都在读模型里且一致；
// 计数、客户端、来源、路由、设置、服务状态一致；新快照的活动记录是读模型活动记录的末尾。
func (m *uiModel) sameAs(t testing.TB, fresh *uiModel) {
	t.Helper()
	for id, v := range fresh.items {
		if m.items[id] != v {
			t.Fatalf("item %s differs:\n model %s\n fresh %s", id, m.items[id], v)
		}
	}
	for id, s := range m.states {
		if open(s) {
			if _, ok := fresh.items[id]; !ok {
				t.Fatalf("model has open item %s missing from fresh snapshot", id)
			}
		}
	}
	if m.counts != fresh.counts {
		t.Fatalf("counts: model %+v fresh %+v", m.counts, fresh.counts)
	}
	if canon(t, m.clients) != canon(t, fresh.clients) {
		t.Fatalf("clients:\n model %v\n fresh %v", m.clients, fresh.clients)
	}
	if canon(t, m.sources) != canon(t, fresh.sources) {
		t.Fatalf("sources differ")
	}
	if m.routes != fresh.routes || m.settings != fresh.settings || m.service != fresh.service {
		t.Fatalf("meta differs:\n %s %s %s\n %s %s %s", m.routes, m.settings, m.service, fresh.routes, fresh.settings, fresh.service)
	}
	if len(fresh.log) > len(m.log) || canon(t, m.log[len(m.log)-len(fresh.log):]) != canon(t, fresh.log) {
		t.Fatalf("log tail differs: model %d lines, fresh %d", len(m.log), len(fresh.log))
	}
}

// ---- 事件读取 ----

type lineReader struct {
	lines chan []byte
	done  chan struct{}
}

// readLines 在后台读取连接的每一行；连接关闭时关闭 lines。
func readLines(c net.Conn) *lineReader {
	lr := &lineReader{lines: make(chan []byte, 1<<16), done: make(chan struct{})}
	go func() {
		defer close(lr.lines)
		r := bufio.NewReaderSize(c, 4<<20)
		for {
			b, err := r.ReadBytes('\n')
			if err != nil {
				return
			}
			lr.lines <- b
		}
	}()
	return lr
}

func (lr *lineReader) next(t testing.TB, timeout time.Duration) []byte {
	t.Helper()
	select {
	case b, ok := <-lr.lines:
		if !ok {
			return nil
		}
		return b
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for an event")
		return nil
	}
}

func decodeEvent(t testing.TB, b []byte) protocol.Event {
	t.Helper()
	var ev protocol.Event
	if err := protocol.DecodeWire(b, &ev); err != nil || ev.V != protocol.Version || ev.Event == "" {
		t.Fatalf("bad event %s: %v", b, err)
	}
	return ev
}

// subscribeConn 打开一个 UI 订阅连接，返回成功信封之后的事件读取器。
func (e *p13Env) subscribeConn(t testing.TB) (net.Conn, *lineReader) {
	t.Helper()
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: e.sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	b, _ := json.Marshal(protocol.Request{V: 1, ID: "s-1", Method: protocol.MethodSubscribe, Token: uiToken, Params: json.RawMessage(`{}`)})
	if _, err := conn.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
	lr := readLines(conn)
	var resp protocol.Response
	mustDecode(t, lr.next(t, 5*time.Second), &resp)
	if !resp.OK || string(resp.Result) != "{}" || resp.ID != "s-1" {
		t.Fatalf("subscribe ack: %+v %s", resp.Error, resp.Result)
	}
	return conn, lr
}

// readSnapshot 读取一组完整的快照事件，检查每行不超过 maxLine。
func readSnapshot(t testing.TB, lr *lineReader, maxLine int) *uiModel {
	t.Helper()
	var evs []protocol.Event
	for {
		b := lr.next(t, 10*time.Second)
		if b == nil {
			t.Fatalf("connection closed during snapshot")
		}
		if maxLine > 0 && len(b)-1 > maxLine {
			t.Fatalf("line of %d bytes exceeds %d", len(b)-1, maxLine)
		}
		ev := decodeEvent(t, b)
		evs = append(evs, ev)
		if ev.Event == protocol.EventSnapshotEnd {
			return applySnapshot(t, evs, maxLine)
		}
	}
}

// ---- 并发写入的替身动作（在后台 goroutine 里用，不调用 t.Fatal） ----

func (e *p13Env) bgCreate(title string) (int64, error) {
	var seq int64
	src := protocol.SourceIDManual
	_, err := e.st.Write(e.ctx, func(tx store.WriteTx) error {
		it, err := e.c.Transitions.CreateFromSource(e.ctx, tx, core.NewSourceItem{Kind: protocol.KindTask, Title: title,
			Origin: protocol.Origin{SourceID: &src, SourceType: protocol.SourceTypeManual, ChannelLabel: "手动记录",
				Trust: protocol.TrustOwner, ContentTrust: protocol.ContentTrustOwner, ReceivedAt: protocol.NewTime(e.clk.Now())},
			Reason: "test", Actor: core.ActorSystem, CreatedTitle: "测试"})
		if err == nil {
			seq = it.Seq
		}
		return err
	})
	return seq, err
}

func (e *p13Env) bgAction(seq int64, fn func(tx store.WriteTx, in *protocol.ItemActionParams) error) error {
	_, err := e.st.Write(e.ctx, func(tx store.WriteTx) error {
		it, err := tx.Item(seq)
		if err != nil {
			return err
		}
		return fn(tx, &protocol.ItemActionParams{ItemID: protocol.FormatItemID(seq), ExpectedVersion: &it.Version})
	})
	return err
}

// churn 执行一串混合写入：新建、指派、自己处理、完成、不需要处理、路由、暂停、活动记录、清理（删除事项）。
func (e *p13Env) churn(n int, base []int64) error {
	ui := core.Principal{Role: protocol.RoleUI}
	for i := 0; i < n; i++ {
		seq, err := e.bgCreate(fmt.Sprintf("并发 %d", i))
		if err != nil {
			return err
		}
		target := base[i%len(base)]
		switch i % 7 {
		case 0:
			err = e.bgAction(target, func(tx store.WriteTx, in *protocol.ItemActionParams) error {
				_, err := e.c.Transitions.TakeOver(e.ctx, tx, ui, in)
				return err
			})
		case 1:
			err = e.bgAction(seq, func(tx store.WriteTx, in *protocol.ItemActionParams) error {
				_, err := e.c.Transitions.Dismiss(e.ctx, tx, ui, in)
				return err
			})
		case 2:
			_, err = e.st.Write(e.ctx, func(tx store.WriteTx) error {
				it, err := tx.Item(seq)
				if err != nil {
					return err
				}
				_, err = e.c.Transitions.Assign(e.ctx, tx, ui, &protocol.ItemsAssignParams{ItemID: protocol.FormatItemID(seq),
					ClientID: protocol.NullableField[string]{Present: true, Value: ptr(e.ids["beta"])}, ExpectedVersion: &it.Version})
				return err
			})
		case 3:
			_, err = e.st.Write(e.ctx, func(tx store.WriteTx) error {
				r := protocol.Route{SourceID: protocol.SourceIDManual, ClientID: e.ids["alpha"]}
				if i%2 == 0 {
					if err := tx.AddRoute(r); err != nil && !errors.Is(err, store.ErrDuplicate) {
						return err
					}
				} else if err := tx.RemoveRoute(r); err != nil && !errors.Is(err, store.ErrNotFound) {
					return err
				}
				return tx.AppendEventLog(e.clk.Now(), fmt.Sprintf("路由变化 %d", i))
			})
		case 4:
			_, err = e.st.Write(e.ctx, func(tx store.WriteTx) error {
				if err := tx.PutSettings(protocol.Settings{protocol.SettingServiceAccepting: i%2 == 0}); err != nil {
					return err
				}
				tx.Changes().Service = true
				return nil
			})
		case 5:
			// 删除一个已闭环事项（保留期清理的效果）。
			_, err = e.st.Write(e.ctx, func(tx store.WriteTx) error {
				done, err := tx.ListItems(store.ItemQuery{States: []protocol.State{protocol.StateDone}, Limit: 1})
				if err != nil || len(done) == 0 {
					return err
				}
				return tx.DeleteItem(done[0].Seq)
			})
		case 6:
			err = e.bgAction(seq, func(tx store.WriteTx, in *protocol.ItemActionParams) error {
				_, err := e.c.Transitions.TakeOver(e.ctx, tx, ui, in)
				return err
			})
			if err == nil {
				err = e.bgAction(seq, func(tx store.WriteTx, in *protocol.ItemActionParams) error {
					_, err := e.c.Transitions.Accept(e.ctx, tx, ui, in)
					return err
				})
			}
		}
		if err != nil && !isBusinessError(err) {
			return err
		}
	}
	return nil
}

func isBusinessError(err error) bool {
	var pe *protocol.Error
	return errors.As(err, &pe)
}

func (e *p13Env) cursor(t testing.TB) int64 {
	t.Helper()
	var c int64
	_ = e.st.Read(e.ctx, func(tx store.ReadTx) error { c = tx.Cursor(); return nil })
	return c
}

// drainToMarker 写一条活动记录作为结束标记，并把增量应用到读到这条记录为止（同一事务的其他增量都排在它前面）。
func (e *p13Env) drainToMarker(t testing.TB, lr *lineReader, m *uiModel) int64 {
	t.Helper()
	marker := fmt.Sprintf("结束标记 %d", time.Now().UnixNano())
	final := e.write(func(tx store.WriteTx) error { return tx.AppendEventLog(e.clk.Now(), marker) }).Cursor
	for {
		b := lr.next(t, 10*time.Second)
		if b == nil {
			t.Fatalf("subscription closed at seq %d, want %d", m.lastSeq, final)
		}
		ev := decodeEvent(t, b)
		m.applyDelta(t, ev)
		if ev.Event == protocol.EventLogAppended && ev.Seq == final && strings.Contains(string(ev.Data), marker) {
			return final
		}
	}
}

// ---- P-14 ----

// TestP14_SnapshotDeltaContinuityUnderConcurrentWrites：快照分片期间并发写入，增量衔接无缺口、无重复，
// 最终状态与一份新快照一致（SPEC §19.1 P-14、§6.6）。
func TestP14_SnapshotDeltaContinuityUnderConcurrentWrites(t *testing.T) {
	e := newP13(t, func(c *config.Static) { c.RPCSubscriberBuffer = 100000 })
	var base []int64
	for i := range 450 { // 多于两片
		seq, err := e.bgCreate(fmt.Sprintf("已有事项 %d", i))
		if err != nil {
			t.Fatal(err)
		}
		base = append(base, seq)
	}
	errc := make(chan error, 1)
	start := make(chan struct{})
	go func() {
		<-start
		errc <- e.churn(150, base)
	}()
	close(start)
	_, lr := e.subscribeConn(t)
	m := readSnapshot(t, lr, core.MaxOutLineBytes)
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	final := e.drainToMarker(t, lr, m)
	_, lr2 := e.subscribeConn(t)
	fresh := readSnapshot(t, lr2, core.MaxOutLineBytes)
	if fresh.rev != final {
		t.Fatalf("fresh rev %d, want %d", fresh.rev, final)
	}
	m.sameAs(t, fresh)
}

// collectSink 是测试用的 EventSink：收下全部事件。
type collectSink struct {
	mu  sync.Mutex
	evs []protocol.Event
	err error
}

func (s *collectSink) Send(ev protocol.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.evs = append(s.evs, ev)
	return nil
}

func (s *collectSink) take() []protocol.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.evs
	s.evs = nil
	return out
}

// TestP14_BufferedDeltasAroundSnapshotRead：确定性地覆盖三个窗口——登记之后、快照读取之前提交的
// （包含在快照里，seq ≤ rev，必须丢弃）；快照读取之后、发送完毕之前提交的（缓冲，snapshot.end 之后发出）；
// 之后的实时增量。最终状态与新快照一致（SPEC §6.6 第 5 步）。
func TestP14_BufferedDeltasAroundSnapshotRead(t *testing.T) {
	e := newP13(t, nil)
	var base []int64
	for i := range 20 {
		seq, err := e.bgCreate(fmt.Sprintf("事项 %d", i))
		if err != nil {
			t.Fatal(err)
		}
		base = append(base, seq)
	}
	h := hubFor(e.c)
	sink := &collectSink{}
	_, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub := &subscription{sink: sink, cancel: cancel, bufMax: 10000}
	if err := h.add(e.ctx, sub); err != nil {
		t.Fatal(err)
	}
	defer h.remove(sub)
	if err := e.churn(10, base); err != nil { // 窗口一
		t.Fatal(err)
	}
	snap, err := BuildSnapshot(e.ctx, e.c, core.MaxOutLineBytes)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.churn(10, base); err != nil { // 窗口二：缓冲
		t.Fatal(err)
	}
	sub.mu.Lock()
	buffered := len(sub.buf)
	sub.mu.Unlock()
	if buffered == 0 {
		t.Fatalf("expected deltas buffered during the snapshot")
	}
	m := applySnapshot(t, snap.Events, core.MaxOutLineBytes)
	if err := sub.goLive(snap.Rev); err != nil {
		t.Fatal(err)
	}
	if err := e.churn(10, base); err != nil { // 窗口三：实时
		t.Fatal(err)
	}
	for _, ev := range sink.take() {
		m.applyDelta(t, ev)
	}
	fresh, err := BuildSnapshot(e.ctx, e.c, core.MaxOutLineBytes)
	if err != nil {
		t.Fatal(err)
	}
	if m.lastSeq != fresh.Rev {
		t.Fatalf("model reached seq %d, cursor is %d", m.lastSeq, fresh.Rev)
	}
	m.sameAs(t, applySnapshot(t, fresh.Events, core.MaxOutLineBytes))

	// notify 只推给最近建立的订阅，seq 不小于 rev+1，客户端不会把它当作快照内的事件丢掉。
	h.setLatest(sub)
	if !NotifyPusher(e.c).PushNotify(protocol.Notify{ID: "n1", Category: protocol.NotifyReview, Title: "t", Body: "b"}, 1) {
		t.Fatal("PushNotify to the latest subscription failed")
	}
	evs := sink.take()
	if len(evs) != 1 || evs[0].Event != protocol.EventNotify || evs[0].Seq <= snap.Rev {
		t.Fatalf("notify event: %+v", evs)
	}
}

// TestP14_SubscriberOverflowDisconnects：订阅缓冲（rpc.subscriber_buffer，取最小值 100）溢出时断开该订阅，
// 正常读取的订阅不受影响，重连后重新取得快照（SPEC §6.6、§19.1 P-14）。
func TestP14_SubscriberOverflowDisconnects(t *testing.T) {
	e := newP13(t, func(c *config.Static) { c.RPCSubscriberBuffer = 100 })
	_, healthy := e.subscribeConn(t)
	m := readSnapshot(t, healthy, 0)

	// 一个从不读取的订阅连接：套接字缓冲很快写满，事件堆积到 100 条后服务断开它。
	stall, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: e.sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer stall.Close()
	_ = stall.SetReadBuffer(1024)
	b, _ := json.Marshal(protocol.Request{V: 1, ID: "s-2", Method: protocol.MethodSubscribe, Token: uiToken, Params: json.RawMessage(`{}`)})
	if _, err := stall.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(hubFor(e.c).snapshotSubs()) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	long := strings.Repeat("填充", 200)
	for i := 0; i < 1500; i++ {
		if _, err := e.bgCreate(fmt.Sprintf("洪水 %d %s", i, long)); err != nil {
			t.Fatal(err)
		}
		// 正常的订阅一直在读：它收到全部增量，不会被断开。
		for {
			select {
			case line, ok := <-healthy.lines:
				if !ok {
					t.Fatalf("healthy subscriber was disconnected")
				}
				m.applyDelta(t, decodeEvent(t, line))
				continue
			default:
			}
			break
		}
	}
	// 被拖住的订阅已被服务断开：读完套接字里已有的数据后得到 EOF。
	_ = stall.SetReadDeadline(time.Now().Add(30 * time.Second))
	r := bufio.NewReader(stall)
	for {
		if _, err := r.ReadBytes('\n'); err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				t.Fatalf("stalled subscriber was not disconnected")
			}
			break
		}
	}
	final := e.drainToMarker(t, healthy, m)
	// 重新订阅取得新的快照，与一直在线的订阅维护的状态一致。
	_, again := e.subscribeConn(t)
	fresh := readSnapshot(t, again, 0)
	if fresh.rev != final {
		t.Fatalf("resubscribe rev %d, cursor %d", fresh.rev, final)
	}
	m.sameAs(t, fresh)
}

// ---- 行长上限下的快照分片边界（AM-006 P06-4、§14.1） ----

func TestP13Line_ChunkSnapshotItemsBoundary(t *testing.T) {
	item := func(n int) json.RawMessage { return json.RawMessage(`"` + strings.Repeat("x", n-2) + `"`) }
	const rev = 42
	empty := protocol.Event{V: 1, Event: protocol.EventSnapshotItems, Seq: rev, Data: json.RawMessage(`{"items":[]}`)}
	overhead := len(canon(t, empty))
	items := []json.RawMessage{item(100), item(100), item(100), item(100), item(100)}
	// 恰好放下 3 个：overhead + 3*100 + 2 个逗号。
	exact := overhead + 3*100 + 2
	chunks, err := ChunkSnapshotItems(rev, items, exact)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 2 {
		t.Fatalf("budget %d: %d chunks, want 2", exact, len(chunks))
	}
	for _, c := range chunks {
		if n := len(canon(t, c)); n > exact {
			t.Fatalf("chunk %d bytes > budget %d", n, exact)
		}
		if c.Seq != rev {
			t.Fatalf("chunk seq %d", c.Seq)
		}
	}
	if n := len(canon(t, chunks[0])); n != exact {
		t.Fatalf("first chunk should use the budget exactly: %d != %d", n, exact)
	}
	// 少一个字节：每片只能放 2 个。
	chunks, err = ChunkSnapshotItems(rev, items, exact-1)
	if err != nil || len(chunks) != 3 {
		t.Fatalf("budget-1: %d chunks, %v", len(chunks), err)
	}
	// 单个事项放不进一片：报错，绝不发出超限的行。
	if _, err := ChunkSnapshotItems(rev, items, overhead+99); !errors.Is(err, ErrSnapshotTooLarge) {
		t.Fatalf("oversized item: %v", err)
	}
	// 条数上限 200。
	many := make([]json.RawMessage, 401)
	for i := range many {
		many[i] = item(10)
	}
	chunks, err = ChunkSnapshotItems(rev, many, 1<<20)
	if err != nil || len(chunks) != 3 {
		t.Fatalf("count limit: %d chunks, %v", len(chunks), err)
	}
	var d struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(chunks[0].Data, &d); err != nil || len(d.Items) != protocol.SnapshotMaxItemsPerChunk {
		t.Fatalf("first chunk items: %d %v", len(d.Items), err)
	}
	if chunks, _ := ChunkSnapshotItems(rev, nil, 1<<20); len(chunks) != 0 {
		t.Fatalf("no items should produce no chunk")
	}
}

// TestP13Line_SnapshotUnderSmallLineLimit：rpc.max_line_bytes 取最小值 64 KiB 时，快照、增量、归档与导出的
// 每一行都不超过上限，且所有事项恰好出现一次（§6.1、§14.1、AM-006 P06-4）。
func TestP13Line_SnapshotUnderSmallLineLimit(t *testing.T) {
	const limit = 65536
	e := newP13(t, func(c *config.Static) { c.RPCMaxLineBytes = limit })
	summary := strings.Repeat("很长的摘要<>&\"", 40)
	for i := range 300 {
		e.sourceItem(fmt.Sprintf("长事项 %d", i), summary)
	}
	for i := range 120 { // 活动记录多到 snapshot.meta 也要靠裁剪才放得下时，仍不能超限。
		e.write(func(tx store.WriteTx) error {
			return tx.AppendEventLog(e.clk.Now(), fmt.Sprintf("活动 %d %s", i, strings.Repeat("记", 300)))
		})
	}
	_, lr := e.subscribeConn(t)
	var evs []protocol.Event
	chunks := 0
	for {
		b := lr.next(t, 10*time.Second)
		if len(b)-1 > limit {
			t.Fatalf("line of %d bytes > %d", len(b)-1, limit)
		}
		ev := decodeEvent(t, b)
		evs = append(evs, ev)
		if ev.Event == protocol.EventSnapshotItems {
			chunks++
		}
		if ev.Event == protocol.EventSnapshotEnd {
			break
		}
	}
	m := applySnapshot(t, evs, limit)
	if len(m.items) != 300 || chunks < 5 {
		t.Fatalf("items %d in %d chunks", len(m.items), chunks)
	}
	// 增量同样受限。
	e.sourceItem("增量", summary)
	b := lr.next(t, 5*time.Second)
	if len(b)-1 > limit {
		t.Fatalf("delta line %d bytes", len(b)-1)
	}
	// 归档：一页 200 条的长事项超过一行时自动截断，并给出 next。
	for i := range 3 {
		seq := e.sourceItem(fmt.Sprintf("归档长事项 %d", i), summary)
		e.mustOK(protocol.MethodItemsDismiss, map[string]any{"item_id": protocol.FormatItemID(seq), "expected_version": e.item(seq).Version}, nil)
	}
	c := e.dial()
	r := c.call(uiToken, protocol.MethodItemsArchive, map[string]any{"limit": 200})
	if !r.OK {
		t.Fatalf("archive: %+v", r.Error)
	}
}

func TestP14SnapshotClientWindow(t *testing.T) {
	e := newP13(t, nil)
	e.write(func(tx store.WriteTx) error {
		for i := range 54 {
			name := fmt.Sprintf("window-%02d", i)
			state := protocol.ClientExpired
			if i%2 == 0 {
				state = protocol.ClientRejected
			}
			if i == 53 {
				state = protocol.ClientPending
			}
			seen := p13T0.Add(time.Duration(60-i) * time.Hour)
			if err := tx.InsertClient(&store.Client{ID: name, Kind: protocol.ClientAgent, Name: name, DisplayName: name, Letter: "W", State: state, TokenHash: name, CreatedAt: p13T0, LastSeenAt: &seen}); err != nil {
				return err
			}
		}
		return nil
	})
	snap, err := BuildSnapshot(e.ctx, e.c, core.MaxOutLineBytes)
	if err != nil {
		t.Fatal(err)
	}
	clients := applySnapshot(t, snap.Events, core.MaxOutLineBytes).clients
	if len(clients) != 53 || clients["window-53"] == "" || clients["window-00"] == "" || clients["window-50"] != "" {
		t.Fatalf("unexpected client window: %v", clients)
	}
}

func TestP13LineFitMetaKeepsNewestLogThatFits(t *testing.T) {
	meta := protocol.SnapshotMetaData{Clients: protocol.List[protocol.ClientView]{{ID: "client"}}}
	for i := range 40 {
		meta.Log = append(meta.Log, protocol.LogLine{At: protocol.NewTime(p13T0), Text: fmt.Sprintf("entry %d", i)})
	}
	want := meta
	want.Log = want.Log[1:]
	ev, err := protocol.NewEvent(protocol.EventSnapshotMeta, 1, want)
	if err != nil {
		t.Fatal(err)
	}
	budget, err := eventLineLen(ev)
	if err != nil {
		t.Fatal(err)
	}
	got, err := fitMeta(1, meta, budget)
	if err != nil || string(got.Data) != string(ev.Data) {
		t.Fatalf("unexpected trimmed metadata: %v %s", err, got.Data)
	}
}
