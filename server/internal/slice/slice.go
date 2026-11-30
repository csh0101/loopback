// Package slice 是第 0b 波“最小流程”的临时内存实现（SPEC 附录 E 第 0b 波）：
// 在真实 Unix socket 上跑通 register → UI approve → push → claim → submit → accept，
// 用来验证信封、方法登记表、身份与租约字段能串起来。
//
// 只给 server/e2e 使用；不含任何正式业务实现，第 2 波结束后由主控删除（PACKAGES.json P00 notes）。
package slice

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/rpc"
	"github.com/csh0101/loopback/server/internal/store"
)

// Version 是 slice 报告的 server_version。
const Version = "0.0.0-slice"

// Options 是启动参数（路径来自 LOOPBACK_DATA_DIR、LOOPBACK_SOCKET，由调用方解析）。
type Options struct {
	DataDir string
	Socket  string
}

// Server 是内存版最小服务。
type Server struct {
	ln      *net.UnixListener
	reg     *rpc.Registry
	uiToken string
	wg      sync.WaitGroup

	mu       sync.Mutex
	cursor   int64
	nextSeq  int64
	clients  map[string]*store.Client // id → client
	items    map[int64]*item
	refIndex map[string]int64 // source_id + "\x00" + ref → seq
	conns    map[net.Conn]bool
	closed   bool
}

type item struct {
	timeline protocol.List[protocol.TimelineEvent]
	row      store.Item
	leases   map[string]*store.Lease // hash → lease
	sub      *store.Submission
	refKey   string
	created  time.Time
}

func (it *item) record(actor string, kind protocol.TimelineType, text string, data protocol.TimelineData) {
	it.timeline = append(it.timeline, protocol.TimelineEvent{Seq: int64(len(it.timeline) + 1), At: protocol.NewTime(it.row.UpdatedAt), Actor: actor, Type: kind, Text: text, Data: data})
}

// Start 写入 ui.token（0600），以 0700 目录、0600 权限绑定 socket 并开始服务。
func Start(o Options) (*Server, error) {
	if err := os.MkdirAll(o.DataDir, 0o700); err != nil {
		return nil, err
	}
	tok, err := randomToken()
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(o.DataDir, "ui.token"), []byte(tok), 0o600); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(o.Socket), 0o700); err != nil {
		return nil, err
	}
	_ = os.Remove(o.Socket)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: o.Socket, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(o.Socket, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	s := &Server{ln: ln, reg: rpc.NewRegistry(), uiToken: tok, clients: map[string]*store.Client{},
		items: map[int64]*item{}, refIndex: map[string]int64{}, conns: map[net.Conn]bool{}}
	s.register()
	s.wg.Add(1)
	go s.accept()
	return s, nil
}

// Registry 返回 slice 使用的登记表（测试用来核对方法归属）。
func (s *Server) Registry() *rpc.Registry { return s.reg }

// Close 停止服务并等待连接结束。
func (s *Server) Close() error {
	s.mu.Lock()
	s.closed = true
	for c := range s.conns {
		c.Close()
	}
	s.mu.Unlock()
	err := s.ln.Close()
	s.wg.Wait()
	return err
}

func (s *Server) accept() {
	defer s.wg.Done()
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			c.Close()
			return
		}
		s.conns[c] = true
		s.mu.Unlock()
		s.wg.Add(1)
		go s.serve(c)
	}
}

func (s *Server) serve(c net.Conn) {
	defer s.wg.Done()
	defer func() { s.mu.Lock(); delete(s.conns, c); s.mu.Unlock(); c.Close() }()
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	enc := json.NewEncoder(c)
	for sc.Scan() {
		resp := s.handle(sc.Bytes())
		if err := enc.Encode(resp); err != nil {
			return
		}
	}
}

// handle 按 §5.10 的前几级检查信封、身份与权限，再交给登记表里的 handler。
func (s *Server) handle(line []byte) protocol.Response {
	var req protocol.Request
	if err := json.Unmarshal(line, &req); err != nil {
		return protocol.ErrorResponse("", protocol.NewError(protocol.CodeBadRequest, "JSON 不合法"))
	}
	if req.V != protocol.Version {
		return protocol.ErrorResponse(req.ID, protocol.NewError(protocol.CodeUnsupportedVersion, ""))
	}
	info := protocol.LookupMethod(req.Method)
	if info == nil {
		return protocol.ErrorResponse(req.ID, protocol.NewError(protocol.CodeMethodNotFound, ""))
	}
	// 无效或已拒绝的 token 按匿名处理：公共方法照常可用，受限方法返回对应错误（P00 选择，见变更申请）。
	p, perr := s.authenticate(req.Token)
	if perr != nil {
		if info.Roles&protocol.RoleAnonymous != 0 {
			p = core.Principal{Role: protocol.RoleAnonymous}
		} else {
			return protocol.ErrorResponse(req.ID, perr)
		}
	}
	if info.Roles&p.Role == 0 {
		switch p.Role {
		case protocol.RoleAnonymous:
			return protocol.ErrorResponse(req.ID, protocol.NewError(protocol.CodeUnauthenticated, ""))
		case protocol.RolePending:
			return protocol.ErrorResponse(req.ID, protocol.NewError(protocol.CodeClientPendingApproval, ""))
		default:
			return protocol.ErrorResponse(req.ID, protocol.NewError(protocol.CodeForbidden, ""))
		}
	}
	params, rid, err := rpc.DecodeParams(info, req.Params)
	if err != nil {
		return protocol.ErrorResponse(req.ID, rpc.ToProtocolError(err))
	}
	env := &rpc.Env{Principal: p, Token: req.Token, Method: info, RequestID: rid}
	res, err := s.reg.Dispatch(context.Background(), env, params, req.Params)
	if err != nil {
		return protocol.ErrorResponse(req.ID, rpc.ToProtocolError(err))
	}
	resp, err := protocol.OKResponse(req.ID, res)
	if err != nil {
		return protocol.ErrorResponse(req.ID, protocol.NewError(protocol.CodeInternal, ""))
	}
	return resp
}

func (s *Server) authenticate(token string) (core.Principal, *protocol.Error) {
	if token == "" {
		return core.Principal{Role: protocol.RoleAnonymous}, nil
	}
	if core.SecretEqual(token, s.uiToken) {
		// 测试用 UI 身份：只校验 token。真实服务还要校验对端 bundle（§6.3，P02）。
		return core.Principal{Role: protocol.RoleUI}, nil
	}
	h := core.HashSecret(token)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.clients {
		if !core.SecretEqual(c.TokenHash, h) {
			continue
		}
		cp := *c
		switch c.State {
		case protocol.ClientPending:
			return core.Principal{Role: protocol.RolePending, Client: &cp}, nil
		case protocol.ClientApproved:
			if c.Kind == protocol.ClientAgent {
				return core.Principal{Role: protocol.RoleAgent, Client: &cp}, nil
			}
			return core.Principal{Role: protocol.RoleSource, Client: &cp}, nil
		case protocol.ClientRejected:
			return core.Principal{}, protocol.NewError(protocol.CodeClientRejected, "")
		}
	}
	return core.Principal{}, protocol.NewError(protocol.CodeUnauthenticated, "")
}

func (s *Server) register() {
	r := s.reg
	rpc.RegisterCall(r, protocol.MethodHello, s.hello)
	rpc.RegisterCall(r, protocol.MethodClientsRegister, s.clientsRegister)
	rpc.RegisterCall(r, protocol.MethodClientsApprove, s.clientsApprove)
	rpc.RegisterCall(r, protocol.MethodItemsPush, s.itemsPush)
	rpc.RegisterCall(r, protocol.MethodTasksClaim, s.tasksClaim)
	rpc.RegisterCall(r, protocol.MethodTasksSubmit, s.tasksSubmit)
	rpc.RegisterCall(r, protocol.MethodItemsAccept, s.itemsAccept, func(_ *rpc.Env, p *protocol.ItemActionParams) error {
		if p.ItemID == "" {
			return protocol.BadRequest("item_id", "")
		}
		return nil
	})
	rpc.RegisterCall(r, protocol.MethodItemsGet, s.itemsGet)
}

func stringValue(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func randomID(prefix string) string {
	b := make([]byte, 10)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func hashLease(l string) string { h := sha256.Sum256([]byte(l)); return hex.EncodeToString(h[:]) }

// bump 推进内存版 event_cursor（§6.7），调用方持有 s.mu。
func (s *Server) bump() int64 { s.cursor++; return s.cursor }

func (s *Server) hello(_ context.Context, _ *rpc.Env, _ *protocol.HelloParams) (*protocol.HelloResult, error) {
	return &protocol.HelloResult{ServerVersion: Version,
		Protocol:   protocol.ProtocolRange{Min: protocol.ProtocolMin, Max: protocol.ProtocolMax},
		Service:    protocol.HelloService{Accepting: true, Mode: protocol.ModeNormal},
		InstanceID: ptrString("inst_slice")}, nil
}

func (s *Server) clientsRegister(_ context.Context, env *rpc.Env, p *protocol.ClientsRegisterParams) (*protocol.ClientsRegisterResult, error) {
	if p.Name == "" || (p.Kind != protocol.ClientAgent && p.Kind != protocol.ClientSource) {
		return nil, protocol.BadRequest("name", "")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.clients {
		if c.Name != p.Name || (c.State != protocol.ClientPending && c.State != protocol.ClientApproved) {
			continue
		}
		if env.Token != "" && core.SecretEqual(c.TokenHash, core.HashSecret(env.Token)) {
			return &protocol.ClientsRegisterResult{CredentialGen: c.CredentialGen, ClientID: c.ID, State: c.State,
				MutationResult: protocol.MutationResult{Cursor: s.cursor}}, nil
		}
		return nil, protocol.NewError(protocol.CodeClientNameTaken, "").WithDetail(protocol.DetailHint, "请用户「重新发放凭据」")
	}
	tok, err := randomToken()
	if err != nil {
		return nil, err
	}
	display := stringValue(p.DisplayName)
	if display == "" {
		display = p.Name
	}
	c := &store.Client{ID: randomID("cli_"), Kind: p.Kind, Name: p.Name, DisplayName: display, Letter: stringValue(p.Letter),
		State: protocol.ClientPending, TokenHash: core.HashSecret(tok), CredentialGen: 1, CreatedAt: time.Now().UTC()}
	s.clients[c.ID] = c
	return &protocol.ClientsRegisterResult{CredentialGen: c.CredentialGen, ClientID: c.ID, State: c.State, Token: tok,
		MutationResult: protocol.MutationResult{Cursor: s.bump()}}, nil
}

func (s *Server) clientsApprove(_ context.Context, _ *rpc.Env, p *protocol.ClientIDParams) (*protocol.MutationResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.clients[p.ClientID]
	if !ok {
		return nil, protocol.NewError(protocol.CodeNotFound, "")
	}
	if c.State != protocol.ClientPending {
		return nil, protocol.NewError(protocol.CodeInvalidState, "").WithDetail(protocol.DetailState, string(c.State))
	}
	now := time.Now().UTC()
	c.State, c.ApprovedAt = protocol.ClientApproved, &now
	return &protocol.MutationResult{Cursor: s.bump()}, nil
}

func (s *Server) agentByName(name string) *store.Client {
	for _, c := range s.clients {
		if c.Name == name && c.Kind == protocol.ClientAgent && c.State == protocol.ClientApproved {
			return c
		}
	}
	return nil
}

func (s *Server) itemsPush(_ context.Context, env *rpc.Env, p *protocol.ItemsPushParams) (*protocol.ItemsPushResult, error) {
	if p.Ref == "" || p.Title == "" {
		return nil, protocol.BadRequest("ref", "")
	}
	sourceID := protocol.SourceIDCLIPrefix + env.Principal.ClientID()
	s.mu.Lock()
	defer s.mu.Unlock()
	key := sourceID + "\x00" + p.Ref
	if seq, ok := s.refIndex[key]; ok {
		return &protocol.ItemsPushResult{ItemID: protocol.FormatItemID(seq), Deduplicated: true,
			MutationResult: protocol.MutationResult{Cursor: s.bump()}}, nil
	}
	var assignee *string
	if p.Assign != nil {
		a := s.agentByName(*p.Assign)
		if a == nil {
			return nil, protocol.NewError(protocol.CodeNotEligible, "")
		}
		assignee = &a.ID
	}
	now := time.Now().UTC()
	s.nextSeq++
	label := stringValue(p.ChannelLabel)
	if label == "" {
		label = env.Principal.Client.DisplayName
	}
	it := &item{refKey: key, created: now, leases: map[string]*store.Lease{}, row: store.Item{
		Seq: s.nextSeq, Kind: protocol.KindTask, State: protocol.StatePending, Title: p.Title, Summary: stringValue(p.Summary),
		Origin: protocol.Origin{SourceID: &sourceID, SourceType: protocol.SourceTypeCLI, ChannelLabel: label,
			Ref: &protocol.OriginRef{Key: &p.Ref}, Trust: protocol.TrustThirdParty,
			ContentTrust: protocol.ContentTrustThirdParty, ReceivedAt: protocol.NewTime(now)},
		AssigneeClientID: assignee, Round: 1, CreatedAt: now, UpdatedAt: now, StateEnteredAt: now, GroupEnteredAt: now, Version: 1}}
	it.record("source:"+sourceID, protocol.TLItemCreated, "收到"+label+"消息", protocol.TimelineData{"reason": "cli_push"})
	it.record("system", protocol.TLItemQueued, "进入待领取", nil)
	s.items[it.row.Seq] = it
	s.refIndex[key] = it.row.Seq
	return &protocol.ItemsPushResult{ItemID: it.row.ID(), MutationResult: protocol.MutationResult{Cursor: s.bump()}}, nil
}

// eligible 是 §5.8 的极简版本（没有路由）：有指派看指派；否则第三方事项不可领（I-11）。
func eligible(it *item, agentID string) bool {
	if it.row.State != protocol.StatePending {
		return false
	}
	if it.row.AssigneeClientID != nil {
		return *it.row.AssigneeClientID == agentID
	}
	return it.row.Origin.Trust != protocol.TrustThirdParty
}

func (s *Server) tasksClaim(_ context.Context, env *rpc.Env, p *protocol.TasksClaimParams) (*protocol.TaskLeaseResult, error) {
	agent := env.Principal.ClientID()
	s.mu.Lock()
	defer s.mu.Unlock()
	var it *item
	switch {
	case p.Next != nil && *p.Next:
		for seq := int64(1); seq <= s.nextSeq; seq++ {
			if c := s.items[seq]; c != nil && eligible(c, agent) {
				it = c
				break
			}
		}
		if it == nil {
			return nil, protocol.NewError(protocol.CodeNoTaskAvailable, "")
		}
	default:
		seq, err := protocol.ParseItemID(stringValue(p.TaskID))
		if err != nil {
			return nil, protocol.BadRequest("task_id", "")
		}
		it = s.items[seq]
		if it == nil {
			return nil, protocol.NewError(protocol.CodeNotFound, "")
		}
		if p.Lease != nil && it.row.HolderClientID != nil && *it.row.HolderClientID == agent && it.row.LeaseHash != nil && core.SecretEqual(*it.row.LeaseHash, hashLease(*p.Lease)) {
			return &protocol.TaskLeaseResult{Task: s.taskView(it, agent), Lease: *p.Lease, MutationResult: protocol.MutationResult{Cursor: s.cursor}}, nil
		}
		if it.row.State != protocol.StatePending {
			if it.row.HolderClientID != nil {
				return nil, protocol.NewError(protocol.CodeTaskAlreadyClaimed, "")
			}
			return nil, protocol.NewError(protocol.CodeTaskNotClaimable, "")
		}
		if !eligible(it, agent) {
			return nil, protocol.NewError(protocol.CodeNotEligible, "")
		}
	}
	lease, err := randomToken()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	h := hashLease(lease)
	it.row.ClaimGen++
	it.row.State, it.row.HolderClientID, it.row.ExecutorClientID, it.row.LeaseHash = protocol.StateInProgress, &agent, &agent, &h
	it.row.Version++
	it.row.UpdatedAt, it.row.StateEnteredAt, it.row.GroupEnteredAt = now, now, now
	it.row.Resume = p.Resume
	it.record("agent:"+agent, protocol.TLTaskClaimed, env.Principal.Client.DisplayName+" 领取任务", nil)
	it.leases[h] = &store.Lease{ItemSeq: it.row.Seq, ClientID: agent, LeaseHash: h, ClaimGen: it.row.ClaimGen, IssuedAt: now}
	return &protocol.TaskLeaseResult{Task: s.taskView(it, agent), Lease: lease,
		MutationResult: protocol.MutationResult{Cursor: s.bump()}}, nil
}

func (s *Server) tasksSubmit(_ context.Context, env *rpc.Env, p *protocol.TasksSubmitParams) (*protocol.TaskResult, error) {
	if p.Lease == "" {
		return nil, protocol.BadRequest("lease", "缺少租约")
	}
	agent := env.Principal.ClientID()
	s.mu.Lock()
	defer s.mu.Unlock()
	seq, err := protocol.ParseItemID(p.TaskID)
	if err != nil {
		return nil, protocol.BadRequest("task_id", "")
	}
	it := s.items[seq]
	if it == nil {
		return nil, protocol.NewError(protocol.CodeNotFound, "")
	}
	h := hashLease(p.Lease)
	l, known := it.leases[h]
	if !known || l.ClientID != agent {
		return nil, protocol.NewError(protocol.CodeTaskNotHeld, "").WithDetail(protocol.DetailReason, string(protocol.LeaseUnknown))
	}
	if l.EndReason != nil {
		return nil, protocol.NewError(protocol.CodeTaskNotHeld, "").WithDetail(protocol.DetailReason, string(*l.EndReason))
	}
	if it.row.State != protocol.StateInProgress && it.row.State != protocol.StateWaitingInput {
		return nil, protocol.NewError(protocol.CodeInvalidState, "").WithDetail(protocol.DetailState, string(it.row.State))
	}
	if p.Summary == "" {
		return nil, protocol.BadRequest("summary", "")
	}
	now := time.Now().UTC()
	reason := protocol.LeaseSubmitted
	l.EndedAt, l.EndReason = &now, &reason
	it.row.LeaseHash = nil
	it.row.State = protocol.StateAwaitingReview
	it.row.Version++
	it.row.UpdatedAt, it.row.StateEnteredAt, it.row.GroupEnteredAt = now, now, now
	it.record("agent:"+agent, protocol.TLTaskSubmitted, env.Principal.Client.DisplayName+" 提交成果", nil)
	it.record("system", protocol.TLItemAwaitingReview, "等待用户验收", nil)
	it.sub = &store.Submission{ItemSeq: seq, Round: it.row.Round, Summary: p.Summary, SubmittedAt: now, SubmittedBy: agent}
	return &protocol.TaskResult{Task: s.taskView(it, agent), MutationResult: protocol.MutationResult{Cursor: s.bump()}}, nil
}

func (s *Server) itemsAccept(_ context.Context, _ *rpc.Env, p *protocol.ItemActionParams) (*protocol.UndoResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	seq, err := protocol.ParseItemID(p.ItemID)
	if err != nil {
		return nil, protocol.BadRequest("item_id", "")
	}
	it := s.items[seq]
	if it == nil {
		return nil, protocol.NewError(protocol.CodeNotFound, "")
	}
	if p.ExpectedVersion == nil {
		return nil, protocol.BadRequest("expected_version", "")
	}
	if *p.ExpectedVersion != it.row.Version {
		return nil, protocol.NewError(protocol.CodeVersionConflict, "")
	}
	if it.row.State != protocol.StateAwaitingReview && it.row.State != protocol.StateTodo {
		return nil, protocol.NewError(protocol.CodeInvalidState, "").WithDetail(protocol.DetailState, string(it.row.State))
	}
	now := time.Now().UTC()
	accepted := protocol.CloseAccepted
	it.row.State, it.row.HolderClientID, it.row.CloseReason, it.row.ClosedAt = protocol.StateDone, nil, &accepted, &now
	it.row.Version++
	it.row.UpdatedAt, it.row.StateEnteredAt, it.row.GroupEnteredAt = now, now, now
	it.record("user", protocol.TLItemAccepted, "你确认完成，事项已闭环", nil)
	cur := s.bump()
	return &protocol.UndoResult{UndoToken: fmt.Sprintf("undo_slice_%d", cur), MutationResult: protocol.MutationResult{Cursor: cur}}, nil
}

func (s *Server) itemsGet(_ context.Context, _ *rpc.Env, p *protocol.ItemsGetParams) (*protocol.ItemsGetResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	seq, err := protocol.ParseItemID(p.ItemID)
	if err != nil {
		return nil, protocol.BadRequest("item_id", "")
	}
	it := s.items[seq]
	if it == nil {
		return nil, protocol.NewError(protocol.CodeNotFound, "")
	}
	return &protocol.ItemsGetResult{Item: s.itemView(it)}, nil
}

func (s *Server) ref(id *string) *protocol.ClientRef {
	if id == nil {
		return nil
	}
	c := s.clients[*id]
	if c == nil {
		return &protocol.ClientRef{ID: *id, Removed: true}
	}
	return &protocol.ClientRef{ID: c.ID, Name: c.Name, DisplayName: c.DisplayName, Letter: c.Letter}
}

func ptrTime(t *time.Time) *protocol.Time {
	if t == nil {
		return nil
	}
	return protocol.TimePtr(*t)
}

func (s *Server) submissions(it *item) protocol.List[protocol.Submission] {
	if it.sub == nil {
		return nil
	}
	by := s.ref(&it.sub.SubmittedBy)
	return protocol.List[protocol.Submission]{{Round: it.sub.Round, Summary: it.sub.Summary,
		SubmittedAt: protocol.NewTime(it.sub.SubmittedAt), By: *by}}
}

func (s *Server) itemView(it *item) protocol.ItemView {
	r := it.row
	return protocol.ItemView{ID: r.ID(), Kind: r.Kind, State: r.State, Group: protocol.GroupOf(r.State), Title: r.Title,
		Summary: r.Summary, Origin: r.Origin, Assignee: s.ref(r.AssigneeClientID), Holder: s.ref(r.HolderClientID),
		Executor: s.ref(r.ExecutorClientID), Round: r.Round, ProgressRev: r.ProgressRev, Submissions: s.submissions(it),
		CloseReason: r.CloseReason, CreatedAt: protocol.NewTime(r.CreatedAt), UpdatedAt: protocol.NewTime(r.UpdatedAt),
		StateEnteredAt: protocol.NewTime(r.StateEnteredAt), GroupEnteredAt: protocol.NewTime(r.GroupEnteredAt),
		Timeline: protocol.Ptr(append(protocol.List[protocol.TimelineEvent]{}, it.timeline...)), Resume: r.Resume, ClosedAt: ptrTime(r.ClosedAt), Version: r.Version}
}

func (s *Server) taskView(it *item, agentID string) protocol.TaskView {
	r := it.row
	var assignee *string
	if r.AssigneeClientID != nil {
		if c := s.clients[*r.AssigneeClientID]; c != nil {
			assignee = &c.Name
		}
	}
	var ref *protocol.Object
	if r.Origin.Ref != nil {
		ref = &protocol.Object{}
		if key := r.Origin.Ref.Key; key != nil {
			(*ref)["key"] = *key
		}
	}
	return protocol.TaskView{ID: r.ID(), State: r.State, Round: r.Round, Title: r.Title, Summary: r.Summary,
		UntrustedFields: protocol.List[protocol.UntrustedField]{protocol.UntrustedTitle, protocol.UntrustedSummary},
		Origin: protocol.TaskOrigin{SourceType: string(r.Origin.SourceType), ChannelLabel: r.Origin.ChannelLabel,
			SenderLabel: r.Origin.SenderLabel, URL: r.Origin.URL, Ref: ref, Trust: r.Origin.Trust},
		Assignee: assignee, HeldByMe: r.HolderClientID != nil && *r.HolderClientID == agentID,
		CreatedAt: protocol.NewTime(r.CreatedAt)}
}

func ptrString(v string) *string { return &v }
