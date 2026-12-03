package config

// SocketDirCase 是 server/testdata/paths/socket_dir/*.json 金样例的格式（P-12，SPEC §14.1 回退目录校验）。
// PathCase 只描述纯字符串的路径解析；回退目录的 lstat 校验需要先在文件系统里布置现场，所以单独成一组样例，
// Swift 端（P06）用同一组样例对照。
//
// 测试方在一个临时父目录里按 Setup 布置名为 "d" 的目标，然后对它执行 CheckSocketDir（Swift 端用等价的校验）：
//
//	missing           目标不存在（校验时以 0700 创建，之后权限必须是 0700）
//	mode_NNNN         以本用户创建目录，权限设为八进制 NNNN（如 mode_0700、mode_0755、mode_1700）
//	owner_mismatch    以本用户创建 0700 目录，校验时传入的 uid 为当前 uid+1（模拟属主是别的用户）
//	symlink           目标是指向本用户 0700 目录的符号链接
//	dangling_symlink  目标是指向不存在路径的符号链接
//	file              目标是 0600 的普通文件
//
// ExpectError 为空表示校验通过，否则是期望的 ConfigError.Key（固定为 paths.socket）。
type SocketDirCase struct {
	Name        string `json:"name"`
	Setup       string `json:"setup"`
	Note        string `json:"note,omitempty"`
	ExpectError string `json:"expect_error,omitempty"`
}
