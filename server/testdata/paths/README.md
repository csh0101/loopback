# P-12 路径对照

在此目录的第一层逐个读取 `*.json`。每份文件给出输入 `env`（仅这些环境变量有效）、`home` 和十进制 `uid`。在内存中解析路径，无需访问这些路径。成功时逐字段比较 `expect`；失败时比较 `expect_error` 中的配置键。

路径按 POSIX 规则做词法清理，不解析符号链接。长度以 UTF-8 字节计。对清理后的 data_dir 原始 UTF-8 字节做 SHA-256，取前四字节的小写十六进制。Swift 可用 `Array(path.utf8)` 比较路径结果以区分 NFC 和 NFD。

单独读取 `socket_dir/*.json`，在每例的独立临时父目录下布置目标。缺少 `expect_error` 表示成功。所有权限值均为八进制。

| setup | 临时目标 |
|---|---|
| missing | 不预建；成功后检查新目录属主和 0700 |
| mode_NNNN | 自有目录，chmod 到 NNNN（包括特殊权限位） |
| owner_mismatch | 自有 0700 目录，校验时预期 uid 传实际 uid + 1 |
| symlink / dangling_symlink | 指向自有 0700 目录 / 不存在的目标 |
| file | 自有 0600 普通文件 |
