package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/csh0101/loopback/server/internal/cli"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/skilltext"
)

func init() {
	reg("status", "查看服务状态", runStatus)
	reg("register", "注册智能体或来源：register --agent NAME [--display-name S] [--wait S] [--code C]", runRegister)
	reg("heartbeat", "上报智能体在线", runHeartbeat)
	reg("skill print", "输出内嵌的接入 Skill 原文", runSkillPrint)
}

// runStatus 实现 `loopbackctl status`（SPEC §7.2、§15）：匿名只显示健康状态，带身份时另外显示详情。
func runStatus(ctx context.Context, c *cli.Context, args []string) error {
	if _, err := parseArgs(args, nil, 0); err != nil {
		return err
	}
	s, err := open(ctx, c)
	if err != nil {
		return err
	}
	defer s.close()
	var res protocol.StatusResult
	if err := s.query(ctx, protocol.MethodStatus, protocol.StatusParams{}, &res); err != nil {
		return err
	}
	return c.Emit(res, func(w io.Writer) { writeStatus(w, res) })
}

// writeStatus 输出 status 的可读形式（§15）。
func writeStatus(w io.Writer, r protocol.StatusResult) {
	health := "运行中"
	if !r.Healthy {
		health = "异常"
	}
	fmt.Fprintf(w, "回环服务%s mode=%s version=%s uptime_s=%d\n", health, r.Mode, r.ServerVersion, r.UptimeS)
	if r.DegradedReason != nil {
		fmt.Fprintf(w, "degraded_reason=%s\n", clean(*r.DegradedReason))
	}
	if r.Accepting != nil {
		fmt.Fprintf(w, "accepting=%t\n", *r.Accepting)
	}
	if r.Socket != nil {
		fmt.Fprintf(w, "socket=%s\n", *r.Socket)
	}
	if r.DataDir != nil {
		fmt.Fprintf(w, "data_dir=%s\n", *r.DataDir)
	}
	if r.Counts != nil {
		fmt.Fprintf(w, "counts need=%d pending=%d running=%d later=%d\n", r.Counts.Need, r.Counts.Pending, r.Counts.Running, r.Counts.Later)
	}
	if r.Agents != nil {
		for _, a := range *r.Agents {
			fmt.Fprintf(w, "agent %s online=%t\n", clean(a.Name), a.Online)
		}
	}
	if r.Sources != nil {
		for _, src := range *r.Sources {
			fmt.Fprintf(w, "source %s status=%s\n", src.ID, src.Status)
		}
	}
}

// RegisterOutput 是 `register` 的成功输出（SPEC §7.2、§6.3）。token 不会出现在 stdout 上，只写进凭据文件（§7.1、§17.2）。
type RegisterOutput struct {
	ClientID      string               `json:"client_id"`
	State         protocol.ClientState `json:"state"`
	CredentialGen int                  `json:"credential_gen"`
	// TokenSaved 表示本次拿到了新 token 并写进了凭据文件。
	TokenSaved bool `json:"token_saved"`
}

// MsgAskApproval 是注册后提示用户的话（SPEC §8.2 第 1 条）。
const MsgAskApproval = "请在回环里同意接入"

// runRegister 实现 `loopbackctl register`（SPEC §7.2、§6.3、§7.1）：
// 调用 clients.register；拿到新 token 时按 <instance_id>/<name> 存进凭据文件（失败退出码 8）；
// 带 --wait 且仍在等待同意时，再调用 clients.wait_approval。
func runRegister(ctx context.Context, c *cli.Context, args []string) error {
	p, err := parseArgs(args, []flagSpec{
		{"--display-name", flagString},
		{"--wait", flagString},
		{"--code", flagString},
	}, 0)
	if err != nil {
		return err
	}
	if c.Identity.Name == "" || c.Identity.Kind == "" {
		return cli.UsageError("register 需要 --agent NAME 或 --source NAME")
	}
	wait := 0
	if p.has("--wait") {
		if wait, err = parseSeconds("--wait", p.str("--wait"), 0, maxWaitSeconds); err != nil {
			return err
		}
	}
	if code := p.str("--code"); p.has("--code") && (len(code) != 6 || strings.Trim(code, "0123456789") != "") {
		return cli.UsageError("--code 需要 6 位数字")
	}

	s, err := open(ctx, c)
	if err != nil {
		return err
	}
	defer s.close()

	params := protocol.ClientsRegisterParams{
		Kind:        c.Identity.Kind,
		Name:        c.Identity.Name,
		DisplayName: optStr(p, "--display-name"),
		ReissueCode: optStr(p, "--code"),
	}
	if c.Version != "" {
		params.ClientVersion = strPtr(c.Version)
	}
	var res protocol.ClientsRegisterResult
	// clients.register 不走幂等缓存（§6.3），不带 request_id；丢了响应时由 transport 报结果未知（AM-004）。
	if err := s.tr.Call(ctx, protocol.MethodClientsRegister, params, &res, cli.CallOptions{Timeout: c.Timeout}); err != nil {
		return err
	}
	out := RegisterOutput{ClientID: res.ClientID, State: res.State, CredentialGen: res.CredentialGen}
	if res.Token != "" {
		instanceID, err := s.tr.InstanceID(ctx)
		if err != nil {
			return err
		}
		if err := cli.SaveCredential(c.Paths.ConfigDir, instanceID, c.Identity.Name, protocol.Credential{
			Kind: c.Identity.Kind, Token: res.Token, ClientID: res.ClientID, CredentialGen: res.CredentialGen,
		}); err != nil {
			return err
		}
		out.TokenSaved = true
		if err := cli.SetTransportToken(s.tr, res.Token); err != nil {
			return err
		}
	}

	if out.State == protocol.ClientPending && wait > 0 {
		// 不在等待前往 stderr 写提示：失败时 stderr 的第一行必须是 `error: <CODE>`（§7.3）。
		// 提醒用户同意由 Skill 约定的智能体来说（§8.2 第 1 条）。
		var wr protocol.ClientsWaitApprovalResult
		if err := s.tr.Call(ctx, protocol.MethodClientsWaitApproval, protocol.ClientsWaitApprovalParams{TimeoutS: wait},
			&wr, cli.CallOptions{Timeout: secondsDuration(wait) + waitMargin}); err != nil {
			return err
		}
		out.State = wr.State
	}

	switch out.State {
	case protocol.ClientApproved:
	case protocol.ClientPending:
		if wait > 0 {
			return &cli.ExitError{Exit: protocol.ExitIdentity, Code: protocol.CodeClientPendingApproval,
				Err: errors.New("仍在等待用户同意接入：" + MsgAskApproval)}
		}
	case protocol.ClientRejected, protocol.ClientRemoved:
		return &cli.ExitError{Exit: protocol.ExitIdentity, Code: protocol.CodeClientRejected, Err: errors.New("用户已拒绝接入")}
	case protocol.ClientExpired:
		return &cli.ExitError{Exit: protocol.ExitIdentity, Code: protocol.CodeUnauthenticated,
			Err: errors.New("注册已过期（超过等待期限未获同意），请重新执行 register")}
	default:
		return protocol.NewError(protocol.CodeInternal, "服务端返回未知的注册状态")
	}
	return c.Emit(out, func(w io.Writer) {
		fmt.Fprintf(w, "client_id=%s state=%s credential_gen=%d\n", out.ClientID, out.State, out.CredentialGen)
		if out.State == protocol.ClientPending {
			fmt.Fprintln(w, MsgAskApproval)
		}
	})
}

// runHeartbeat 实现 `loopbackctl heartbeat`（SPEC §7.2、§6.5.1 agents.heartbeat）。
func runHeartbeat(ctx context.Context, c *cli.Context, args []string) error {
	if _, err := parseArgs(args, nil, 0); err != nil {
		return err
	}
	s, err := open(ctx, c)
	if err != nil {
		return err
	}
	defer s.close()
	var res protocol.AgentsHeartbeatResult
	if err := s.query(ctx, protocol.MethodAgentsHeartbeat, protocol.EmptyParams{}, &res); err != nil {
		return err
	}
	return c.Emit(res, func(w io.Writer) { fmt.Fprintf(w, "server_time=%s\n", res.ServerTime) })
}

// runSkillPrint 实现 `loopbackctl skill print`（SPEC §7.2、§8.1、C-07）：逐字节输出内嵌的 SKILL.md，不连接服务。
// --json 时输出一个 JSON 字符串，内容同样是原文。
func runSkillPrint(_ context.Context, c *cli.Context, args []string) error {
	if _, err := parseArgs(args, nil, 0); err != nil {
		return err
	}
	md := skilltext.Markdown()
	return c.Emit(string(md), func(w io.Writer) { _, _ = w.Write(md) })
}
