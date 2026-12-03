package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
)

// 输出与退出码（SPEC §7.3）。--json 时 stdout 上恰好一个 JSON 文档，人类可读提示一律走 stderr。

// jsonError 是 --json 模式下的失败文档（SPEC §7.1）；code 标识协议错误或 CLI 本地错误。
type jsonError struct {
	Code      protocol.ErrorCode `json:"code,omitempty"`
	Message   string             `json:"message"`
	Retryable bool               `json:"retryable"`
	Details   protocol.Object    `json:"details,omitempty"`
}

// errorDocument 把错误包成 `{"error":{…}}`（SPEC §7.1）。
type errorDocument struct {
	Error jsonError `json:"error"`
}

// classifyError 把任意错误折算成退出码、协议错误码与人类可读文案（SPEC §7.3）。
func classifyError(err error) (protocol.ExitCode, protocol.ErrorCode, string) {
	var credErr *CredentialsError
	if errors.As(err, &credErr) {
		return protocol.ExitCredentials, "", credErr.Error()
	}
	if errors.Is(err, ErrDegraded) {
		msg := err.Error()
		if msg == "" {
			msg = MsgDegraded
		}
		return protocol.ExitUnavailable, "", msg
	}
	var exitErr *ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.Code
		exit := exitErr.Exit
		if code != "" {
			if exit == protocol.ExitOK {
				exit = protocol.ExitCodeFor(code)
			}
		}
		msg := ""
		if exitErr.Err != nil {
			msg = exitErr.Err.Error()
		}
		if msg == "" && code != "" {
			msg = protocol.DefaultMessage(code)
		}
		return exit, code, msg
	}
	var protoErr *protocol.Error
	if errors.As(err, &protoErr) {
		return protocol.ExitCodeFor(protoErr.Code), protoErr.Code, protoErr.Message
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return protocol.ExitUnavailable, "", "已取消"
	}
	return protocol.ExitOther, "", err.Error()
}

// renderError 输出失败结果并返回退出码（SPEC §7.1、§7.3）：
// --json 时 stdout 上是唯一的 `{"error":{…}}`；人类可读模式下 stderr 第一行是 `error: <CODE>`。
func renderError(o Options, jsonMode bool, err error) protocol.ExitCode {
	exit, code, msg := classifyError(err)
	if code == "" {
		switch {
		case errors.Is(err, ErrDegraded):
			code = "CLI_SERVICE_DEGRADED"
		case errors.Is(err, errServerIdentity):
			code = "CLI_SERVER_IDENTITY"
		case errors.Is(err, errOutcomeUnknown):
			code = "CLI_OUTCOME_UNKNOWN"
		case errors.Is(err, errSandboxed):
			code = "CLI_SOCKET_DENIED"
		case exit == protocol.ExitCredentials:
			code = "CLI_CREDENTIALS_WRITE"
		case exit == protocol.ExitUnavailable:
			code = "CLI_UNAVAILABLE"
		case exit == protocol.ExitUsage:
			code = protocol.CodeBadRequest
		default:
			code = protocol.CodeInternal
		}
	}

	var protoErr *protocol.Error
	errors.As(err, &protoErr)

	if jsonMode {
		doc := errorDocument{Error: jsonError{Code: code, Message: msg}}
		if protoErr != nil && protoErr.Code == code {
			doc.Error.Retryable = protoErr.Retryable
			doc.Error.Details = protoErr.Details
			if doc.Error.Message == "" {
				doc.Error.Message = protocol.DefaultMessage(code)
			}
		}
		if doc.Error.Message == "" {
			doc.Error.Message = fallbackMessage(code)
		}
		writeJSONDocument(o.Stdout, doc)
		return exit
	}

	if code != "" {
		fmt.Fprintf(o.Stderr, "error: %s\n", code)
	}
	if msg == "" && code != "" {
		msg = protocol.DefaultMessage(code)
	}
	if msg != "" {
		fmt.Fprintln(o.Stderr, msg)
	}
	return exit
}

// fallbackMessage 在没有任何说明时给出稳定的兜底文案。
func fallbackMessage(code protocol.ErrorCode) string {
	if code != "" {
		return protocol.DefaultMessage(code)
	}
	return "发生未知错误"
}

// writeJSONDocument 把 v 作为 stdout 上唯一的一个 JSON 文档输出（SPEC §7.1）。
func writeJSONDocument(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// emitJSON 输出成功结果（SPEC §7.1）。同一命令第二次调用会自行报错，保证 stdout 只有一个文档。
func emitJSON(w io.Writer, already *bool, v any) error {
	if *already {
		return &ExitError{Exit: protocol.ExitOther, Err: errors.New("一条命令只能输出一个 JSON 文档")}
	}
	*already = true
	return writeJSONDocument(w, v)
}

// NewOpID 生成一条命令的操作 ID（SPEC §5.6）；RPC 的 request_id 为 `<操作 ID>-<序号>`。
func NewOpID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf[:])
}

// OpRequestID 拼出一次 RPC 的 request_id（SPEC §5.6、§7.1）。同一命令内序号必须互不相同。
func OpRequestID(opID string, seq int) string {
	return fmt.Sprintf("%s-%d", opID, seq)
}

// ParseTaskID 把 `task_7`、`task_007`、`7` 统一成规范形式（SPEC §4.2）；不合法时是用法错误。
func ParseTaskID(s string) (protocol.Id, error) {
	id, err := protocol.NormalizeItemID(s)
	if err != nil {
		return "", &ExitError{Exit: protocol.ExitUsage, Code: protocol.CodeBadRequest,
			Err: fmt.Errorf("事项编号不合法：%q", s)}
	}
	return id, nil
}

// UsageError 构造用法错误（SPEC §7.3 退出码 1）。code 为 BAD_REQUEST，与服务端的同名判断一致。
func UsageError(msg string) error {
	return &ExitError{Exit: protocol.ExitUsage, Code: protocol.CodeBadRequest, Err: errors.New(msg)}
}

// UsageErrorf 构造带格式化的用法错误。
func UsageErrorf(format string, args ...any) error {
	return UsageError(fmt.Sprintf(format, args...))
}

// EmitTaskLease 输出 tasks.claim、tasks.track 的成功结果（SPEC §7.2）：
// 人类可读模式的最后两行固定为 `TASK=<id>` 和 `LEASE=<lease>`，方便智能体提取。
//
// Deprecated: 不转义标题、摘要等不可信文本，也不输出 CURSOR=（§17.6、AM-012）。命令应使用 commands 包的安全输出（AM-014）。
func (c *Context) EmitTaskLease(res protocol.TaskLeaseResult) error {
	return c.Emit(res, func(w io.Writer) {
		writeTaskLines(w, res.Task)
		fmt.Fprintf(w, "%s%s\n", TaskLinePrefix, res.Task.ID)
		fmt.Fprintf(w, "%s%s\n", LeaseLinePrefix, res.Lease)
	})
}

// EmitTask 输出单个事项的成功结果（SPEC §7.2）。
//
// Deprecated: 不转义不可信文本（§17.6）。命令应使用 commands 包的安全输出（AM-014）。
func (c *Context) EmitTask(res protocol.TaskResult) error {
	return c.Emit(res, func(w io.Writer) { writeTaskLines(w, res.Task) })
}

// writeTaskLines 是人可读模式的通用事项摘要。
func writeTaskLines(w io.Writer, task protocol.TaskView) {
	fmt.Fprintf(w, "%s %s\n", task.ID, task.Title)
	fmt.Fprintf(w, "state=%s round=%d\n", task.State, task.Round)
	if task.Summary != "" {
		fmt.Fprintf(w, "%s\n", task.Summary)
	}
}
