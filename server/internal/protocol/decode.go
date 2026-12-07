package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
)

// DecodeWire decodes a §6.4–6.6 payload using exact, case-sensitive keys.
// Missing and null have different meanings. Unknown fields are ignored (§6.2).
func DecodeWire(raw []byte, dst any) error {
	target := reflect.ValueOf(dst)
	if target.Kind() != reflect.Pointer || target.IsNil() {
		return fmt.Errorf("protocol: decode needs a pointer")
	}
	value := reflect.New(target.Elem().Type()).Elem()
	if err := decodeValue(bytes.TrimSpace(raw), value, "params"); err != nil {
		return err
	}
	if r, ok := value.Addr().Interface().(*Response); ok {
		if r.OK != (r.Result != nil) || r.OK == (r.Error != nil) {
			return BadRequest("ok", "结果与错误信封不一致")
		}
	}
	target.Elem().Set(value)
	return nil
}

func decodeValue(raw []byte, value reflect.Value, path string) error {
	if bytes.Equal(raw, []byte("null")) {
		return BadRequest(path, "字段不能为 null")
	}
	if value.Kind() == reflect.Pointer {
		value.Set(reflect.New(value.Type().Elem()))
		return decodeValue(raw, value.Elem(), path)
	}
	if value.Addr().Type().Implements(reflect.TypeFor[json.Unmarshaler]()) || value.Type() == reflect.TypeFor[json.RawMessage]() {
		if err := json.Unmarshal(raw, value.Addr().Interface()); err != nil {
			return BadRequest(path, "字段格式不正确")
		}
		return nil
	}
	switch value.Kind() {
	case reflect.Struct:
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return BadRequest(path, "需要对象")
		}
		return decodeFields(fields, value, path)
	case reflect.Slice:
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return BadRequest(path, "需要数组")
		}
		value.Set(reflect.MakeSlice(value.Type(), len(items), len(items)))
		for i, item := range items {
			if err := decodeValue(item, value.Index(i), fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	default:
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		// Unmarshal rejects trailing content as well as malformed primitives.
		if !json.Valid(raw) || d.Decode(value.Addr().Interface()) != nil {
			return BadRequest(path, "字段格式不正确")
		}
	}
	if allowed, ok := wireEnums[value.Type()]; ok && !slices.Contains(allowed, value.String()) {
		return BadRequest(path, "枚举值无效")
	}
	return nil
}

func enumStrings[T ~string](values ...T) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = string(v)
	}
	return out
}

func decodeFields(fields map[string]json.RawMessage, obj reflect.Value, path string) error {
	for i := 0; i < obj.NumField(); i++ {
		field := obj.Type().Field(i)
		value := obj.Field(i)
		if field.Anonymous {
			if err := decodeFields(fields, value, path); err != nil {
				return err
			}
			continue
		}
		name, option, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		raw, present := fields[name]
		if !present && option == "omitempty" {
			continue
		}
		key := name
		if path != "params" {
			key = path + "." + name
		}
		if !present {
			return BadRequest(key, "缺少必填字段")
		}
		if bytes.Equal(raw, []byte("null")) {
			if field.Type == reflect.TypeFor[NullableField[string]]() {
				value.Set(reflect.ValueOf(Null[string]()))
				continue
			}
			if option != "omitempty" && field.Type.Kind() == reflect.Pointer && field.Tag.Get("wire") != "nonnull" {
				continue
			}
		}
		if err := decodeValue(raw, value, key); err != nil {
			return err
		}
		if field.Name == "RequestID" && obj.Type() == reflect.TypeFor[MutationParams]() {
			if n := utf8.RuneCountInString(value.String()); n == 0 || n > 64 {
				return BadRequest(key, "request_id 长度应为 1–64")
			}
		}
	}
	return nil
}

var wireEnums = map[reflect.Type][]string{
	reflect.TypeFor[PushKind]():        enumStrings(PushKindTask, PushKindSelf, PushKindWait),
	reflect.TypeFor[ReportStatus]():    enumStrings(ReportStatusOK, ReportStatusAuthFailed, ReportStatusError),
	reflect.TypeFor[SourceViewType]():  enumStrings(SourceViewTypeManual, SourceViewTypeCLI, SourceViewTypeFeishu, SourceViewTypeFolo),
	reflect.TypeFor[ClientViewState](): enumStrings(ClientViewStatePending, ClientViewStateApproved, ClientViewStateRejected, ClientViewStateExpired),
	reflect.TypeFor[Kind]():            enumStrings(KindTask, KindSelf, KindWait, KindAlert),
	reflect.TypeFor[State]():           enumStrings(AllStates...),
	reflect.TypeFor[Group]():           enumStrings(GroupNeed, GroupPending, GroupRunning, GroupLater, GroupDone, GroupHidden),
	reflect.TypeFor[Trust]():           enumStrings(TrustOwner, TrustThirdParty, TrustAgent),
	reflect.TypeFor[ContentTrust]():    enumStrings(ContentTrustOwner, ContentTrustThirdParty),
	reflect.TypeFor[SourceType]():      enumStrings(SourceTypeManual, SourceTypeCLI, SourceTypeFeishu, SourceTypeAgent, SourceTypeFolo),
	reflect.TypeFor[SnoozeOption]():    enumStrings(Snooze10m, Snooze1h, SnoozeTonight, SnoozeTomorrow),
	reflect.TypeFor[AlertCode]():       enumStrings(AlertSourceAuth, AlertSourceError, AlertClientApproval),
	reflect.TypeFor[StepStatus]():      enumStrings(StepTodo, StepDoing, StepDone),
	reflect.TypeFor[OpenPolicy]():      enumStrings(OpenPreview, OpenRevealOnly),
	reflect.TypeFor[ResumeTemplate]():  enumStrings(ResumeCindy, ResumeClaudeCode, ResumeCodex),
	reflect.TypeFor[CloseReason]():     enumStrings(CloseAccepted, CloseDismissed),
	reflect.TypeFor[ClientKind]():      enumStrings(ClientAgent, ClientSource),
	reflect.TypeFor[ClientState]():     enumStrings(ClientPending, ClientApproved, ClientRejected, ClientRemoved, ClientExpired),
	reflect.TypeFor[ServiceMode]():     enumStrings(ModeNormal, ModeDegraded),
	reflect.TypeFor[LeaseEndReason]():  enumStrings(LeaseSubmitted, LeaseReleased, LeaseUserReleased, LeaseDismissed, LeaseTakenOver, LeaseClientRemoved, LeaseReissued, LeaseUnknown),
	reflect.TypeFor[UntrustedField]():  enumStrings(UntrustedTitle, UntrustedSummary, UntrustedSenderLabel, UntrustedResearchSources),
	reflect.TypeFor[TimelineType]():    enumStrings(AllTimelineTypes...),
	reflect.TypeFor[TaskScope]():       enumStrings(ScopeClaimable, ScopeMine, ScopeAll),
	reflect.TypeFor[WaitReason]():      enumStrings(WaitClaimable, WaitRework, WaitAnswered, WaitRejected, WaitAccepted, WaitUserReleased, WaitDismissed, WaitTakenOver, WaitClientRemoved, WaitRestored, WaitTimeout),
	reflect.TypeFor[AssignToKind]():    enumStrings(AssignToSelf, AssignToAgent, AssignToPool),
}
