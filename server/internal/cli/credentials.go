package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/csh0101/loopback/server/internal/protocol"
)

func init() {
	loadCredentials = loadCredentialsImpl
	saveCredential = saveCredentialImpl
}

// 凭据文件的权限与锁文件（SPEC §7.1）。
const (
	credentialsFileMode = 0o600
	credentialsDirMode  = 0o700
	credentialsLockName = protocol.CredentialsFileName + ".lock"
)

// MsgDegraded 是降级模式下的提示（SPEC §7.1、AM-002）。
const MsgDegraded = "回环服务处于降级模式"

// ErrDegraded 表示服务处于降级模式：hello 的 instance_id 为 null 时，CLI MUST NOT 读写凭据（SPEC §7.1、AM-002）。
var ErrDegraded = errors.New(MsgDegraded)

// degradedError 带上降级原因（AM-003）：诊断 socket 的 status.degraded_reason。
type degradedError struct {
	Reason string
}

// Error 返回「回环服务处于降级模式：<原因>」（SPEC §7.1、AM-003）。
func (e *degradedError) Error() string {
	if e.Reason == "" {
		return MsgDegraded
	}
	return MsgDegraded + "：" + e.Reason
}

// Is 让 errors.Is(err, ErrDegraded) 成立，调用方按降级模式处理。
func (e *degradedError) Is(target error) bool { return target == ErrDegraded }

// CredentialsError 是凭据文件无法保存的错误（SPEC §7.1）：调用方据此以退出码 8 结束。
type CredentialsError struct {
	Path string
	Err  error
}

// Error 返回 §7.1 规定的提示文案。
func (e *CredentialsError) Error() string { return fmt.Sprintf(MsgCredentialsFail, e.Path) }

// Unwrap 返回底层原因。
func (e *CredentialsError) Unwrap() error { return e.Err }

// credentialsWriteMu 让同一进程内的并发写入排队，跨进程由文件锁负责（SPEC §7.1）。
var credentialsWriteMu sync.Mutex

// credentialsPath 返回 <configDir>/credentials.json（SPEC §7.1）。
func credentialsPath(configDir string) string {
	return filepath.Join(configDir, protocol.CredentialsFileName)
}

// emptyCredentials 返回空凭据文件。
func emptyCredentials() *protocol.CredentialsFile {
	return &protocol.CredentialsFile{
		Version:   protocol.CredentialsFileVersion,
		Instances: map[string]map[string]protocol.Credential{},
	}
}

// LoadCredentials 读取 <configDir>/credentials.json；文件不存在时返回空文件（SPEC §7.1）。
// 格式错误时返回可读的本地错误，调用方按本地文件问题处理。
func loadCredentialsImpl(configDir string) (*protocol.CredentialsFile, error) {
	if configDir == "" {
		return nil, errors.New("未指定凭据目录")
	}
	path := credentialsPath(configDir)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return emptyCredentials(), nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取凭据文件失败：%w", err)
	}
	var file protocol.CredentialsFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("凭据文件格式无效：%w", err)
	}
	if file.Version != protocol.CredentialsFileVersion {
		return nil, fmt.Errorf("不支持的凭据文件版本 %d", file.Version)
	}
	if file.Instances == nil {
		file.Instances = map[string]map[string]protocol.Credential{}
	}
	return &file, nil
}

// saveCredentialImpl 按 <instance_id>/<name> 保存一条凭据（SPEC §7.1）：
// 先加文件锁、再读改写，写临时文件后原子替换，权限 0600。
// instance_id 为 "" 表示服务处于降级模式，此时 MUST NOT 读写凭据，返回 ErrDegraded（AM-002）。
func saveCredentialImpl(configDir, instanceID, name string, c protocol.Credential) error {
	if instanceID == "" {
		return ErrDegraded
	}
	if configDir == "" {
		return &CredentialsError{Path: protocol.CredentialsFileName, Err: errors.New("未指定凭据目录")}
	}
	path := credentialsPath(configDir)
	if name == "" {
		return &CredentialsError{Path: path, Err: errors.New("凭据名不能为空")}
	}
	if err := os.MkdirAll(configDir, credentialsDirMode); err != nil {
		return &CredentialsError{Path: path, Err: err}
	}

	credentialsWriteMu.Lock()
	defer credentialsWriteMu.Unlock()

	unlock, err := lockCredentials(configDir)
	if err != nil {
		return &CredentialsError{Path: path, Err: err}
	}
	defer unlock()

	file, err := loadCredentialsImpl(configDir)
	if err != nil {
		return &CredentialsError{Path: path, Err: err}
	}
	if file.Instances[instanceID] == nil {
		file.Instances[instanceID] = map[string]protocol.Credential{}
	}
	file.Instances[instanceID][name] = c
	file.Version = protocol.CredentialsFileVersion

	if err := writeCredentialsAtomic(configDir, path, file); err != nil {
		return &CredentialsError{Path: path, Err: err}
	}
	return nil
}

// writeCredentialsAtomic 写临时文件后原子替换（SPEC §7.1）。
func writeCredentialsAtomic(configDir, path string, file *protocol.CredentialsFile) error {
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(configDir, ".credentials-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(credentialsFileMode); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// lockCredentials 给凭据文件加排他锁（SPEC §7.1）。锁文件常驻，权限 0600。
func lockCredentials(configDir string) (func(), error) {
	lockPath := filepath.Join(configDir, credentialsLockName)
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, credentialsFileMode)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}
