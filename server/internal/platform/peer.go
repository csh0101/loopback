//go:build darwin

package platform

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/unix"
)

// 对端校验（SPEC §6.1、§6.3、§17.2）：服务端用 getpeereid（LOCAL_PEERCRED）校验对端 uid，
// 经 LOCAL_PEERPID 取对端 pid，再按内核 vnode 取可执行文件路径、读 bundle 的 Info.plist；
// 客户端用 VerifyServer 校验服务端 uid。

func init() {
	peerOf = systemPeer
	bundleIDOf = systemBundleID
}

// systemPeer 返回 Unix socket 对端的 uid（getpeereid 的等价实现 LOCAL_PEERCRED）与 pid（LOCAL_PEERPID）。
func systemPeer(conn *net.UnixConn) (PeerInfo, error) {
	if conn == nil {
		return PeerInfo{}, errors.New("platform: nil conn")
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return PeerInfo{}, err
	}
	var info PeerInfo
	var opErr error
	if err := raw.Control(func(fd uintptr) {
		cred, err := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		if err != nil {
			opErr = fmt.Errorf("platform: LOCAL_PEERCRED: %w", err)
			return
		}
		pid, err := unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
		if err != nil {
			opErr = fmt.Errorf("platform: LOCAL_PEERPID: %w", err)
			return
		}
		info = PeerInfo{UID: cred.Uid, PID: int32(pid)}
	}); err != nil {
		return PeerInfo{}, err
	}
	return info, opErr
}

// procInfo reads Darwin proc_pidinfo data without cgo (SPEC §6.3).
func procInfo(pid int32, flavor uintptr, buf []byte) error {
	if pid <= 0 {
		return errors.New("platform: invalid pid")
	}
	const procInfoCallPIDInfo = 2
	_, _, errno := syscall.Syscall6(unix.SYS_PROC_INFO, procInfoCallPIDInfo, uintptr(pid), flavor, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if errno != 0 {
		return errno
	}

	return nil
}

// ExecutablePath returns the kernel vnode path of the executable (SPEC §6.3).
func ExecutablePath(pid int32) (string, error) {
	const procPIDPathInfo = 11
	var buf [4096]byte
	if err := procInfo(pid, procPIDPathInfo, buf[:]); err != nil {
		return "", err
	}
	path := unix.ByteSliceToString(buf[:])
	if !filepath.IsAbs(path) {
		return "", errors.New("platform: missing executable path")
	}
	return path, nil
}

// ConnectionBundleID binds the executable lookup to the socket's audit-token
// PID generation. An exec or reused PID invalidates that generation (§6.3).
func (SystemPeerVerifier) ConnectionBundleID(conn *net.UnixConn, pid int32) (string, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return "", err
	}
	var token [8]uint32
	size := uint32(32)
	var opErr syscall.Errno
	err = raw.Control(func(fd uintptr) {
		_, _, opErr = syscall.Syscall6(unix.SYS_GETSOCKOPT, fd, unix.SOL_LOCAL, unix.LOCAL_PEERTOKEN, uintptr(unsafe.Pointer(&token[0])), uintptr(unsafe.Pointer(&size)), 0)
	})
	if err != nil {
		return "", err
	}
	if opErr != 0 {
		return "", opErr
	}
	if size != 32 || int32(token[5]) != pid {
		return "", errors.New("platform: invalid peer audit token")
	}
	id, err := systemBundleID(pid)
	if err != nil {
		return id, err
	}
	// proc_uniqidentifierinfo.p_idversion follows uuid and two uint64s.
	const procPIDUniqueIdentifierInfo = 17
	var ident [56]byte
	if err := procInfo(pid, procPIDUniqueIdentifierInfo, ident[:]); err != nil {
		return "", err
	}
	if binary.NativeEndian.Uint32(ident[32:36]) != token[7] {
		return "", errors.New("platform: peer process changed")
	}
	return id, nil
}

func systemBundleID(pid int32) (string, error) {
	exe, err := ExecutablePath(pid)
	if err != nil {
		return "", err
	}
	return BundleIDOfExecutable(exe)
}

// ErrServerIdentity 表示服务端 uid 与本进程 uid 不同（SPEC §6.1：客户端报告「回环服务身份异常」）。
var ErrServerIdentity = errors.New("回环服务身份异常")

// ServerIdentityError 是 VerifyServer 发现服务端 uid 不符时的错误，errors.Is(err, ErrServerIdentity) 为真。
type ServerIdentityError struct {
	Want, Got uint32
}

// Error 实现 error 接口。文案即 SPEC §6.1 规定的提示。
func (e *ServerIdentityError) Error() string { return ErrServerIdentity.Error() }

// Unwrap 让 errors.Is 认出 ErrServerIdentity。
func (e *ServerIdentityError) Unwrap() error { return ErrServerIdentity }

// VerifyServer 是客户端连接后的服务端身份校验（SPEC §6.1、§17.2、P-09）：用 pv 取对端 uid，
// 与 selfUID 不同或取不到时关闭 conn 并返回错误；uid 不符时错误满足 errors.Is(err, ErrServerIdentity)。
// 生产代码传 SystemPeerVerifier{} 与 uint32(os.Getuid())；测试注入假实现。
func VerifyServer(conn *net.UnixConn, pv PeerVerifier, selfUID uint32) error {
	if pv == nil {
		pv = SystemPeerVerifier{}
	}
	info, err := pv.Peer(conn)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("platform: 无法确认回环服务身份: %w", err)
	}
	if info.UID != selfUID {
		_ = conn.Close()
		return &ServerIdentityError{Want: selfUID, Got: info.UID}
	}
	return nil
}

// SelfUID 返回本进程的 uid（SPEC §6.1 双向 uid 校验的比较基准）。
func SelfUID() uint32 { return uint32(os.Getuid()) }

// BundleOfExecutable 返回可执行文件所在的 bundle 目录：exe 必须直接位于 `<X>.app/Contents/MacOS/` 下
// （SPEC §6.3 UI 身份第 2 条）。路径先解析符号链接；不在 .app 里时返回空串。
func BundleOfExecutable(exe string) string {
	if exe == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	exe = filepath.Clean(exe)
	macOS := filepath.Dir(exe)
	contents := filepath.Dir(macOS)
	bundle := filepath.Dir(contents)
	if filepath.Base(macOS) != "MacOS" || filepath.Base(contents) != "Contents" ||
		!strings.HasSuffix(bundle, ".app") || filepath.Base(bundle) == ".app" {
		return ""
	}
	return bundle
}

// BundleIDOfExecutable 返回 exe 所在 bundle 的 CFBundleIdentifier（SPEC §6.3）：
// 不在 `.app/Contents/MacOS/` 下时返回空串和 nil；Info.plist 读不到或不合法时返回错误。
func BundleIDOfExecutable(exe string) (string, error) {
	if !filepath.IsAbs(exe) {
		return "", nil
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", nil
	}
	bundle := BundleOfExecutable(resolved)
	if bundle == "" {
		return "", nil
	}
	data, err := readLimited(filepath.Join(bundle, "Contents", "Info.plist"), 1<<20)
	if err != nil {
		return "", err
	}
	return PlistString(data, "CFBundleIdentifier")
}

func readLimited(path string, max int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, ErrPlist
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, errors.New("platform: Info.plist 过大")
	}
	return data, nil
}

// ErrPlist 表示 Info.plist 无法解析（SPEC §6.3 bundle 校验失败时按匿名处理）。
var ErrPlist = errors.New("platform: invalid plist")

// PlistString 从 XML 或二进制（bplist00）格式的 plist 顶层字典里取字符串键 key（SPEC §6.3 CFBundleIdentifier）。
// 键不存在或值不是字符串时返回空串和 nil。
func PlistString(data []byte, key string) (string, error) {
	if bytes.HasPrefix(data, []byte("bplist00")) {
		return bplistString(data, key)
	}
	return xmlPlistString(data, key)
}

func xmlPlistString(data []byte, key string) (string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	depth := 0
	root, dict, matched, pending, seen := false, false, false, false, false
	var result string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			if !root || !dict || depth != 0 || pending {
				return "", ErrPlist
			}
			return result, nil
		}
		if err != nil {
			return "", ErrPlist
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch depth {
			case 1:
				if root || t.Name.Local != "plist" {
					return "", ErrPlist
				}
				root = true
			case 2:
				if dict || t.Name.Local != "dict" {
					return "", ErrPlist
				}
				dict = true
			case 3:
				if !pending {
					var k string
					if t.Name.Local != "key" || dec.DecodeElement(&k, &t) != nil {
						return "", ErrPlist
					}
					depth--
					pending, matched = true, k == key
				} else {
					pending = false
					if matched {
						if seen {
							return "", ErrPlist
						}
						seen = true
						if t.Name.Local == "string" {
							if dec.DecodeElement(&result, &t) != nil {
								return "", ErrPlist
							}
							depth--
						}
					}
				}
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth <= 2 && len(bytes.TrimSpace(t)) != 0 {
				return "", ErrPlist
			}
		}
	}
}

// bplistString 解析 bplist00 的顶层字典（Apple CFBinaryPList 格式）。只解码键和目标值所需的对象。
func bplistString(data []byte, key string) (string, error) {
	if len(data) < 8+32 {
		return "", ErrPlist
	}
	trailer := data[len(data)-32:]
	offSize := int(trailer[6])
	refSize := int(trailer[7])
	numObjects := binary.BigEndian.Uint64(trailer[8:16])
	topObject := binary.BigEndian.Uint64(trailer[16:24])
	tableOffset := binary.BigEndian.Uint64(trailer[24:32])
	if offSize < 1 || offSize > 8 || refSize < 1 || refSize > 8 || numObjects == 0 || numObjects > uint64(len(data)) ||
		topObject >= numObjects || tableOffset >= uint64(len(data)) ||
		tableOffset+numObjects*uint64(offSize) > uint64(len(data)-32) {
		return "", ErrPlist
	}
	p := bplist{data: data, offSize: offSize, refSize: refSize, num: numObjects, table: tableOffset}
	off, err := p.offset(topObject)
	if err != nil {
		return "", err
	}
	marker := data[off]
	if marker>>4 != 0xD {
		return "", ErrPlist // top object is not a dict
	}
	count, start, err := p.length(off)
	if err != nil {
		return "", err
	}
	if count > uint64(len(data)) || start+2*count*uint64(refSize) > uint64(len(data)) {
		return "", ErrPlist
	}
	for i := uint64(0); i < count; i++ {
		kref := p.uint(data[start+i*uint64(refSize):], refSize)
		off, err := p.offset(kref)
		if err != nil {
			return "", err
		}
		n, _, err := p.length(off)
		if err != nil {
			return "", err
		}
		// ASCII bytes and UTF-16 code units each fit in len(key).
		if n > uint64(len(key)) {
			continue
		}
		k, isStr, err := p.str(kref)
		if err != nil {
			return "", err
		}
		if !isStr || k != key {
			continue
		}
		vref := p.uint(data[start+(count+i)*uint64(refSize):], refSize)
		v, isStr, err := p.str(vref)
		if err != nil || !isStr {
			return "", err
		}
		return v, nil
	}
	return "", nil
}

type bplist struct {
	data             []byte
	offSize, refSize int
	num, table       uint64
}

func (p *bplist) uint(b []byte, n int) uint64 {
	var v uint64
	for i := 0; i < n; i++ {
		v = v<<8 | uint64(b[i])
	}
	return v
}

func (p *bplist) offset(ref uint64) (uint64, error) {
	if ref >= p.num {
		return 0, ErrPlist
	}
	off := p.uint(p.data[p.table+ref*uint64(p.offSize):], p.offSize)
	if off < 8 || off >= p.table {
		return 0, ErrPlist
	}
	return off, nil
}

// length 返回对象 off 的元素个数与内容起始位置（marker 低 4 位为 0xF 时后跟一个 int 对象）。
func (p *bplist) length(off uint64) (count, start uint64, err error) {
	n := uint64(p.data[off] & 0x0F)
	start = off + 1
	if n != 0x0F {
		return n, start, nil
	}
	if start >= uint64(len(p.data)) || p.data[start]>>4 != 0x1 {
		return 0, 0, ErrPlist
	}
	size := uint64(1) << (p.data[start] & 0x0F)
	if size > 8 || start+1+size > uint64(len(p.data)) {
		return 0, 0, ErrPlist
	}
	n = p.uint(p.data[start+1:], int(size))
	return n, start + 1 + size, nil
}

// str 解码 ASCII（0x5）或 UTF-16BE（0x6）字符串对象；其他类型返回 isStr=false。
func (p *bplist) str(ref uint64) (s string, isStr bool, err error) {
	off, err := p.offset(ref)
	if err != nil {
		return "", false, err
	}
	kind := p.data[off] >> 4
	if kind != 0x5 && kind != 0x6 {
		return "", false, nil
	}
	n, start, err := p.length(off)
	if err != nil {
		return "", false, err
	}
	if kind == 0x5 {
		if n > uint64(len(p.data)) || start+n > uint64(len(p.data)) {
			return "", false, ErrPlist
		}
		return string(p.data[start : start+n]), true, nil
	}
	if n > math.MaxInt32 || start+2*n > uint64(len(p.data)) {
		return "", false, ErrPlist
	}
	u := make([]uint16, n)
	for i := range u {
		u[i] = binary.BigEndian.Uint16(p.data[start+2*uint64(i):])
	}
	return string(utf16.Decode(u)), true, nil
}
