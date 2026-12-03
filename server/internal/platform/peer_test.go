//go:build darwin

package platform

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

// P-13 的平台部分：可执行文件 → bundle → CFBundleIdentifier（SPEC §6.3）。

func TestP13_BundleOfExecutable(t *testing.T) {
	cases := map[string]string{
		"/Applications/Loopback.app/Contents/MacOS/Loopback":        "/Applications/Loopback.app",
		"/Applications/Loopback.app/Contents/MacOS/sub/Loopback":    "",
		"/Applications/Loopback.app/Contents/Resources/loopbackd":   "",
		"/Applications/Loopback/Contents/MacOS/Loopback":            "",
		"/usr/local/bin/loopbackctl":                                "",
		"/.app/Contents/MacOS/x":                                    "",
		"/A.app/Contents/Library/LoginItems/H.app/Contents/MacOS/H": "/A.app/Contents/Library/LoginItems/H.app",
		"": "",
	}
	for exe, want := range cases {
		if got := BundleOfExecutable(exe); got != want {
			t.Errorf("BundleOfExecutable(%q) = %q, want %q", exe, got, want)
		}
	}
}

func TestP13_PlistString(t *testing.T) {
	for file, want := range map[string]string{
		"Info.xml.plist":    "dev.loopback.app",
		"Info.binary.plist": "dev.loopback.app",
		"Info.utf16.plist":  "dev.loopback.app.工具",
	} {
		data, err := os.ReadFile(filepath.Join("testdata", "P02", file))
		if err != nil {
			t.Fatal(err)
		}
		got, err := PlistString(data, "CFBundleIdentifier")
		if err != nil || got != want {
			t.Errorf("%s: %q, %v; want %q", file, got, err, want)
		}
		if got, err := PlistString(data, "Missing"); err != nil || got != "" {
			t.Errorf("%s missing key: %q %v", file, got, err)
		}
		if got, err := PlistString(data, "LSUIElement"); err != nil || got != "" {
			t.Errorf("%s non-string value: %q %v", file, got, err)
		}
	}
	// 损坏的输入不得 panic。
	bin, _ := os.ReadFile(filepath.Join("testdata", "P02", "Info.binary.plist"))
	for i := 0; i < len(bin); i++ {
		mut := append([]byte(nil), bin...)
		mut[i] ^= 0xFF
		_, _ = PlistString(mut, "CFBundleIdentifier")
		_, _ = PlistString(mut[:i], "CFBundleIdentifier")
	}
	if _, err := PlistString([]byte("not a plist"), "CFBundleIdentifier"); err == nil {
		t.Errorf("garbage accepted")
	}
}

func TestP13_BundleIDOfExecutable(t *testing.T) {
	dir := t.TempDir()
	app := filepath.Join(dir, "Loopback.app")
	exe := filepath.Join(app, "Contents", "MacOS", "Loopback")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	plist, _ := os.ReadFile(filepath.Join("testdata", "P02", "Info.binary.plist"))
	if err := os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), plist, 0o644); err != nil {
		t.Fatal(err)
	}
	if id, err := BundleIDOfExecutable(exe); err != nil || id != "dev.loopback.app" {
		t.Fatalf("bundle id = %q, %v", id, err)
	}
	// 通过符号链接启动：按真实路径判断。
	link := filepath.Join(dir, "loopback-link")
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	if id, err := BundleIDOfExecutable(link); err != nil || id != "dev.loopback.app" {
		t.Fatalf("via symlink = %q, %v", id, err)
	}
	// 不在 .app 里：空串。
	if id, err := BundleIDOfExecutable(filepath.Join(dir, "plain")); err != nil || id != "" {
		t.Fatalf("plain = %q, %v", id, err)
	}
	// 本测试进程不在任何 .app 里。
	if id, err := (SystemPeerVerifier{}).BundleID(int32(os.Getpid())); err != nil || id != "" {
		t.Fatalf("self bundle = %q, %v", id, err)
	}
	self, _ := os.Executable()
	if p, err := ExecutablePath(int32(os.Getpid())); err != nil || filepath.Base(p) != filepath.Base(self) {
		t.Fatalf("ExecutablePath = %q, %v (self %q)", p, err, self)
	}
}

// P-09 的平台部分：真实的 getpeereid、LOCAL_PEERPID 与客户端 VerifyServer。
func TestP09_SystemPeerAndVerifyServer(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "lbp02p-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "s"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan *net.UnixConn, 1)
	go func() {
		c, _ := ln.AcceptUnix()
		accepted <- c
	}()
	c, err := net.DialUnix("unix", nil, ln.Addr().(*net.UnixAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	srv := <-accepted
	defer srv.Close()
	for _, conn := range []*net.UnixConn{c, srv} {
		info, err := SystemPeerVerifier{}.Peer(conn)
		if err != nil || info.UID != SelfUID() || info.PID != int32(os.Getpid()) {
			t.Fatalf("peer = %+v, %v", info, err)
		}
	}
	if id, err := (SystemPeerVerifier{}).ConnectionBundleID(srv, int32(os.Getpid())); err != nil || id != "" {
		t.Fatalf("self audit identity = %q, %v", id, err)
	}
	if err := VerifyServer(c, nil, SelfUID()); err != nil {
		t.Fatalf("VerifyServer: %v", err)
	}
	if err := VerifyServer(c, nil, SelfUID()+1); err == nil {
		t.Fatalf("uid mismatch accepted")
	} else if se, ok := err.(*ServerIdentityError); !ok || se.Got != SelfUID() {
		t.Fatalf("error = %#v", err)
	}
	if _, err := c.Write([]byte("x")); err == nil {
		t.Fatalf("conn not closed after mismatch")
	}
}
