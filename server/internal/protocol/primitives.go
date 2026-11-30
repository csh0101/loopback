package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// TimeLayout 是协议时间的序列化格式：UTC、毫秒精度（SPEC §4.2）。
const TimeLayout = "2006-01-02T15:04:05.000Z07:00"

// Time 是协议里的时间（SPEC §6.4 `type Time = string`，§4.2）。
// 序列化为 UTC RFC 3339 毫秒字符串；可空字段用 *Time。
type Time struct{ time.Time }

// NewTime 把 t 规范为 UTC 并截断到毫秒（SPEC §4.2）。
func NewTime(t time.Time) Time { return Time{t.UTC().Truncate(time.Millisecond)} }

// TimePtr 返回 NewTime(t) 的指针，方便填写可空时间字段（SPEC §6.4）。
func TimePtr(t time.Time) *Time { v := NewTime(t); return &v }

// String 返回协议格式（SPEC §4.2）。
func (t Time) String() string { return t.UTC().Format(TimeLayout) }

// MarshalJSON 实现 SPEC §4.2 的时间格式。
func (t Time) MarshalJSON() ([]byte, error) {
	return []byte(`"` + t.String() + `"`), nil
}

// UnmarshalJSON 接受任意 RFC 3339 时间并规范为 UTC 毫秒（SPEC §4.2）。null 不合法。
func (t *Time) UnmarshalJSON(b []byte) error {
	if bytes.Equal(b, []byte("null")) {
		return errors.New("protocol: time must not be null")
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("protocol: time must be a string: %w", err)
	}
	v, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return fmt.Errorf("protocol: bad time %q: %w", s, err)
	}
	*t = NewTime(v)
	return nil
}

// List 是必填数组（SPEC §6.4 中不带 `?`、不带 `| null` 的 `T[]`）。nil 序列化为 []。
type List[T any] []T

// MarshalJSON 保证必填数组永远不是 null（SPEC §6.4）。
func (l List[T]) MarshalJSON() ([]byte, error) {
	if l == nil {
		return []byte("[]"), nil
	}
	return json.Marshal([]T(l))
}

// Object 是必填的自由 JSON 对象（SPEC §6.4 `object`，例如 SourceView.config）。nil 序列化为 {}。
type Object map[string]any

// MarshalJSON 保证必填对象永远不是 null（SPEC §6.4）。
func (o Object) MarshalJSON() ([]byte, error) {
	if o == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(map[string]any(o))
}

// NullableField 是“必填但可为 null”且需要区分缺省的字段（SPEC §6.4 `T | null`，例如 items.assign 的 client_id）。
// Present 表示 JSON 里出现了这个键（包括值为 null）；Value 为 nil 表示 null。序列化时 nil 输出 null。
type NullableField[T any] struct {
	Present bool
	Value   *T
}

// Null 返回出现且为 null 的字段。
func Null[T any]() NullableField[T] { return NullableField[T]{Present: true} }

// Some 返回出现且有值的字段。
func Some[T any](v T) NullableField[T] { return NullableField[T]{Present: true, Value: &v} }

// MarshalJSON 实现 json.Marshaler。
func (f NullableField[T]) MarshalJSON() ([]byte, error) {
	if f.Value == nil {
		return []byte("null"), nil
	}
	return json.Marshal(*f.Value)
}

// UnmarshalJSON 实现 json.Unmarshaler；只要键出现就会被调用（包括 null）。
func (f *NullableField[T]) UnmarshalJSON(b []byte) error {
	f.Present = true
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		f.Value = nil
		return nil
	}
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	f.Value = &v
	return nil
}

// Ptr 返回 v 的指针，方便填写可空、可选字段。
func Ptr[T any](v T) *T { return &v }

// ItemIDPrefix 是事项编号的规范前缀（SPEC §4.2）。
const ItemIDPrefix = "task_"

// FormatItemID 返回事项编号的规范形式：`task_` + 至少 3 位、左补零的序号（SPEC §4.1.1、§4.2）。
func FormatItemID(seq int64) string { return fmt.Sprintf("%s%03d", ItemIDPrefix, seq) }

// ParseItemID 接受 `task_7`、`task_007`、`7` 三种写法，返回序号（SPEC §4.2）。
func ParseItemID(s string) (int64, error) {
	d := strings.TrimPrefix(s, ItemIDPrefix)
	if d == "" || len(d) > 18 {
		return 0, fmt.Errorf("protocol: bad item id %q", s)
	}
	for _, c := range d {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("protocol: bad item id %q", s)
		}
	}
	n, err := strconv.ParseInt(d, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("protocol: bad item id %q", s)
	}
	return n, nil
}

// NormalizeItemID 把三种写法统一为规范形式（SPEC §4.2）。
func NormalizeItemID(s string) (string, error) {
	n, err := ParseItemID(s)
	if err != nil {
		return "", err
	}
	return FormatItemID(n), nil
}
