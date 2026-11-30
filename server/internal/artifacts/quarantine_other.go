//go:build !darwin

package artifacts

import "time"

// QuarantineAttr 是 macOS 的隔离标记扩展属性名（SPEC §13.3、§17.5）。其他平台不设置。
const QuarantineAttr = "com.apple.quarantine"

func setQuarantine(string, time.Time) error { return nil }

func hasQuarantine(string) bool { return false }
