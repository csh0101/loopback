package protocol

// CredentialsFileName 是凭据文件名，位于 LOOPBACK_CONFIG_DIR（默认 ~/.config/loopback）下，权限 0600（SPEC §7.1）。
const CredentialsFileName = "credentials.json"

// CredentialsFileVersion 是凭据文件格式版本。
const CredentialsFileVersion = 1

// CredentialsFile 是 loopbackctl 凭据文件的冻结格式（SPEC §7.1，附录 E 冻结清单第 7 项）。
// 按 instances[<instance_id>][<name>] 存储，避免不同数据目录的实例互相覆盖。
// 写入 MUST 先加文件锁，写临时文件，再原子替换（由 internal/cli 实现）。
type CredentialsFile struct {
	Version   int                              `json:"version"`
	Instances map[string]map[string]Credential `json:"instances"`
}

// Credential 是一条凭据（SPEC §7.1 `{token, client_id, credential_gen}`；kind 为 P00 增补，便于区分 --agent/--source）。
type Credential struct {
	Kind          ClientKind `json:"kind"`
	Token         string     `json:"token"`
	ClientID      string     `json:"client_id"`
	CredentialGen int        `json:"credential_gen"`
}
