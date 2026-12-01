package core

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/oklog/ulid/v2"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// 客户端注册与审批（SPEC §4.1.8、§6.3、§9.6 CLIENT_APPROVAL、§5.3 T21–T23、§16 F20）。由 P12 实现。

func init() { newClients = func(c *Core) Clients { return newClientsImpl(c) } }

// 注册相关的常量（SPEC §4.1.8、§6.3、§17.8）。
const (
	// MaxPendingClients 是同时处于 pending 的注册上限，超出返回 RATE_LIMITED（§6.3、§17.8）。
	MaxPendingClients = 10
	// ReissueCodeTTL 是「重新发放凭据」一次性码的有效期（§6.3）。
	ReissueCodeTTL = 10 * time.Minute
	// ReissueCodeMaxFails 是同一个重新发放码允许的错误尝试次数，达到后该码作废，需要用户重新发放。
	// Implementation-defined：与配对码的 5 次上限一致（§17.8、§9.4.2）。计数只在内存里、按码的哈希区分：
	// 生成新码时自然重新计数；服务重启后清零（该码仍在 10 分钟有效期内时会重新获得 5 次机会）。
	ReissueCodeMaxFails = 5
	// MaxWaitApprovalS 是 clients.wait_approval 的 timeout_s 上限（§6.3）。
	MaxWaitApprovalS = 300
	// TokenBytes 是客户端 token 的随机字节数（§17.2：CSPRNG）。
	TokenBytes = 32

	clientsMaxDisplayName = 32 // §4.1.8 display_name 1–32 字符
	clientsMaxLetter      = 2  // §4.1.8 letter 1–2 字符
	clientsMaxVersion     = 64 // Implementation-defined：client_version 规范化后截断到 64 个码点
	clientsMaxIDLen       = 64
)

// ClientNamePattern 是客户端名字的格式（SPEC §4.1.8）。
var ClientNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// ReservedClientNames 是保留名（SPEC §4.1.8），注册时返回 BAD_REQUEST(field=name)。
var ReservedClientNames = []string{"manual", "feishu", "agent", "user", "system"}

// 时间线与活动记录文案（SPEC §5.3 T22、§9.6、§15）。
const (
	clientsTextApproved = "已同意接入"
	clientsTextRejected = "已拒绝接入"
)

// RegisterPeeker 是 Clients 实现可选提供的只读分支（AM-002 P00-05：token 匹配的重复注册属于只读分支）：
// 名字已存在（pending 或 approved）且请求的 token 与之匹配时，不开写事务直接返回当前状态，cursor 取读事务的当前值。
// ok=false 表示需要走 Register（写事务）。rpc 的 clients.register handler 先调用它。
type RegisterPeeker interface {
	PeekRegister(ctx context.Context, tx store.ReadTx, presentedToken string, in *protocol.ClientsRegisterParams) (res *protocol.ClientsRegisterResult, ok bool, err error)
}

// clientsRegisterInput 是规范化后的注册参数。
type clientsRegisterInput struct {
	kind          protocol.ClientKind
	name          string
	displayName   string
	letter        string
	clientVersion string
	reissueCode   string
	hasCode       bool
}

// ValidateClientsRegister 是 clients.register 的字段级校验（SPEC §4.1.8、§6.3、§5.10 第 5 级）：kind 取 agent 或 source；
// name 符合 ClientNamePattern 且不是保留名；display_name（规范化后）1–32 字符；letter 1–2 字符；reissue_code 为 6 位数字。
// 与已批准客户端的 display_name 重复属于业务检查，在 Register 里进行。
func ValidateClientsRegister(in *protocol.ClientsRegisterParams) error {
	_, err := clientsNormalizeRegister(in)
	return err
}

func clientsNormalizeRegister(in *protocol.ClientsRegisterParams) (clientsRegisterInput, error) {
	var r clientsRegisterInput
	if in == nil {
		return r, protocol.BadRequest("name", "缺少参数")
	}
	switch in.Kind {
	case protocol.ClientAgent, protocol.ClientSource:
	default:
		return r, protocol.BadRequest("kind", "kind 应为 agent 或 source")
	}
	if !ClientNamePattern.MatchString(in.Name) {
		return r, protocol.BadRequest("name", "名字只能包含小写字母、数字和连字符，以字母或数字开头，最长 32 个字符")
	}
	for _, n := range ReservedClientNames {
		if in.Name == n {
			return r, protocol.BadRequest("name", "这是保留名，请换一个名字")
		}
	}
	r.kind, r.name = in.Kind, in.Name
	r.displayName = in.Name
	if in.DisplayName != nil {
		d, err := checkText("display_name", *in.DisplayName, 1, clientsMaxDisplayName, false)
		if err != nil {
			return r, err
		}
		r.displayName = d
	}
	if in.Letter != nil {
		l, err := checkText("letter", *in.Letter, 1, clientsMaxLetter, false)
		if err != nil {
			return r, err
		}
		r.letter = l
	} else {
		r.letter = clientsDefaultLetter(r.displayName)
	}
	if in.ClientVersion != nil {
		r.clientVersion = NormalizeTruncate(*in.ClientVersion, clientsMaxVersion, true)
	}
	if in.ReissueCode != nil {
		c := *in.ReissueCode
		if len(c) != 6 || strings.Trim(c, "0123456789") != "" {
			return r, protocol.BadRequest("reissue_code", "重新发放凭据的码应为 6 位数字")
		}
		r.reissueCode, r.hasCode = c, true
	}
	return r, nil
}

// clientsDefaultLetter 取显示名的第一个字符（字母转大写）作为头像字母（§4.1.8 letter 缺省）。
func clientsDefaultLetter(display string) string {
	for _, r := range display {
		return string(unicode.ToUpper(r))
	}
	return "?"
}

// ValidateWaitApproval 是 clients.wait_approval 的字段级校验（SPEC §6.3）：0 ≤ timeout_s ≤ 300。
func ValidateWaitApproval(in *protocol.ClientsWaitApprovalParams) error {
	if in == nil || in.TimeoutS < 0 || in.TimeoutS > MaxWaitApprovalS {
		return protocol.BadRequest("timeout_s", "timeout_s 应在 0–300 之间")
	}
	return nil
}

// ValidateClientID 是 clients.approve/reject/remove/reissue 的字段级校验（SPEC §6.5.4）：client_id 非空。
func ValidateClientID(in *protocol.ClientIDParams) error {
	if in == nil || in.ClientID == "" || len(in.ClientID) > clientsMaxIDLen {
		return protocol.BadRequest("client_id", "缺少 client_id")
	}
	return nil
}

// ---- 实现 ----

type clientsImpl struct {
	c *Core

	mu      sync.Mutex
	waiters map[string]map[*clientsApprovalWaiter]struct{} // client_id → 等待者
	fails   map[string]clientsCodeFails                    // client_id → 当前重新发放码的错误次数
}

type clientsApprovalWaiter struct{ ch chan struct{} }

type clientsCodeFails struct {
	hash string
	n    int
}

func newClientsImpl(c *Core) *clientsImpl {
	return &clientsImpl{c: c, waiters: map[string]map[*clientsApprovalWaiter]struct{}{}, fails: map[string]clientsCodeFails{}}
}

func (k *clientsImpl) now() time.Time { return k.c.Clock.Now() }

func (k *clientsImpl) ttl() time.Duration {
	h := k.c.Config.ClientsPendingTTLHours
	if h <= 0 {
		h = config.Defaults().ClientsPendingTTLHours
	}
	return time.Duration(h) * time.Hour
}

// overdue 报告 pending 记录是否已超过 clients.pending_ttl_hours（§6.3）。
func (k *clientsImpl) overdue(c *store.Client, now time.Time) bool {
	return c.State == protocol.ClientPending && !now.Before(c.CreatedAt.Add(k.ttl()))
}

func clientsIsLive(c *store.Client) bool {
	return c != nil && (c.State == protocol.ClientPending || c.State == protocol.ClientApproved)
}

func clientsTokenMatches(c *store.Client, token string) bool {
	return token != "" && c.TokenHash != "" && SecretEqual(c.TokenHash, HashSecret(token))
}

func clientsByName(tx store.ReadTx, name string) (*store.Client, error) {
	c, err := tx.ClientByName(name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	// ClientByName orders historical ties by random ULID. A rejected name
	// stays reserved until its own record is explicitly removed, even if an
	// older removed record sorts first in the same millisecond.
	if err == nil && (c.State == protocol.ClientRemoved || c.State == protocol.ClientExpired) {
		rejected, err := tx.ListClients(store.ClientQuery{States: []protocol.ClientState{protocol.ClientRejected}})
		if err != nil {
			return nil, err
		}
		for _, r := range rejected {
			if r.Name == name {
				return r, nil
			}
		}
	}
	return c, err
}

func clientsByID(tx store.ReadTx, id string) (*store.Client, error) {
	c, err := tx.Client(id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errNotFound()
	}
	return c, err
}

func clientsErrNameTaken(reason string) *protocol.Error {
	e := protocol.NewError(protocol.CodeClientNameTaken, "名字已被占用").
		WithDetail(protocol.DetailHint, "请用户在回环设置里对该客户端点「重新发放凭据」，再用 register --code 恢复")
	if reason != "" {
		e = e.WithDetail(protocol.DetailReason, reason)
	}
	return e
}

func clientsErrState(s protocol.ClientState) *protocol.Error {
	return protocol.NewError(protocol.CodeInvalidState, "").WithDetail(protocol.DetailState, string(s))
}

func clientsAdmin(p Principal) error {
	if p.Role == protocol.RoleUI || p.Role == SystemPrincipal.Role {
		return nil
	}
	return errForbidden()
}

func clientsKindLabel(k protocol.ClientKind) string {
	if k == protocol.ClientSource {
		return "命令行来源"
	}
	return "智能体"
}

// PeekRegister 实现 RegisterPeeker（SPEC §6.3 第 3 种情况，AM-002 P00-05、P00-22）：名字已存在（pending 或 approved）、
// kind 相同、请求的 token 匹配、且没有带 reissue_code 时，返回当前状态与 credential_gen，不返回 token。
// 已超过 TTL 的 pending 不走只读分支（由 Register 先改为 expired）。
func (k *clientsImpl) PeekRegister(_ context.Context, tx store.ReadTx, presentedToken string, in *protocol.ClientsRegisterParams) (*protocol.ClientsRegisterResult, bool, error) {
	if presentedToken == "" || in == nil || in.ReissueCode != nil {
		return nil, false, nil
	}
	rec, err := clientsByName(tx, in.Name)
	if err != nil || !clientsIsLive(rec) || rec.Kind != in.Kind || !clientsTokenMatches(rec, presentedToken) || k.overdue(rec, k.now()) {
		return nil, false, err
	}
	return &protocol.ClientsRegisterResult{CredentialGen: rec.CredentialGen, ClientID: rec.ID, State: rec.State,
		MutationResult: protocol.MutationResult{Cursor: tx.Cursor()}}, true, nil
}

// Register 实现 clients.register（SPEC §6.3 的五种情况，AM-002 P00-09、P00-22，AM-006 P02-3）：
//  1. 带 reissue_code，且该码对这个名字有效、未过期、未用过：作废旧 token，credential_gen+1，返回新 token，状态不变；
//  2. 名字已存在（pending 或 approved）且 presentedToken 匹配：返回当前状态（不返回 token）；
//  3. 名字已存在，没带 token 或 token 不匹配（包括无效、已作废的 token）：CLIENT_NAME_TAKEN，details.hint 提示重新发放凭据；
//  4. 名字最近一条记录为 rejected：CLIENT_REJECTED；
//  5. 名字是新的（或原记录为 removed、expired）：新建 pending 记录并返回 token，产生 CLIENT_APPROVAL 提醒（T21）。
//
// 新建前先把超过 TTL 的 pending 改为 expired；同时 pending 已有 10 个时返回 RATE_LIMITED；
// display_name 与已批准客户端重复（不区分大小写）时返回 BAD_REQUEST(field=display_name)。
// 所有成功结果都带 credential_gen。数据库只存 token 的哈希。不走幂等缓存（§5.6）。
func (k *clientsImpl) Register(ctx context.Context, tx store.WriteTx, presentedToken string, in *protocol.ClientsRegisterParams) (*protocol.ClientsRegisterResult, error) {
	r, err := clientsNormalizeRegister(in)
	if err != nil {
		return nil, err
	}
	now := k.now()
	if err := k.ExpirePending(ctx, tx, now); err != nil {
		return nil, err
	}
	rec, err := clientsByName(tx, r.name)
	if err != nil {
		return nil, err
	}
	if clientsIsLive(rec) {
		if r.hasCode && rec.Kind == r.kind && k.codeValid(rec, r.reissueCode, now) {
			return k.reissueToken(tx, rec, r, now)
		}
		if rec.Kind == r.kind && clientsTokenMatches(rec, presentedToken) {
			return &protocol.ClientsRegisterResult{CredentialGen: rec.CredentialGen, ClientID: rec.ID, State: rec.State}, nil
		}
		reason := ""
		if r.hasCode {
			reason = "reissue_code_invalid"
		}
		return nil, clientsErrNameTaken(reason)
	}
	if rec != nil && rec.State == protocol.ClientRejected {
		return nil, protocol.NewError(protocol.CodeClientRejected, "用户已拒绝这个名字接入")
	}
	pending, err := tx.ListClients(store.ClientQuery{States: []protocol.ClientState{protocol.ClientPending}})
	if err != nil {
		return nil, err
	}
	if len(pending) >= MaxPendingClients {
		return nil, k.tooManyPending(pending, now)
	}
	approved, err := tx.ListClients(store.ClientQuery{States: []protocol.ClientState{protocol.ClientApproved}})
	if err != nil {
		return nil, err
	}
	if err := clientsCheckDisplayName(approved, r.displayName); err != nil {
		return nil, err
	}
	token, err := k.c.RandomToken(TokenBytes)
	if err != nil {
		return nil, err
	}
	id, err := ulid.New(ulid.Timestamp(now), k.c.Rand)
	if err != nil {
		return nil, err
	}
	cl := &store.Client{ID: "cli_" + id.String(), Kind: r.kind, Name: r.name, DisplayName: r.displayName, Letter: r.letter,
		State: protocol.ClientPending, TokenHash: HashSecret(token), CredentialGen: 1, CreatedAt: now,
		ClientVersion: r.clientVersion}
	if err := tx.InsertClient(cl); err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			return nil, clientsErrNameTaken("")
		}
		return nil, err
	}
	if _, err := k.c.Transitions.RaiseAlert(ctx, tx, AlertSpec{Code: protocol.AlertClientApproval, SubjectID: cl.ID,
		Title: cl.DisplayName + " 请求接入", Message: k.approvalMeta(cl, append(approved, pending...))}); err != nil {
		return nil, err
	}
	if err := tx.AppendEventLog(now, fmt.Sprintf("%s 请求接入（%s）", cl.Name, clientsKindLabel(cl.Kind))); err != nil {
		return nil, err
	}
	return &protocol.ClientsRegisterResult{CredentialGen: cl.CredentialGen, ClientID: cl.ID, State: cl.State, Token: token}, nil
}

func clientsCheckDisplayName(approved []*store.Client, displayName string) error {
	for _, a := range approved {
		if strings.EqualFold(a.DisplayName, displayName) {
			return protocol.BadRequest("display_name", "显示名与已接入的「"+a.DisplayName+"」重复")
		}
	}
	return nil
}

// tooManyPending 构造 RATE_LIMITED：retry_after_ms 取最早一个 pending 到期的剩余时间（至少 1 秒）。
func (k *clientsImpl) tooManyPending(pending []*store.Client, now time.Time) *protocol.Error {
	wait := k.ttl()
	for _, p := range pending {
		if d := p.CreatedAt.Add(k.ttl()).Sub(now); d < wait {
			wait = d
		}
	}
	if wait < time.Second {
		wait = time.Second
	}
	return protocol.NewError(protocol.CodeRateLimited, "等待同意的接入请求过多").
		WithDetail(protocol.DetailRetryAfterMS, wait.Milliseconds())
}

// approvalMeta 是 CLIENT_APPROVAL 提醒的 meta（§9.6）：「智能体」或「命令行来源」· name · 首次出现时间；
// display_name 与其他客户端相似时加「名字与已接入的 X 相似」；先比已批准的，再比同样在等待同意的
// （后者文案为「名字与等待接入的 X 相似」，防止两个相近的名字同时等待、被先后同意）。others 按此顺序传入。
func (k *clientsImpl) approvalMeta(cl *store.Client, others []*store.Client) string {
	loc := k.c.Clock.Location()
	if loc == nil {
		loc = time.UTC
	}
	parts := []string{clientsKindLabel(cl.Kind), cl.Name, "首次出现 " + cl.CreatedAt.In(loc).Format("2006-01-02 15:04")}
	if x := SimilarClient(cl, others); x != nil {
		which := "已接入"
		if x.State == protocol.ClientPending {
			which = "等待接入"
		}
		parts = append(parts, "名字与"+which+"的 "+x.DisplayName+" 相似")
	}
	return strings.Join(parts, " · ")
}

// SimilarClient 返回 others 中第一个与 cl 显示名或名字相似的客户端（SPEC §9.6、§17.3），没有时返回 nil。
// 相似的判定（Implementation-defined）：两边都转小写并只保留字母和数字后，相等，或编辑距离不超过 1（较短一方至少
// 3 个字符）/ 不超过 2（较短一方至少 8 个字符）。
func SimilarClient(cl *store.Client, others []*store.Client) *store.Client {
	for _, o := range others {
		if o.ID == cl.ID {
			continue
		}
		for _, a := range []string{cl.DisplayName, cl.Name} {
			for _, b := range []string{o.DisplayName, o.Name} {
				if clientsSimilarNames(a, b) {
					return o
				}
			}
		}
	}
	return nil
}

func clientsFoldName(s string) []rune {
	var out []rune
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, r)
		}
	}
	return out
}

func clientsSimilarNames(a, b string) bool {
	fa, fb := clientsFoldName(a), clientsFoldName(b)
	if len(fa) == 0 || len(fb) == 0 {
		return false
	}
	short := min(len(fa), len(fb))
	limit := 0
	switch {
	case short >= 8:
		limit = 2
	case short >= 3:
		limit = 1
	}
	if clientsAbs(len(fa)-len(fb)) > limit {
		return false
	}
	return clientsEditDistance(fa, fb) <= limit
}

func clientsAbs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// clientsEditDistance 是 Levenshtein 距离。
func clientsEditDistance(a, b []rune) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// codeValid 判断 code 是否是 rec 当前有效的重新发放码（§6.3：10 分钟有效、只能用一次），常量时间比较（CR-1）。
// 错误尝试达到 ReissueCodeMaxFails 次后，该码作废。
func (k *clientsImpl) codeValid(rec *store.Client, code string, now time.Time) bool {
	if rec.ReissueCodeHash == nil || rec.ReissueExpiresAt == nil || !now.Before(*rec.ReissueExpiresAt) {
		return false
	}
	hash := *rec.ReissueCodeHash
	k.mu.Lock()
	defer k.mu.Unlock()
	f := k.fails[rec.ID]
	if f.hash != hash {
		f = clientsCodeFails{hash: hash}
	}
	if f.n >= ReissueCodeMaxFails {
		return false
	}
	if SecretEqual(HashSecret(code), hash) {
		delete(k.fails, rec.ID)
		return true
	}
	f.n++
	k.fails[rec.ID] = f
	return false
}

// reissueToken 是注册的第 1 种情况：作废旧 token，签发新 token，credential_gen+1，一次性码用掉，状态不变。
func (k *clientsImpl) reissueToken(tx store.WriteTx, rec *store.Client, r clientsRegisterInput, now time.Time) (*protocol.ClientsRegisterResult, error) {
	token, err := k.c.RandomToken(TokenBytes)
	if err != nil {
		return nil, err
	}
	rec.TokenHash = HashSecret(token)
	rec.CredentialGen++
	rec.ReissueCodeHash, rec.ReissueExpiresAt = nil, nil
	if r.clientVersion != "" {
		rec.ClientVersion = r.clientVersion
	}
	if err := tx.UpdateClient(rec); err != nil {
		return nil, err
	}
	if err := tx.AppendEventLog(now, rec.Name+" 已用一次性码取回凭据"); err != nil {
		return nil, err
	}
	return &protocol.ClientsRegisterResult{CredentialGen: rec.CredentialGen, ClientID: rec.ID, State: rec.State, Token: token}, nil
}

// WaitApproval 实现 clients.wait_approval（SPEC §6.3）：调用方客户端的状态不是 pending 时立即返回；否则阻塞到状态变化
// （由 OnCommit 唤醒）或 timeout_s 到期，返回当时的状态。登记等待先于读取状态，不会漏掉唤醒。
func (k *clientsImpl) WaitApproval(ctx context.Context, p Principal, in *protocol.ClientsWaitApprovalParams) (*protocol.ClientsWaitApprovalResult, error) {
	if err := ValidateWaitApproval(in); err != nil {
		return nil, err
	}
	if p.Client == nil {
		return nil, errForbidden()
	}
	id := p.Client.ID
	w := &clientsApprovalWaiter{ch: make(chan struct{}, 1)}
	k.mu.Lock()
	if k.waiters[id] == nil {
		k.waiters[id] = map[*clientsApprovalWaiter]struct{}{}
	}
	k.waiters[id][w] = struct{}{}
	k.mu.Unlock()
	defer func() {
		k.mu.Lock()
		delete(k.waiters[id], w)
		if len(k.waiters[id]) == 0 {
			delete(k.waiters, id)
		}
		k.mu.Unlock()
	}()
	timer := time.NewTimer(time.Duration(in.TimeoutS) * time.Second)
	defer timer.Stop()
	timedOut := in.TimeoutS == 0
	for {
		state, err := k.readState(ctx, p.Client)
		if err != nil {
			return nil, err
		}
		if timedOut || state != protocol.ClientPending {
			return &protocol.ClientsWaitApprovalResult{State: state}, nil
		}
		select {
		case <-w.ch:
		case <-timer.C:
			timedOut = true
		case <-ctx.Done():
			// 连接关闭或服务停止：如实返回当前状态，不当作内部错误。
			return &protocol.ClientsWaitApprovalResult{State: state}, nil
		}
	}
}

func (k *clientsImpl) readState(ctx context.Context, principal *store.Client) (protocol.ClientState, error) {
	var state protocol.ClientState
	err := k.c.Store.Read(ctx, func(tx store.ReadTx) error {
		c, err := tx.Client(principal.ID)
		if errors.Is(err, store.ErrNotFound) {
			state = protocol.ClientRemoved
			return nil
		}
		if err != nil {
			return err
		}
		if c.CredentialGen != principal.CredentialGen {
			return protocol.NewError(protocol.CodeUnauthenticated, "")
		}
		state = c.State
		return nil
	})
	return state, err
}

// OnCommit 唤醒状态可能已变化的 WaitApproval 等待者（SPEC §6.3、§18.4 同一模式）。不阻塞。
func (k *clientsImpl) OnCommit(c store.Commit) {
	if len(c.Changes.Clients) == 0 && len(c.Changes.RemovedClients) == 0 {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, ids := range []map[string]bool{c.Changes.Clients, c.Changes.RemovedClients} {
		for id := range ids {
			for w := range k.waiters[id] {
				select {
				case w.ch <- struct{}{}:
				default:
				}
			}
		}
	}
}

// Approve 实现 clients.approve（SPEC §6.5.4、§9.6、T22）：pending → approved；命令行来源同时建立 src_cli_<client_id>
// （§4.1.9、§9.3）；CLIENT_APPROVAL 提醒以「已同意接入」解决。其他状态返回 INVALID_STATE。
func (k *clientsImpl) Approve(ctx context.Context, tx store.WriteTx, p Principal, clientID string) error {
	if err := clientsAdmin(p); err != nil {
		return err
	}
	cl, err := clientsByID(tx, clientID)
	if err != nil {
		return err
	}
	now := k.now()
	if k.overdue(cl, now) {
		// 已超过 TTL、只是计时器还没把它改为 expired（§6.3）：不再接受同意。
		return clientsErrState(protocol.ClientExpired)
	}
	if cl.State != protocol.ClientPending {
		return clientsErrState(cl.State)
	}
	approved, err := tx.ListClients(store.ClientQuery{States: []protocol.ClientState{protocol.ClientApproved}})
	if err != nil {
		return err
	}
	if err := clientsCheckDisplayName(approved, cl.DisplayName); err != nil {
		return err
	}
	cl.State, cl.ApprovedAt = protocol.ClientApproved, &now
	if err := tx.UpdateClient(cl); err != nil {
		return err
	}
	if cl.Kind == protocol.ClientSource {
		srcID := protocol.SourceIDCLIPrefix + cl.ID
		if _, err := tx.Source(srcID); errors.Is(err, store.ErrNotFound) {
			if err := tx.UpsertSource(&store.Source{ID: srcID, Type: protocol.SourceTypeCLI, DisplayName: cl.DisplayName,
				Letter: cl.Letter, Status: protocol.SourceOK, StatusSince: now, Config: protocol.Object{}}); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	if err := k.c.Transitions.ResolveAlert(ctx, tx, protocol.AlertClientApproval, cl.ID, clientsTextApproved); err != nil {
		return err
	}
	return tx.AppendEventLog(now, fmt.Sprintf("已同意 %s 接入（%s）", cl.Name, clientsKindLabel(cl.Kind)))
}

// Reject 实现 clients.reject（SPEC §6.5.4、§5.3 T22/T23、§17.2）：pending 或 approved → rejected，token 立即作废；
// 用于 approved 的客户端时，效果等同移除记录（T23；命令行来源的来源标为 removed），并保留名字的拒绝状态。
// CLIENT_APPROVAL 提醒以「已拒绝接入」解决。其他状态返回 INVALID_STATE。
func (k *clientsImpl) Reject(ctx context.Context, tx store.WriteTx, p Principal, clientID string) error {
	if err := clientsAdmin(p); err != nil {
		return err
	}
	cl, err := clientsByID(tx, clientID)
	if err != nil {
		return err
	}
	if !clientsIsLive(cl) {
		return clientsErrState(cl.State)
	}
	now := k.now()
	if k.overdue(cl, now) {
		return clientsErrState(protocol.ClientExpired)
	}
	wasApproved := cl.State == protocol.ClientApproved
	if wasApproved {
		if err := k.detach(ctx, tx, cl, now); err != nil {
			return err
		}
	}
	cl.State = protocol.ClientRejected
	cl.ReissueCodeHash, cl.ReissueExpiresAt = nil, nil
	if err := tx.UpdateClient(cl); err != nil {
		return err
	}
	if err := k.c.Transitions.ResolveAlert(ctx, tx, protocol.AlertClientApproval, cl.ID, clientsTextRejected); err != nil {
		return err
	}
	return tx.AppendEventLog(now, fmt.Sprintf("已拒绝 %s 接入（%s）", cl.Name, clientsKindLabel(cl.Kind)))
}

// Remove 实现 clients.remove（SPEC §6.5.4、§5.3 T23、§4.1.9、§9.3、§16 F20）：记录改为 removed，名字释放，token 立即作废。
// 已批准的智能体按 T23 处理它持有或被指派的事项并删除含它的路由；已批准的命令行来源，来源状态改为 removed、
// 路由删除、来源提醒解决，历史事项不变。pending 的 CLIENT_APPROVAL 提醒随之解决。rejected、expired 的记录也可移除
// （名字随之可以重新注册）；已是 removed 时返回 INVALID_STATE。
func (k *clientsImpl) Remove(ctx context.Context, tx store.WriteTx, p Principal, clientID string) error {
	if err := clientsAdmin(p); err != nil {
		return err
	}
	cl, err := clientsByID(tx, clientID)
	if err != nil {
		return err
	}
	if cl.State == protocol.ClientRemoved {
		return clientsErrState(cl.State)
	}
	now := k.now()
	prev := cl.State
	if prev == protocol.ClientApproved {
		if err := k.detach(ctx, tx, cl, now); err != nil {
			return err
		}
	}
	cl.State = protocol.ClientRemoved
	cl.ReissueCodeHash, cl.ReissueExpiresAt = nil, nil
	if err := tx.UpdateClient(cl); err != nil {
		return err
	}
	if prev == protocol.ClientPending {
		if err := k.c.Transitions.ResolveAlert(ctx, tx, protocol.AlertClientApproval, cl.ID, "接入记录已移除"); err != nil {
			return err
		}
	}
	return tx.AppendEventLog(now, fmt.Sprintf("已移除 %s 的记录（%s）", cl.Name, clientsKindLabel(cl.Kind)))
}

// detach 是已批准客户端离开时对事项、路由与来源的处理（T23、§4.1.9、§9.3）。
func (k *clientsImpl) detach(ctx context.Context, tx store.WriteTx, cl *store.Client, now time.Time) error {
	if cl.Kind == protocol.ClientAgent {
		if err := k.c.Transitions.RemoveHolder(ctx, tx, cl.ID); err != nil {
			return err
		}
		return tx.RemoveRoutesOf("", cl.ID)
	}
	srcID := protocol.SourceIDCLIPrefix + cl.ID
	if err := tx.RemoveRoutesOf(srcID, ""); err != nil {
		return err
	}
	src, err := tx.Source(srcID)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return err
	case src.Status != protocol.SourceRemoved:
		src.Status, src.StatusMessage, src.StatusSince = protocol.SourceRemoved, "", now
		if err := tx.UpsertSource(src); err != nil {
			return err
		}
	}
	// §9.6：来源变为 removed 时，SOURCE_AUTH、SOURCE_ERROR 提醒自动解决。
	for _, code := range []protocol.AlertCode{protocol.AlertSourceAuth, protocol.AlertSourceError} {
		if err := k.c.Transitions.ResolveAlert(ctx, tx, code, srcID, ""); err != nil {
			return err
		}
	}
	return nil
}

// Reissue 实现 clients.reissue（SPEC §6.3、§6.5.4）：为 pending 或 approved 的客户端生成 6 位一次性码，10 分钟有效，
// 只存哈希；新码作废旧码。旧 token 在码被使用（Register 第 1 种情况）之前仍然有效。其他状态返回 INVALID_STATE。
func (k *clientsImpl) Reissue(_ context.Context, tx store.WriteTx, p Principal, clientID string) (*protocol.CodeResult, error) {
	if p.Role != protocol.RoleUI {
		return nil, errForbidden()
	}
	cl, err := clientsByID(tx, clientID)
	if err != nil {
		return nil, err
	}
	if !clientsIsLive(cl) {
		return nil, clientsErrState(cl.State)
	}
	now := k.now()
	if k.overdue(cl, now) {
		return nil, clientsErrState(protocol.ClientExpired)
	}
	code, err := clientsSixDigitCode(k.c.Rand, cl.ReissueCodeHash)
	if err != nil {
		return nil, err
	}
	exp := now.Add(ReissueCodeTTL)
	hash := HashSecret(code)
	cl.ReissueCodeHash, cl.ReissueExpiresAt = &hash, &exp
	if err := tx.UpdateClient(cl); err != nil {
		return nil, err
	}
	if err := tx.AppendEventLog(now, "已为 "+cl.Name+" 生成重新发放凭据的码"); err != nil {
		return nil, err
	}
	return &protocol.CodeResult{Code: code, ExpiresAt: protocol.NewTime(exp)}, nil
}

// clientsSixDigitCode 返回均匀分布的 6 位十进制码（CSPRNG，拒绝采样避免取模偏差，§17.2）。
func clientsSixDigitCode(r io.Reader, previousHash *string) (string, error) {
	const limit = 4294000000 // 10^6 的整数倍，且不超过 2^32
	var b [4]byte
	for i := 0; i < 64; i++ {
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return "", err
		}
		if v := binary.BigEndian.Uint32(b[:]); v < limit {
			code := fmt.Sprintf("%06d", v%1000000)
			if previousHash == nil || !SecretEqual(HashSecret(code), *previousHash) {
				return code, nil
			}
		}
	}
	return "", errors.New("core: 随机数源异常")
}

// ExpirePending 把超过 clients.pending_ttl_hours 的 pending 记录改为 expired（名字释放、token 作废），
// 并解决对应的 CLIENT_APPROVAL 提醒（SPEC §6.3、§9.6、T22）。由计时器（P10）、启动时，以及 Register 在新建前调用。
func (k *clientsImpl) ExpirePending(ctx context.Context, tx store.WriteTx, now time.Time) error {
	pending, err := tx.ListClients(store.ClientQuery{States: []protocol.ClientState{protocol.ClientPending}})
	if err != nil {
		return err
	}
	for _, cl := range pending {
		if !k.overdue(cl, now) {
			continue
		}
		cl.State = protocol.ClientExpired
		cl.ReissueCodeHash, cl.ReissueExpiresAt = nil, nil
		if err := tx.UpdateClient(cl); err != nil {
			return err
		}
		if err := k.c.Transitions.ResolveAlert(ctx, tx, protocol.AlertClientApproval, cl.ID, "接入请求已过期"); err != nil {
			return err
		}
		if err := tx.AppendEventLog(now, cl.Name+" 的接入请求已过期"); err != nil {
			return err
		}
	}
	return nil
}
