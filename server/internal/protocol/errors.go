package protocol

import "fmt"

// ErrorCode 是协议错误码（SPEC §6.8）。客户端 MUST 按 code 分支，不得按 message 分支（§6.2）。
type ErrorCode string

// ErrorCode 取值（SPEC §6.8）。
const (
	CodeBadRequest            ErrorCode = "BAD_REQUEST"
	CodePayloadTooLarge       ErrorCode = "PAYLOAD_TOO_LARGE"
	CodeUnsupportedVersion    ErrorCode = "UNSUPPORTED_VERSION"
	CodeMethodNotFound        ErrorCode = "METHOD_NOT_FOUND"
	CodeUnauthenticated       ErrorCode = "UNAUTHENTICATED"
	CodeForbidden             ErrorCode = "FORBIDDEN"
	CodeClientPendingApproval ErrorCode = "CLIENT_PENDING_APPROVAL"
	CodeClientRejected        ErrorCode = "CLIENT_REJECTED"
	CodeClientNameTaken       ErrorCode = "CLIENT_NAME_TAKEN"
	CodeNotFound              ErrorCode = "NOT_FOUND"
	CodeInvalidState          ErrorCode = "INVALID_STATE"
	CodeTaskNotClaimable      ErrorCode = "TASK_NOT_CLAIMABLE"
	CodeTaskAlreadyClaimed    ErrorCode = "TASK_ALREADY_CLAIMED"
	CodeNotEligible           ErrorCode = "NOT_ELIGIBLE"
	CodeNoTaskAvailable       ErrorCode = "NO_TASK_AVAILABLE"
	CodeTaskNotHeld           ErrorCode = "TASK_NOT_HELD"
	CodeServicePaused         ErrorCode = "SERVICE_PAUSED"
	CodeSourcePaused          ErrorCode = "SOURCE_PAUSED"
	CodeRuleDisabled          ErrorCode = "RULE_DISABLED"
	CodeVersionConflict       ErrorCode = "VERSION_CONFLICT"
	CodeUndoExpired           ErrorCode = "UNDO_EXPIRED"
	CodeUndoConflict          ErrorCode = "UNDO_CONFLICT"
	CodeArtifactInvalid       ErrorCode = "ARTIFACT_INVALID"
	CodeArtifactTooLarge      ErrorCode = "ARTIFACT_TOO_LARGE"
	CodeQuotaExceeded         ErrorCode = "QUOTA_EXCEEDED"
	CodeSourceUnavailable     ErrorCode = "SOURCE_UNAVAILABLE"
	CodeSendFailed            ErrorCode = "SEND_FAILED"
	CodeSendOutcomeUnknown    ErrorCode = "SEND_OUTCOME_UNKNOWN"
	CodeRateLimited           ErrorCode = "RATE_LIMITED"
	CodeStorageFull           ErrorCode = "STORAGE_FULL"
	CodeStorageUnavailable    ErrorCode = "STORAGE_UNAVAILABLE"
	CodeInternal              ErrorCode = "INTERNAL"
)

// errorRetryable 是 SPEC §6.8 表格的 retryable 列。
var errorRetryable = map[ErrorCode]bool{
	CodeBadRequest: false, CodePayloadTooLarge: false, CodeUnsupportedVersion: false, CodeMethodNotFound: false,
	CodeUnauthenticated: false, CodeForbidden: false, CodeClientPendingApproval: true, CodeClientRejected: false,
	CodeClientNameTaken: false, CodeNotFound: false, CodeInvalidState: false, CodeTaskNotClaimable: false,
	CodeTaskAlreadyClaimed: false, CodeNotEligible: false, CodeNoTaskAvailable: false, CodeTaskNotHeld: false,
	CodeServicePaused: true, CodeSourcePaused: true, CodeRuleDisabled: false, CodeVersionConflict: false,
	CodeUndoExpired: false, CodeUndoConflict: false, CodeArtifactInvalid: false, CodeArtifactTooLarge: false,
	CodeQuotaExceeded: true, CodeSourceUnavailable: true, CodeSendFailed: false, CodeSendOutcomeUnknown: false,
	CodeRateLimited: true, CodeStorageFull: true, CodeStorageUnavailable: false, CodeInternal: false,
}

// AllErrorCodes 按 SPEC §6.8 表格顺序列出全部错误码。
var AllErrorCodes = []ErrorCode{
	CodeBadRequest, CodePayloadTooLarge, CodeUnsupportedVersion, CodeMethodNotFound, CodeUnauthenticated,
	CodeForbidden, CodeClientPendingApproval, CodeClientRejected, CodeClientNameTaken, CodeNotFound,
	CodeInvalidState, CodeTaskNotClaimable, CodeTaskAlreadyClaimed, CodeNotEligible, CodeNoTaskAvailable,
	CodeTaskNotHeld, CodeServicePaused, CodeSourcePaused, CodeRuleDisabled, CodeVersionConflict,
	CodeUndoExpired, CodeUndoConflict, CodeArtifactInvalid, CodeArtifactTooLarge, CodeQuotaExceeded,
	CodeSourceUnavailable, CodeSendFailed, CodeSendOutcomeUnknown, CodeRateLimited, CodeStorageFull,
	CodeStorageUnavailable, CodeInternal,
}

// Retryable 返回 SPEC §6.8 规定的 retryable 属性。未知码按不可重试处理。
func (c ErrorCode) Retryable() bool { return errorRetryable[c] }

// Known 报告 c 是否为 SPEC §6.8 定义的错误码。
func (c ErrorCode) Known() bool { _, ok := errorRetryable[c]; return ok }

// details 的常用键（SPEC §6.8）。
const (
	DetailField        = "field"          // BAD_REQUEST
	DetailState        = "state"          // INVALID_STATE
	DetailReason       = "reason"         // TASK_NOT_HELD（LeaseEndReason）
	DetailHint         = "hint"           // CLIENT_NAME_TAKEN
	DetailProviderCode = "provider_code"  // SEND_FAILED
	DetailRetryAfterMS = "retry_after_ms" // RATE_LIMITED
)

// Error 是失败信封里的 error 对象（SPEC §6.2、§6.8），同时实现 Go 的 error 接口。
// 服务端各包返回 *Error 表示业务错误；其他 error 由 rpc 层折算为 INTERNAL。
type Error struct {
	Code      ErrorCode `json:"code"`
	Message   string    `json:"message"`
	Retryable bool      `json:"retryable"`
	Details   Object    `json:"details,omitempty"`
}

// Error 实现 error 接口。
func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// NewError 构造错误；retryable 按 SPEC §6.8 填写，message 为空时用默认中文说明。
func NewError(code ErrorCode, message string) *Error {
	if message == "" {
		message = DefaultMessage(code)
	}
	return &Error{Code: code, Message: message, Retryable: code.Retryable()}
}

// WithDetail 设置 details 中的一个键并返回 e（SPEC §6.8）。
func (e *Error) WithDetail(key string, value any) *Error {
	if e.Details == nil {
		e.Details = Object{}
	}
	e.Details[key] = value
	return e
}

// BadRequest 构造带 details.field 的 BAD_REQUEST（SPEC §5.10 第 5 级、§6.8）。
func BadRequest(field, message string) *Error {
	return NewError(CodeBadRequest, message).WithDetail(DetailField, field)
}

// ErrNotImplemented 是第 0b 波骨架的统一占位错误：线上表现为 INTERNAL（SPEC §6.8）。
// 后续包实现时替换掉所有返回它的地方。
func ErrNotImplemented(what string) *Error {
	return NewError(CodeInternal, "not implemented: "+what)
}

// DefaultMessage 返回错误码的默认中文说明（SPEC §6.2 message 字段；文案非规范）。
func DefaultMessage(c ErrorCode) string {
	switch c {
	case CodeBadRequest:
		return "请求或参数不合法"
	case CodePayloadTooLarge:
		return "请求过大"
	case CodeUnsupportedVersion:
		return "协议版本不受支持"
	case CodeMethodNotFound:
		return "未知方法"
	case CodeUnauthenticated:
		return "身份无效或已作废"
	case CodeForbidden:
		return "无权调用这个方法"
	case CodeClientPendingApproval:
		return "等待用户同意接入"
	case CodeClientRejected:
		return "用户已拒绝接入"
	case CodeClientNameTaken:
		return "名字已被占用"
	case CodeNotFound:
		return "不存在或无权查看"
	case CodeInvalidState:
		return "当前状态不允许这个操作"
	case CodeTaskNotClaimable:
		return "任务不可领取"
	case CodeTaskAlreadyClaimed:
		return "任务已被领取"
	case CodeNotEligible:
		return "没有领取资格"
	case CodeNoTaskAvailable:
		return "暂无可领取的任务"
	case CodeTaskNotHeld:
		return "未持有该任务"
	case CodeServicePaused:
		return "服务已暂停领取"
	case CodeSourcePaused:
		return "来源已暂停"
	case CodeRuleDisabled:
		return "规则已关闭"
	case CodeVersionConflict:
		return "事项已有新的变化"
	case CodeUndoExpired:
		return "撤销已过期"
	case CodeUndoConflict:
		return "事项已有新的变化，无法撤销"
	case CodeArtifactInvalid:
		return "成果文件无效"
	case CodeArtifactTooLarge:
		return "成果文件过大"
	case CodeQuotaExceeded:
		return "未提交的成果超过配额"
	case CodeSourceUnavailable:
		return "飞书未连接"
	case CodeSendFailed:
		return "发送失败"
	case CodeSendOutcomeUnknown:
		return "发送结果未知"
	case CodeRateLimited:
		return "请求过于频繁"
	case CodeStorageFull:
		return "磁盘空间不足"
	case CodeStorageUnavailable:
		return "服务处于降级模式"
	default:
		return "内部错误"
	}
}

// ExitCode 是 loopbackctl 的退出码（SPEC §7.3）。
type ExitCode int

// ExitCode 取值（SPEC §7.3）。
const (
	ExitOK          ExitCode = 0  // 成功；tasks wait 正常返回（含超时）
	ExitUsage       ExitCode = 1  // 用法错误或参数不合法（BAD_REQUEST、本地文件问题）
	ExitUnavailable ExitCode = 2  // 连不上服务，或结果未知
	ExitIdentity    ExitCode = 3  // 身份类错误
	ExitConflict    ExitCode = 4  // 冲突类错误
	ExitRetryLater  ExitCode = 5  // 稍后重试
	ExitNotFound    ExitCode = 6  // NOT_FOUND
	ExitNoTask      ExitCode = 7  // NO_TASK_AVAILABLE
	ExitCredentials ExitCode = 8  // 本地凭据无法保存
	ExitOther       ExitCode = 10 // 其他错误
)

// ExitCodeFor 返回协议错误码对应的 CLI 退出码（SPEC §7.3）。表中没有列出的码一律为 10。
func ExitCodeFor(c ErrorCode) ExitCode {
	switch c {
	case CodeBadRequest:
		return ExitUsage
	case CodeUnauthenticated, CodeClientPendingApproval, CodeClientRejected, CodeClientNameTaken, CodeForbidden:
		return ExitIdentity
	case CodeInvalidState, CodeTaskNotClaimable, CodeTaskAlreadyClaimed, CodeNotEligible, CodeTaskNotHeld,
		CodeRuleDisabled, CodeVersionConflict:
		return ExitConflict
	case CodeServicePaused, CodeSourcePaused, CodeRateLimited, CodeQuotaExceeded, CodeStorageFull:
		return ExitRetryLater
	case CodeNotFound:
		return ExitNotFound
	case CodeNoTaskAvailable:
		return ExitNoTask
	default:
		return ExitOther
	}
}
