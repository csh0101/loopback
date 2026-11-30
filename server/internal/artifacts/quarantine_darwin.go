//go:build darwin

package artifacts

import (
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// QuarantineAttr 是 macOS 的隔离标记扩展属性名（SPEC §13.3、§17.5）。
const QuarantineAttr = "com.apple.quarantine"

// setQuarantine 给文件加上 com.apple.quarantine（§13.3）。必须在 chmod 0400 之前调用。
func setQuarantine(path string, now time.Time) error {
	val := fmt.Sprintf("0081;%08x;Loopback;", now.Unix())
	return unix.Setxattr(path, QuarantineAttr, []byte(val), 0)
}

// hasQuarantine 报告文件是否带隔离标记（测试与对账用）。
func hasQuarantine(path string) bool {
	buf := make([]byte, 256)
	n, err := unix.Getxattr(path, QuarantineAttr, buf)
	return err == nil && n > 0
}
