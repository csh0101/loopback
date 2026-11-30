package rpc

import (
	"context"
	"errors"
	"strings"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// 身份与权限（SPEC §6.3、§5.10 第 2–3 级、§17.2、AM-002 P00-09）。

var anonymous = core.Principal{Role: protocol.RoleAnonymous}

// tokenVerdict 是一次 token 校验的结论。
type tokenVerdict int

const (
	verdictNone     tokenVerdict = iota // 没带 token，或 UI token 但对端不是 UI（§6.3：按匿名处理）
	verdictOK                           // 认出了身份
	verdictInvalid                      // 无效、已作废（removed、expired）
	verdictRejected                     // 客户端已被拒绝（§17.2：token 已失效）
)

// authenticate 按 §6.3 认出调用方，并按 AM-002 处理无效 token：
// 调用 hello、status、clients.register（权限矩阵里匿名可用的方法）时按匿名处理；
// 其他方法返回 UNAUTHENTICATED，已被拒绝的客户端返回 CLIENT_REJECTED。
// token 的比较使用常量时间（CR-1）。
func (s *server) authenticate(ctx context.Context, cs *connState, token string, info *protocol.MethodInfo) (core.Principal, *protocol.Error) {
	p, verdict, err := s.identify(ctx, cs, token)
	if err != nil {
		return anonymous, ToProtocolError(err)
	}
	switch verdict {
	case verdictOK, verdictNone:
		return p, nil
	}
	if info.Roles&protocol.RoleAnonymous != 0 {
		return anonymous, nil
	}
	if verdict == verdictRejected {
		return anonymous, protocol.NewError(protocol.CodeClientRejected, "")
	}
	return anonymous, protocol.NewError(protocol.CodeUnauthenticated, "")
}

// identify 返回 token 对应的身份。UI 身份需要同时满足 token 等于 paths.ui_token 的内容、
// 对端可执行文件所在 bundle 的 CFBundleIdentifier 等于 ui.bundle_id（§6.3），缺一个按匿名处理。
func (s *server) identify(ctx context.Context, cs *connState, token string) (core.Principal, tokenVerdict, error) {
	if token == "" {
		return anonymous, verdictNone, nil
	}
	if s.opts.ReadUIToken != nil {
		if ui, err := s.opts.ReadUIToken(); err == nil {
			ui = strings.TrimSpace(ui)
			if ui != "" && core.SecretEqual(core.HashSecret(token), core.HashSecret(ui)) {
				if s.uiPeer(cs) {
					return core.Principal{Role: protocol.RoleUI}, verdictOK, nil
				}
				return anonymous, verdictNone, nil
			}
		} else {
			s.log.Warn("无法读取 ui.token", "err", err)
		}
	}
	if s.opts.Core == nil || s.opts.Core.Store == nil {
		// 降级模式读不到客户端表：只有 hello、status 可用，按匿名处理。
		return anonymous, verdictNone, nil
	}
	hash := core.HashSecret(token)
	var c *store.Client
	err := s.opts.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		var err error
		c, err = tx.ClientByTokenHash(hash)
		return err
	})
	if errors.Is(err, store.ErrNotFound) || (err == nil && (c == nil || !core.SecretEqual(c.TokenHash, hash))) {
		return anonymous, verdictInvalid, nil
	}
	if err != nil {
		return anonymous, verdictInvalid, err
	}
	switch c.State {
	case protocol.ClientPending:
		return core.Principal{Role: protocol.RolePending, Client: c}, verdictOK, nil
	case protocol.ClientApproved:
		switch c.Kind {
		case protocol.ClientAgent:
			return core.Principal{Role: protocol.RoleAgent, Client: c}, verdictOK, nil
		case protocol.ClientSource:
			return core.Principal{Role: protocol.RoleSource, Client: c}, verdictOK, nil
		}
	case protocol.ClientRejected:
		return anonymous, verdictRejected, nil
	}
	return anonymous, verdictInvalid, nil
}

// uiPeer 报告连接对端是否是回环 App（§6.3 第 2 条）。结果按连接缓存（pid 在连接期间不变）。
func (s *server) uiPeer(cs *connState) bool {
	cs.uiOnce.Do(func() {
		want := s.opts.Config.UIBundleID
		if want == "" {
			want = config.UIBundleIDDefault
		}
		id, err := s.peers.BundleID(cs.info.Peer.PID)
		if err != nil {
			s.log.Info("无法确认对端 bundle，按匿名处理", "conn", cs.info.ID, "pid", cs.info.Peer.PID, "err", err)
			return
		}
		cs.uiOK = id != "" && id == want
		if !cs.uiOK {
			s.log.Warn("UI token 来自非 App 进程，按匿名处理", "conn", cs.info.ID, "pid", cs.info.Peer.PID)
		}
	})
	return cs.uiOK
}

// CheckPermission 是 §6.3 权限矩阵与 §5.10 第 2–3 级的身份部分：身份不在方法允许的集合里时，
// 匿名得 UNAUTHENTICATED，pending 得 CLIENT_PENDING_APPROVAL，其余得 FORBIDDEN。允许时返回 nil。
func CheckPermission(info *protocol.MethodInfo, role protocol.Role) *protocol.Error {
	if info.Roles&role != 0 {
		return nil
	}
	switch role {
	case protocol.RoleAnonymous:
		return protocol.NewError(protocol.CodeUnauthenticated, "")
	case protocol.RolePending:
		return protocol.NewError(protocol.CodeClientPendingApproval, "")
	default:
		return protocol.NewError(protocol.CodeForbidden, "")
	}
}
