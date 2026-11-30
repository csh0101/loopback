package platform

import (
	"context"
	"errors"
	"net"
	"time"
)

// ErrNotImplemented 是第 0b 波骨架占位。
var ErrNotImplemented = errors.New("platform: not implemented")

// ---- 对端校验（SPEC §6.1、§6.3、P-09、P-13） ----

// PeerInfo 是 Unix socket 对端的身份。
type PeerInfo struct {
	UID uint32 // getpeereid
	PID int32  // LOCAL_PEERPID
}

// PeerVerifier 取对端身份与可执行文件所属 bundle。测试注入假实现（P-09、P-13）。
type PeerVerifier interface {
	// Peer 返回连接对端的 uid 与 pid。
	Peer(conn *net.UnixConn) (PeerInfo, error)
	// BundleID 返回 pid 的可执行文件所在 `.app/Contents/MacOS/` 对应 bundle 的 CFBundleIdentifier；
	// 不在 .app 里时返回空串和 nil 错误。
	BundleID(pid int32) (string, error)
}

// 构造变量：peer.go（P02）在 init() 里替换。
var (
	peerOf     = func(conn *net.UnixConn) (PeerInfo, error) { return PeerInfo{}, ErrNotImplemented }
	bundleIDOf = func(pid int32) (string, error) { return "", ErrNotImplemented }
)

// SystemPeerVerifier 是真实实现（getpeereid、LOCAL_PEERPID、proc_pidpath、Info.plist）。
type SystemPeerVerifier struct{}

// Peer 实现 PeerVerifier。
func (SystemPeerVerifier) Peer(conn *net.UnixConn) (PeerInfo, error) { return peerOf(conn) }

// BundleID 实现 PeerVerifier。
func (SystemPeerVerifier) BundleID(pid int32) (string, error) { return bundleIDOf(pid) }

// ---- 单实例锁（SPEC §16 F7、§18.1、D-08） ----

// Lock 是持有中的文件锁。
type Lock interface{ Release() error }

// tryLock 由 flock.go（P04）在 init() 里替换。
var tryLock = func(path string) (Lock, bool, error) { return nil, false, ErrNotImplemented }

// TryLock 对 path（<data_dir>/loopbackd.lock）加非阻塞 flock。acquired=false 表示已有实例持锁。
func TryLock(path string) (lock Lock, acquired bool, err error) { return tryLock(path) }

// ---- 密钥存取（SPEC §9.4.1、§17.4、AM-001） ----

// KeychainServiceFeishu 是飞书 App Secret 在登录钥匙串里的服务名（§9.4.1）。
const KeychainServiceFeishu = "dev.loopback.feishu"

// SecurityTimeout 是每次调用 /usr/bin/security 的超时（§9.4.1）。
const SecurityTimeout = 15 * time.Second

// 密钥错误。ErrSecretUnavailable 对应来源状态 secret_unavailable（§9.4.1、§16 F24）。
var (
	ErrSecretNotFound    = errors.New("platform: secret not found")
	ErrSecretUnavailable = errors.New("platform: secret unavailable")
)

// SecretStore 存取密钥。只由 loopbackd 使用；值 MUST NOT 进日志、数据库、导出或错误信息（§9.4.1）。
type SecretStore interface {
	Get(ctx context.Context, account string) (string, error)
	Set(ctx context.Context, account, value string) error
	Delete(ctx context.Context, account string) error
}

// SecretOptions 是密钥存储的参数（§9.4.1）。
type SecretOptions struct {
	Service string // 钥匙串服务名，默认 KeychainServiceFeishu
	// FallbackDir 是 security 调用失败时的退路目录 <data_dir>/secrets（0700，文件 0600）。
	FallbackDir string
	// OnFallback 在改用文件退路时调用，用于记活动记录（§9.4.1）。
	OnFallback func(reason string)
}

// newSecretStore 由 secrets.go（P16）在 init() 里替换。
var newSecretStore = func(opts SecretOptions) SecretStore { return stubSecrets{} }

// NewSecretStore 返回经 /usr/bin/security 访问登录钥匙串、失败时退回 0600 文件的密钥存储（§9.4.1）。
func NewSecretStore(opts SecretOptions) SecretStore { return newSecretStore(opts) }

type stubSecrets struct{}

func (stubSecrets) Get(context.Context, string) (string, error) { return "", ErrNotImplemented }
func (stubSecrets) Set(context.Context, string, string) error   { return ErrNotImplemented }
func (stubSecrets) Delete(context.Context, string) error        { return ErrNotImplemented }
