package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
)

// I2 的端到端测试辅助：真实的 loopbackd、loopbackctl 进程，加上经假 LoopbackI2.app 里的中继扮演 App（§6.3）。
// 所有路径都在临时目录里，经 LOOPBACK_* 与临时 HOME 注入；不安装任何东西，不碰真实的数据与凭据目录。

// i2Deadline 是等待某个条件成立的上限（带期限的轮询或事件，不用固定 sleep）。
const i2Deadline = 30 * time.Second

// i2BundleID 是测试用的 ui.bundle_id：假 App 的 Info.plist 与测试服务的配置都用它，不会与真正的 Loopback.app 混淆。
const i2BundleID = "dev.loopback.i2-tests"

// i2Config 是 I2 系统的 <data_dir>/config.toml：放宽限速（测试会轮询），缩小分块，让成果走多块上传；
// 服务日志开到 debug，让每个成功的请求也写一行日志，X-04 的检索落在最详尽的日志上。
const i2Config = `
[ui]
bundle_id = "` + i2BundleID + `"
[log]
level = "debug"
[rpc]
max_line_bytes = 65536
[rate]
per_client_rps = 10000
burst = 10000

[artifacts]
chunk_bytes = 4096
`

// i2MakeUIBundle 创建测试用的 LoopbackI2.app（Info.plist 的 CFBundleIdentifier 取测试配置的 ui.bundle_id），
// 返回中继可执行文件应放的路径（Contents/MacOS 下）。
func i2MakeUIBundle(dir string) (string, error) {
	bundle := filepath.Join(dir, "LoopbackI2.app", "Contents")
	if err := os.MkdirAll(filepath.Join(bundle, "MacOS"), 0o700); err != nil {
		return "", err
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>` + i2BundleID + `</string>
<key>CFBundleExecutable</key><string>i2uirelay</string>
</dict></plist>
`
	if err := os.WriteFile(filepath.Join(bundle, "Info.plist"), []byte(plist), 0o600); err != nil {
		return "", err
	}
	return filepath.Join(bundle, "MacOS", "i2uirelay"), nil
}

// i2Sys 是一套运行中的回环：loopbackd 子进程与它的隔离目录。
type i2Sys struct {
	t       *testing.T
	d       *daemonDirs
	p       *daemonProc
	uiToken string
}

// i2Start 在临时目录里起 loopbackd（正常模式），读出 ui.token。
func i2Start(t *testing.T) *i2Sys { return i2StartEnv(t) }

// i2StartEnv 同 i2Start，但向 loopbackd（及同一组目录上的重启）额外注入环境变量 kv（形如 "K=V"）。
// 用于 LOOPBACK_FEISHU_BASE_URL 这类只供测试的开关。
func i2StartEnv(t *testing.T, kv ...string) *i2Sys {
	t.Helper()
	d := newDaemonDirs(t)
	d.Extra = append(d.Extra, kv...)
	d.mkData(t)
	if err := os.WriteFile(filepath.Join(d.Data, config.ConfigFile), []byte(i2Config), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &i2Sys{t: t, d: d}
	s.boot()
	b, err := os.ReadFile(filepath.Join(d.Data, config.UITokenFile))
	if err != nil {
		t.Fatal(err)
	}
	s.uiToken = strings.TrimSpace(string(b))
	return s
}

// boot 起进程并等到服务处于正常模式。
func (s *i2Sys) boot() {
	s.t.Helper()
	s.p = startDaemon(s.t, s.d)
	c := s.p.waitDial(s.d.Socket)
	h := c.hello()
	if h.Service.Mode != protocol.ModeNormal {
		s.t.Fatalf("loopbackd 未进入正常模式：%+v；输出：\n%s", h.Service, s.p.stderr.String())
	}
	_ = c.c.Close()
}

// restart 发 SIGTERM 等它以 0 退出，再在同一组目录上重新启动（§16 F5）。
func (s *i2Sys) restart() {
	s.t.Helper()
	s.p.stop()
	s.boot()
}

// ---- loopbackctl ----

// i2Out 是一次 loopbackctl 调用的结果。
type i2Out struct {
	Args   []string
	Stdout string
	Stderr string
	Code   int
}

func (o i2Out) String() string {
	return fmt.Sprintf("loopbackctl %q → exit %d\nstdout:\n%s\nstderr:\n%s", o.Args, o.Code, o.Stdout, o.Stderr)
}

// errCode 返回 stderr 第一行 `error: <CODE>` 里的码（§7.3）。
func (o i2Out) errCode() string {
	first, _, _ := strings.Cut(o.Stderr, "\n")
	code, ok := strings.CutPrefix(first, "error: ")
	if !ok {
		return ""
	}
	return strings.TrimSpace(code)
}

// i2Proc 是后台运行的 loopbackctl。
type i2Proc struct {
	out  i2Out
	so   *syncBuffer
	se   *syncBuffer
	done chan struct{}
}

func (s *i2Sys) ctlAsync(args ...string) *i2Proc {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*i2Deadline)
	cmd := exec.CommandContext(ctx, i2CtlBin, args...)
	cmd.Env = s.d.env()
	cmd.Dir = s.d.Base
	so, se := &syncBuffer{}, &syncBuffer{}
	cmd.Stdout, cmd.Stderr = so, se
	p := &i2Proc{so: so, se: se, done: make(chan struct{}), out: i2Out{Args: args}}
	if err := cmd.Start(); err != nil {
		cancel()
		s.t.Fatal(err)
	}
	go func() {
		defer cancel()
		err := cmd.Wait()
		p.out.Code = cmd.ProcessState.ExitCode()
		var ee *exec.ExitError
		if err != nil && !errors.As(err, &ee) {
			p.out.Code = -2
		}
		p.out.Stdout, p.out.Stderr = so.String(), se.String()
		close(p.done)
	}()
	s.t.Cleanup(func() {
		select {
		case <-p.done:
		default:
			_ = cmd.Process.Kill()
			<-p.done
		}
	})
	return p
}

// wait 等后台命令结束。
func (p *i2Proc) wait(t *testing.T) i2Out {
	t.Helper()
	select {
	case <-p.done:
		return p.out
	case <-time.After(2 * i2Deadline):
		t.Fatalf("loopbackctl %q 没有结束；stdout:\n%s\nstderr:\n%s", p.out.Args, p.so.String(), p.se.String())
		return p.out
	}
}

func (s *i2Sys) ctl(args ...string) i2Out { s.t.Helper(); return s.ctlAsync(args...).wait(s.t) }

// ctlJSON 以 --json 运行，要求退出码 0，把 stdout（恰好一个 JSON 文档，§7.1）严格解析进 out。
func (s *i2Sys) ctlJSON(out any, args ...string) i2Out {
	s.t.Helper()
	o := s.ctl(append([]string{"--json"}, args...)...)
	if o.Code != 0 {
		s.t.Fatalf("意外失败：%s", o)
	}
	i2DecodeOne(s.t, o, out)
	return o
}

func i2DecodeOne(t *testing.T, o i2Out, out any) {
	t.Helper()
	if out == nil {
		var raw json.RawMessage
		out = &raw
	}
	if err := json.Unmarshal([]byte(o.Stdout), out); err != nil {
		t.Fatalf("stdout 不是 JSON：%v\n%s", err, o)
	}
}

// ctlFail 要求以 exit 退出，且 stderr 第一行是 `error: <code>`（§7.3、C-01）。
func (s *i2Sys) ctlFail(exit int, code string, args ...string) i2Out {
	s.t.Helper()
	o := s.ctl(args...)
	i2ExpectFail(s.t, o, exit, code)
	return o
}

func i2ExpectFail(t *testing.T, o i2Out, exit int, code string) {
	t.Helper()
	if o.Code != exit || o.errCode() != code {
		t.Fatalf("want exit %d error %s, got %s", exit, code, o)
	}
}

// ---- 凭据 ----

// credentials 读 LOOPBACK_CONFIG_DIR/credentials.json（§7.1），并检查权限 0600。
func (s *i2Sys) credentials() protocol.CredentialsFile {
	s.t.Helper()
	path := filepath.Join(s.d.Config, protocol.CredentialsFileName)
	fi, err := os.Stat(path)
	if err != nil {
		s.t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		s.t.Fatalf("凭据文件权限 %v，应为 0600", fi.Mode().Perm())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		s.t.Fatal(err)
	}
	var f protocol.CredentialsFile
	if err := json.Unmarshal(b, &f); err != nil {
		s.t.Fatalf("凭据文件：%v", err)
	}
	return f
}

// credential 返回 name 在本实例下的凭据。
func (s *i2Sys) credential(name string) protocol.Credential {
	s.t.Helper()
	f := s.credentials()
	if len(f.Instances) != 1 {
		s.t.Fatalf("凭据文件中有 %d 个实例", len(f.Instances))
	}
	for _, inst := range f.Instances {
		cr, ok := inst[name]
		if !ok {
			s.t.Fatalf("凭据文件里没有 %s", name)
		}
		return cr
	}
	return protocol.Credential{}
}

// ---- UI（经假 LoopbackI2.app 里的中继）----

// i2PipeWire 把中继进程的 stdin/stdout 包装成 wire。
type i2PipeWire struct {
	r, w *os.File
	cmd  *exec.Cmd
	done chan struct{}
}

func (p *i2PipeWire) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p *i2PipeWire) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p *i2PipeWire) SetDeadline(t time.Time) error {
	if err := p.r.SetReadDeadline(t); err != nil {
		return err
	}
	return p.w.SetWriteDeadline(t)
}

// Close 关掉中继的 stdin（中继随即半关闭 socket），并结束中继进程。
func (p *i2PipeWire) Close() error {
	_ = p.w.Close()
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.done
	}
	return p.r.Close()
}

// uiWire 启动一个中继进程并连上服务。
func (s *i2Sys) uiWire() *i2PipeWire {
	s.t.Helper()
	inR, inW, err := os.Pipe()
	if err != nil {
		s.t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		s.t.Fatal(err)
	}
	cmd := exec.Command(i2RelayBin, s.d.Socket)
	cmd.Env = s.d.env()
	cmd.Stdin, cmd.Stdout = inR, outW
	errBuf := &syncBuffer{}
	cmd.Stderr = errBuf
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	_ = inR.Close()
	_ = outW.Close()
	p := &i2PipeWire{r: outR, w: inW, cmd: cmd, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(p.done) }()
	s.t.Cleanup(func() {
		_ = p.Close()
		if s.t.Failed() && errBuf.String() != "" {
			s.t.Logf("UI 中继 stderr：%s", errBuf.String())
		}
	})
	return p
}

// ui 返回一个以 UI 身份调用的连接（§6.3：ui.token + bundle 校验）。
func (s *i2Sys) ui() *conn {
	s.t.Helper()
	w := s.uiWire()
	c := &conn{t: s.t, c: w, r: bufio.NewReader(w), token: s.uiToken}
	// 确认服务把它认作 UI：UI 方法可用。
	var st protocol.SettingsResult
	c.mustOK("", protocol.MethodSettingsGet, protocol.EmptyParams{}, &st)
	return c
}

// raw 返回一个直连 socket 的连接（智能体、来源、匿名用）。
func (s *i2Sys) raw() *conn {
	s.t.Helper()
	return dial(s.t, s.d.Socket)
}

// item 用 UI 读事项（含时间线）。
func i2Item(c *conn, id string) protocol.ItemView {
	c.t.Helper()
	var r protocol.ItemsGetResult
	c.mustOK("", protocol.MethodItemsGet, protocol.ItemsGetParams{ItemID: id}, &r)
	return r.Item
}

func i2Timeline(v protocol.ItemView) []protocol.TimelineType {
	var out []protocol.TimelineType
	if v.Timeline != nil {
		for _, e := range *v.Timeline {
			out = append(out, e.Type)
		}
	}
	return out
}

// ---- 订阅（§6.6）----

// i2Sub 是一个 UI 订阅：按快照与增量维护读模型，并逐条检查 seq 规则（§6.6、AM-002、AM-015）。
type i2Sub struct {
	t    *testing.T
	w    *i2PipeWire
	c    *conn
	mu   sync.Mutex
	cond chan struct{}

	rev       int64
	snapEnded bool
	lastInc   int64 // 最近一条增量（非 notify）事件的 seq
	maxSent   int64 // 已收到事件的最大 seq
	items     map[string]protocol.ItemView
	clients   map[string]protocol.ClientView
	sources   map[string]protocol.SourceView
	routes    []protocol.Route
	counts    protocol.Counts
	service   protocol.ServiceView
	settings  protocol.Settings
	notifies  []protocol.Notify
	lastEvent protocol.EventName
	closed    bool
	problems  []string
}

// subscribe 建立 UI 订阅，等到 snapshot.end。
func (s *i2Sys) subscribe() *i2Sub {
	s.t.Helper()
	w := s.uiWire()
	c := &conn{t: s.t, c: w, r: bufio.NewReader(w), token: s.uiToken}
	sub := &i2Sub{t: s.t, w: w, c: c, cond: make(chan struct{}, 1),
		items: map[string]protocol.ItemView{}, clients: map[string]protocol.ClientView{}, sources: map[string]protocol.SourceView{}}
	id, line := c.request(s.uiToken, protocol.MethodSubscribe, protocol.EmptyParams{})
	resp := c.raw(line)
	if !resp.OK || resp.ID != id {
		s.t.Fatalf("subscribe 失败：%+v %+v", resp, resp.Error)
	}
	_ = w.SetDeadline(time.Time{})
	go sub.loop()
	sub.waitFor("snapshot.end", func() bool { return sub.snapEnded })
	return sub
}

func (sub *i2Sub) loop() {
	for {
		line, err := sub.c.r.ReadBytes('\n')
		if err != nil {
			sub.mu.Lock()
			sub.closed = true
			sub.mu.Unlock()
			sub.signal()
			return
		}
		sub.mu.Lock()
		sub.apply(line)
		sub.mu.Unlock()
		sub.signal()
	}
}

func (sub *i2Sub) signal() {
	select {
	case sub.cond <- struct{}{}:
	default:
	}
}

func (sub *i2Sub) bad(format string, args ...any) {
	sub.problems = append(sub.problems, fmt.Sprintf(format, args...))
}

// apply 应用一条事件（调用方持有 mu）。
func (sub *i2Sub) apply(line []byte) {
	var ev protocol.Event
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ev); err != nil || ev.V != protocol.Version {
		sub.bad("事件信封不合法：%v %s", err, line)
		return
	}
	mk, ok := protocol.EventData[ev.Event]
	if !ok {
		sub.bad("未知事件 %s", ev.Event)
		return
	}
	data := mk()
	if err := protocol.DecodeWire(ev.Data, data); err != nil {
		sub.bad("%s 的 data 不符合冻结类型：%v %s", ev.Event, err, ev.Data)
		return
	}
	switch ev.Event {
	case protocol.EventSnapshotBegin:
		if sub.lastEvent != "" {
			sub.bad("duplicate snapshot.begin")
		}
	case protocol.EventSnapshotItems, protocol.EventSnapshotMeta:
		if sub.lastEvent != protocol.EventSnapshotBegin && sub.lastEvent != protocol.EventSnapshotItems {
			sub.bad("unexpected %s after %s", ev.Event, sub.lastEvent)
		}
	case protocol.EventSnapshotEnd:
		if sub.lastEvent != protocol.EventSnapshotMeta {
			sub.bad("missing snapshot.meta")
		}
	}
	sub.lastEvent = ev.Event
	switch ev.Event {
	case protocol.EventSnapshotBegin, protocol.EventSnapshotItems, protocol.EventSnapshotMeta, protocol.EventSnapshotEnd:
		if ev.Event == protocol.EventSnapshotBegin {
			d := data.(*protocol.SnapshotBeginData)
			sub.rev, sub.counts = d.Rev, d.Counts
		}
		if sub.snapEnded {
			sub.bad("快照结束后又收到 %s", ev.Event)
		}
		if ev.Seq != sub.rev {
			sub.bad("%s 的 seq=%d，应等于 rev=%d", ev.Event, ev.Seq, sub.rev)
		}
	case protocol.EventNotify:
		if !sub.snapEnded {
			sub.bad("快照结束前收到 notify")
		}
		if ev.Seq < sub.rev+1 || ev.Seq < sub.maxSent {
			sub.bad("notify seq=%d 小于 rev+1=%d 或已发出的最大 seq=%d（AM-015）", ev.Seq, sub.rev+1, sub.maxSent)
		}
	default:
		if !sub.snapEnded {
			sub.bad("快照结束前收到增量 %s", ev.Event)
		}
		if ev.Seq <= sub.rev {
			sub.bad("增量 %s 的 seq=%d 不大于 rev=%d", ev.Event, ev.Seq, sub.rev)
		}
		if ev.Seq < sub.lastInc {
			sub.bad("增量 %s 的 seq=%d 小于上一条增量 %d（事务之间应递增）", ev.Event, ev.Seq, sub.lastInc)
		}
		sub.lastInc = ev.Seq
	}
	if ev.Seq > sub.maxSent {
		sub.maxSent = ev.Seq
	}
	switch d := data.(type) {
	case *protocol.SnapshotItemsData:
		for _, it := range d.Items {
			sub.items[it.ID] = it
		}
	case *protocol.SnapshotMetaData:
		for _, c := range d.Clients {
			sub.clients[c.ID] = c
		}
		for _, s := range d.Sources {
			sub.sources[s.ID] = s
		}
		sub.routes, sub.settings, sub.service = d.Routes, d.Settings, d.Service
	case *protocol.SnapshotEndData:
		if d.Rev != sub.rev {
			sub.bad("snapshot.end rev=%d，begin rev=%d", d.Rev, sub.rev)
		}
		sub.snapEnded = true
	case *protocol.ItemUpsertedData:
		if d.Item.Timeline != nil {
			sub.bad("item.upserted 不应带时间线")
		}
		sub.items[d.Item.ID] = d.Item
	case *protocol.ItemRemovedData:
		delete(sub.items, d.ItemID)
	case *protocol.ClientUpsertedData:
		sub.clients[d.Client.ID] = d.Client
	case *protocol.ClientRemovedData:
		delete(sub.clients, d.ClientID)
	case *protocol.SourceUpsertedData:
		sub.sources[d.Source.ID] = d.Source
	case *protocol.RoutesChangedData:
		sub.routes = d.Routes
	case *protocol.ServiceChangedData:
		sub.service = d.Service
	case *protocol.SettingsChangedData:
		sub.settings = d.Settings
	case *protocol.CountsChangedData:
		sub.counts = d.Counts
	case *protocol.NotifyData:
		sub.notifies = append(sub.notifies, d.Notify)
	}
}

// waitFor 等 cond（在持有 mu 时求值）成立；途中发现 seq 规则问题立即失败。
func (sub *i2Sub) waitFor(what string, cond func() bool) {
	sub.t.Helper()
	deadline := time.NewTimer(i2Deadline)
	defer deadline.Stop()
	for {
		sub.mu.Lock()
		ok := cond()
		problems := append([]string(nil), sub.problems...)
		closed := sub.closed
		sub.mu.Unlock()
		if len(problems) > 0 {
			sub.t.Fatalf("订阅事件不合规：\n%s", strings.Join(problems, "\n"))
		}
		if ok {
			return
		}
		if closed {
			sub.t.Fatalf("等待 %s 时订阅被断开", what)
		}
		select {
		case <-sub.cond:
		case <-deadline.C:
			sub.t.Fatalf("等待超时：%s", what)
		}
	}
}

// waitClosed 等服务断开这个订阅（§6.6：data.clear 之后）。
func (sub *i2Sub) waitClosed() {
	sub.t.Helper()
	deadline := time.Now().Add(i2Deadline)
	for {
		sub.mu.Lock()
		closed := sub.closed
		sub.mu.Unlock()
		if closed {
			return
		}
		if time.Now().After(deadline) {
			sub.t.Fatal("订阅没有被服务断开")
		}
		select {
		case <-sub.cond:
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (sub *i2Sub) close() { _ = sub.w.Close() }

// notifiesCopy 返回已收到的通知。
func (sub *i2Sub) notifiesCopy() []protocol.Notify {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	return append([]protocol.Notify(nil), sub.notifies...)
}

// i2Canon 把视图序列化成可比较的 JSON（去掉时间线）。
func i2Canon(t *testing.T, v protocol.ItemView) string {
	t.Helper()
	v.Timeline = nil
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// consistent 断言读模型里的这些事项与 items.get 一致（§6.6：快照加增量等于当前状态）。
// 计时器等后台事务可能夹在中间，所以轮询到两边对上为止。
func (sub *i2Sub) consistent(ui *conn, ids ...string) {
	sub.t.Helper()
	for _, id := range ids {
		var want, got string
		ok := false
		deadline := time.Now().Add(i2Deadline)
		for time.Now().Before(deadline) {
			want = i2Canon(sub.t, i2Item(ui, id))
			sub.mu.Lock()
			v, has := sub.items[id]
			problems := len(sub.problems)
			sub.mu.Unlock()
			if problems > 0 {
				sub.waitFor("", func() bool { return true })
			}
			if has {
				got = i2Canon(sub.t, v)
			}
			if has && got == want {
				ok = true
				break
			}
			select {
			case <-sub.cond:
			case <-time.After(100 * time.Millisecond):
			}
		}
		if !ok {
			sub.t.Fatalf("订阅读模型与 items.get 不一致（%s）：\nmodel: %s\nget:   %s", id, got, want)
		}
	}
	// 计数与 status 一致。
	sub.waitFor("counts 与 status 一致", func() bool { return true })
	var st protocol.StatusResult
	deadline := time.Now().Add(i2Deadline)
	for {
		ui.mustOK("", protocol.MethodStatus, protocol.StatusParams{}, &st)
		sub.mu.Lock()
		same := st.Counts != nil && reflect.DeepEqual(*st.Counts, sub.counts)
		cur := sub.counts
		sub.mu.Unlock()
		if same {
			return
		}
		if time.Now().After(deadline) {
			sub.t.Fatalf("订阅 counts=%+v，status counts=%+v", cur, st.Counts)
		}
		select {
		case <-sub.cond:
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// ---- 智能体与来源 ----

// i2Agent 注册并同意一个智能体，返回 client_id。
func (s *i2Sys) agent(ui *conn, name string) string {
	s.t.Helper()
	var reg struct {
		ClientID string               `json:"client_id"`
		State    protocol.ClientState `json:"state"`
	}
	s.ctlJSON(&reg, "--agent", name, "register")
	if reg.State != protocol.ClientPending || reg.ClientID == "" {
		s.t.Fatalf("register %s：%+v", name, reg)
	}
	ui.mustOK("", protocol.MethodClientsApprove, protocol.ClientIDParams{ClientID: reg.ClientID}, nil)
	return reg.ClientID
}

// i2Source 注册并同意一个命令行来源，返回 client_id（来源编号为 src_cli_<client_id>，§9.3）。
func (s *i2Sys) source(ui *conn, name string) string {
	s.t.Helper()
	var reg struct {
		ClientID string               `json:"client_id"`
		State    protocol.ClientState `json:"state"`
	}
	s.ctlJSON(&reg, "--source", name, "register")
	ui.mustOK("", protocol.MethodClientsApprove, protocol.ClientIDParams{ClientID: reg.ClientID}, nil)
	return reg.ClientID
}

// create 用 UI 建一个事项（items.create，T2/T3/T3b）。
func i2Create(ui *conn, title string, assign protocol.AssignTo) (string, int64) {
	ui.t.Helper()
	var r protocol.ItemsCreateResult
	ui.mustOK("", protocol.MethodItemsCreate, protocol.ItemsCreateParams{Title: title, AssignTo: assign}, &r)
	return r.ItemID, r.Cursor
}
