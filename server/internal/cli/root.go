package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
)

func init() {
	mainFunc = runMain
}

// resolvePaths 解析 socket、数据目录与配置目录（SPEC §14.1）。
// 它由 config.ResolvePaths 提供；测试替换它，避免依赖其他包尚未实现的函数。
var resolvePaths = config.ResolvePaths

// errDone 表示帮助或版本已经输出，按成功结束。
var errDone = errors.New("cli: done")

// globalFlags 是 §7.1 的全局参数（含环境变量回退）。
type globalFlags struct {
	socket  string
	agent   string
	source  string
	lease   string
	json    bool
	timeout time.Duration
	help    bool
	version bool
}

// runMain 是 Main 的实现：解析全局参数、构造 Context、派发命令，并把错误折算成 §7.3 的退出码。
func runMain(ctx context.Context, o Options) protocol.ExitCode {
	g, rest, err := parseGlobals(o.Args, o.Env)
	if err == nil {
		err = run(ctx, o, g, rest)
	}
	switch {
	case err == nil, errors.Is(err, errDone):
		return protocol.ExitOK
	}
	return renderError(o, g.json, err)
}

// run 执行一次 loopbackctl 调用。
func run(ctx context.Context, o Options, g globalFlags, rest []string) error {
	if g.help {
		printUsage(o.Stdout, o.Version)
		return errDone
	}
	if g.version {
		fmt.Fprintln(o.Stdout, o.Version)
		return errDone
	}

	paths, err := resolvePaths(o.Env)
	if err != nil {
		return &ExitError{Exit: protocol.ExitUsage, Err: err}
	}
	if g.socket != "" {
		paths.Socket = g.socket
	}

	identity := Identity{}
	switch {
	case g.agent != "":
		identity = Identity{Kind: protocol.ClientAgent, Name: g.agent}
	case g.source != "":
		identity = Identity{Kind: protocol.ClientSource, Name: g.source}
	}

	cmd, cmdArgs, ok := findCommand(rest)
	if !ok {
		// 失败时 stderr 的第一行必须是 `error: <CODE>`（SPEC §7.3），所以这里不额外打印用法。
		if len(rest) == 0 {
			return UsageError("缺少命令（用 --help 查看用法）")
		}
		if strings.HasPrefix(rest[0], "-") {
			return UsageErrorf("未知参数：%s（用 --help 查看用法）", rest[0])
		}
		return UsageErrorf("未知命令：%s（用 --help 查看用法）", strings.Join(rest, " "))
	}

	envToken := envValue(o.Env, config.EnvToken)
	var emitted bool

	cctx := &Context{
		Options:  o,
		Paths:    paths,
		Identity: identity,
		Lease:    g.lease,
		JSON:     g.json,
		Timeout:  g.timeout,
		Connect: func(callCtx context.Context) (Transport, error) {
			return connect(callCtx, o, paths, identity, envToken)
		},
		NewOpID: NewOpID,
		Emit: func(v any, human func(w io.Writer)) error {
			if g.json {
				return emitJSON(o.Stdout, &emitted, v)
			}
			emitted = true
			if human != nil {
				human(o.Stdout)
			}
			return nil
		},
	}
	return cmd.Run(ctx, cctx, cmdArgs)
}

// connect 建立通道并补上身份（SPEC §7.1）：
// LOOPBACK_TOKEN 优先；否则 hello 的 instance_id 下按名字取凭据文件里的 token。
// instance_id 为 null（降级模式）时 MUST NOT 读写凭据（AM-002）。
func connect(ctx context.Context, o Options, paths config.Paths, identity Identity, envToken string) (Transport, error) {
	tr, err := NewTransport(TransportOptions{
		SocketPath: paths.Socket,
		Dial:       o.Dial,
		Version:    o.Version,
	})
	if err != nil {
		// 正常 socket 不存在或没人监听时，再看一眼降级模式的诊断 socket（AM-003）。
		if degraded := diagnose(ctx, o, err); degraded != nil {
			return nil, degraded
		}
		return nil, err
	}
	instanceID, err := tr.InstanceID(ctx)
	if err != nil {
		_ = tr.Close()
		return nil, err
	}

	token := envToken
	if token == "" && identity.Name != "" {
		if instanceID == "" {
			_ = tr.Close()
			return nil, ErrDegraded
		}
		creds, err := LoadCredentials(paths.ConfigDir)
		if err != nil {
			_ = tr.Close()
			return nil, &ExitError{Exit: protocol.ExitUsage, Err: err}
		}
		if byName, ok := creds.Instances[instanceID]; ok {
			token = byName[identity.Name].Token
		}
	}
	if token != "" {
		if setter, ok := tr.(interface{ SetToken(string) }); ok {
			setter.SetToken(token)
		}
	}
	return tr, nil
}

// diagnose 在正常 socket 连不上时试一次降级模式的诊断 socket（AM-003）：
// 诊断 socket 只提供 hello 与 status；能连上就按「回环服务处于降级模式：<原因>」结束，
// 并且不读写凭据。诊断 socket 也连不上时返回 nil，调用方按「服务未运行」处理。
// 连接诊断 socket 同样校验服务端 uid（SPEC §6.1）。
func diagnose(ctx context.Context, o Options, cause error) error {
	if !isSocketAbsent(cause) {
		return nil
	}
	path := diagSocketPath()
	if path == "" {
		return nil
	}
	tr, err := NewTransport(TransportOptions{
		SocketPath: path,
		Dial:       o.Dial,
		Version:    o.Version,
	})
	if err != nil {
		if errors.Is(err, errServerIdentity) {
			return err
		}
		return nil
	}
	defer func() { _ = tr.Close() }()

	var status protocol.StatusResult
	reason := ""
	if err := tr.Call(ctx, protocol.MethodStatus, protocol.StatusParams{}, &status, CallOptions{Timeout: DefaultTimeout}); err == nil {
		if status.DegradedReason != nil {
			reason = *status.DegradedReason
		}
	}
	return &degradedError{Reason: reason}
}

// findCommand 选出路径最长且与 args 前缀一致的命令（SPEC §7.2）。
func findCommand(args []string) (Command, []string, bool) {
	var best Command
	bestLen := 0
	for _, c := range Commands() {
		if len(c.Path) == 0 || len(c.Path) > len(args) || len(c.Path) <= bestLen {
			continue
		}
		match := true
		for i, p := range c.Path {
			if args[i] != p {
				match = false
				break
			}
		}
		if match {
			best = c
			bestLen = len(c.Path)
		}
	}
	if bestLen == 0 {
		return Command{}, args, false
	}
	return best, args[bestLen:], true
}

// printUsage 输出用法（SPEC §7.2）。
func printUsage(w io.Writer, version string) {
	fmt.Fprintf(w, "loopbackctl %s —— 回环命令行客户端\n", version)
	fmt.Fprintln(w, "用法：loopbackctl [全局参数] <命令> [参数…]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "全局参数：")
	fmt.Fprintln(w, "  --socket PATH     服务 socket 路径（等价于 LOOPBACK_SOCKET）")
	fmt.Fprintln(w, "  --agent NAME      以智能体身份调用（等价于 LOOPBACK_AGENT）")
	fmt.Fprintln(w, "  --source NAME     以来源身份调用（等价于 LOOPBACK_SOURCE）")
	fmt.Fprintln(w, "  --lease LEASE     租约（等价于 LOOPBACK_LEASE）")
	fmt.Fprintln(w, "  --json            stdout 上恰好输出一个 JSON 文档")
	fmt.Fprintln(w, "  --timeout SECONDS 单次 RPC 的超时，默认 30 秒")
	fmt.Fprintln(w, "  -h, --help        显示用法")
	fmt.Fprintln(w, "  --version         显示版本")
	cmds := Commands()
	if len(cmds) == 0 {
		return
	}
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "命令：")
	for _, c := range cmds {
		fmt.Fprintf(w, "  %-28s %s\n", strings.Join(c.Path, " "), c.Summary)
	}
}

// envValue 读取环境变量；Env.Getenv 为空时视为未设置（SPEC §14.1）。
func envValue(env config.Env, key string) string {
	if env.Getenv == nil {
		return ""
	}
	return env.Getenv(key)
}

// parseGlobals 解析 §7.1 的全局参数，返回剩余参数（命令路径与命令自己的参数）。
// 环境变量在参数缺省时生效；未知参数原样保留给命令。
func parseGlobals(args []string, env config.Env) (globalFlags, []string, error) {
	g := globalFlags{
		agent:   envValue(env, config.EnvAgent),
		source:  envValue(env, config.EnvSource),
		lease:   envValue(env, config.EnvLease),
		timeout: DefaultTimeout,
	}
	rest := make([]string, 0, len(args))

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rest = append(rest, args[i+1:]...)
			break
		}
		name, inline, hasInline := strings.Cut(arg, "=")
		takeValue := func() (string, error) {
			if hasInline {
				return inline, nil
			}
			if i+1 >= len(args) {
				return "", UsageErrorf("%s 需要一个值", name)
			}
			i++
			return args[i], nil
		}

		switch name {
		case "--socket":
			v, err := takeValue()
			if err != nil {
				return g, nil, err
			}
			g.socket = v
		case "--agent":
			v, err := takeValue()
			if err != nil {
				return g, nil, err
			}
			g.agent = v
		case "--source":
			v, err := takeValue()
			if err != nil {
				return g, nil, err
			}
			g.source = v
		case "--lease":
			v, err := takeValue()
			if err != nil {
				return g, nil, err
			}
			g.lease = v
		case "--timeout":
			v, err := takeValue()
			if err != nil {
				return g, nil, err
			}
			timeout, err := parseTimeout(v)
			if err != nil {
				return g, nil, err
			}
			g.timeout = timeout
		case "--json":
			value, err := takeBoolFlag(name, inline, hasInline)
			if err != nil {
				return g, nil, err
			}
			g.json = value
		case "-h", "--help":
			g.help = true
		case "--version":
			g.version = true
		default:
			rest = append(rest, arg)
		}
	}

	if g.agent != "" && g.source != "" {
		return g, nil, UsageError("不能同时使用 --agent 和 --source")
	}
	return g, rest, nil
}

// takeBoolFlag 解析 `--json` 与 `--json=false` 两种写法。
func takeBoolFlag(name, inline string, hasInline bool) (bool, error) {
	if !hasInline {
		return true, nil
	}
	value, err := strconv.ParseBool(inline)
	if err != nil {
		return false, UsageErrorf("%s 只接受 true 或 false", name)
	}
	return value, nil
}

// parseTimeout 解析 `--timeout SECONDS`（SPEC §7.1）：正数，最多一天。
func parseTimeout(s string) (time.Duration, error) {
	seconds, err := strconv.ParseFloat(s, 64)
	if err != nil || seconds <= 0 || seconds > 86400 {
		return 0, UsageErrorf("--timeout 需要大于 0 的秒数：%q", s)
	}
	return time.Duration(seconds * float64(time.Second)), nil
}
