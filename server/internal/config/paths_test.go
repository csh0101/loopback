package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const pathsGoldenDir = "../../testdata/paths"

func envFromMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func loadPathCases(t *testing.T) []PathCase {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(pathsGoldenDir, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("没有找到路径金样例")
	}
	var cases []PathCase
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		var c PathCase
		if err := dec.Decode(&c); err != nil {
			t.Fatalf("%s：%v", f, err)
		}
		if c.Name+".json" != filepath.Base(f) {
			t.Fatalf("%s：name %q 与文件名不一致", f, c.Name)
		}
		if (c.Expect == nil) == (c.ExpectError == "") {
			t.Fatalf("%s：expect 与 expect_error 必须恰好有一个", f)
		}
		cases = append(cases, c)
	}
	return cases
}

func toJSON(p Paths) PathsJSON {
	return PathsJSON{DataDir: p.DataDir, Socket: p.Socket, UIToken: p.UIToken, ConfigDir: p.ConfigDir, SocketFallback: p.SocketFallback}
}

// P-12：ResolvePaths 与 server/testdata/paths/*.json 的每个金样例一致（Swift 端用同一组样例）。
func TestP12_GoldenPaths(t *testing.T) {
	for _, c := range loadPathCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			got, err := ResolvePaths(Env{Getenv: envFromMap(c.Env), Home: c.Home, UID: c.UID})
			if c.ExpectError != "" {
				var ce *ConfigError
				if !errors.As(err, &ce) {
					t.Fatalf("期望 ConfigError(%s)，实际 %v", c.ExpectError, err)
				}
				if ce.Key != c.ExpectError {
					t.Fatalf("期望键 %s，实际 %s（%s）", c.ExpectError, ce.Key, ce.Reason)
				}
				return
			}
			if err != nil {
				t.Fatalf("意外错误：%v", err)
			}
			if g := toJSON(got); g != *c.Expect {
				t.Fatalf("结果不符\n实际 %+v\n期望 %+v", g, *c.Expect)
			}
		})
	}
}

// P-12：金样例的覆盖面（防止样例被删减）。
func TestP12_GoldenCoverage(t *testing.T) {
	var fallback, errSocket, errData, errConfig, nonASCII, exact103 int
	sockets := map[string]string{}
	for _, c := range loadPathCases(t) {
		switch c.ExpectError {
		case KeySocket:
			errSocket++
		case KeyDataDir:
			errData++
		case KeyConfigDir:
			errConfig++
		}
		for _, v := range c.Env {
			if strings.ContainsFunc(v, func(r rune) bool { return r > 127 }) {
				nonASCII++
				break
			}
		}
		if c.Expect != nil {
			if c.Expect.SocketFallback {
				fallback++
				if prev, ok := sockets[c.Expect.Socket]; ok && filepath.Clean(c.Env[EnvDataDir]) != filepath.Clean(prev) {
					t.Fatalf("两个不同的 data_dir 得到同一个回退 socket：%s", c.Expect.Socket)
				}
				sockets[c.Expect.Socket] = c.Env[EnvDataDir]
			}
			if len(c.Expect.Socket) == SocketMaxBytes {
				exact103++
			}
		}
	}
	if fallback < 3 || errSocket < 3 || errData < 2 || errConfig < 1 || nonASCII < 4 || exact103 < 2 {
		t.Fatalf("覆盖不足：fallback=%d errSocket=%d errData=%d errConfig=%d nonASCII=%d exact103=%d",
			fallback, errSocket, errData, errConfig, nonASCII, exact103)
	}
}

// P-12：长 data_dir 回退到带哈希的 /tmp 目录，两个不同的长 data_dir 得到不同的 socket。
func TestP12_LongDataDirFallback(t *testing.T) {
	long := "/Volumes/Data/" + strings.Repeat("x", 100)
	a, err := ResolvePaths(Env{Getenv: envFromMap(map[string]string{EnvDataDir: long + "/a"}), Home: "/Users/u", UID: 501})
	if err != nil {
		t.Fatal(err)
	}
	b, err := ResolvePaths(Env{Getenv: envFromMap(map[string]string{EnvDataDir: long + "/b"}), Home: "/Users/u", UID: 501})
	if err != nil {
		t.Fatal(err)
	}
	if !a.SocketFallback || !b.SocketFallback {
		t.Fatalf("长 data_dir 应回退：%+v %+v", a, b)
	}
	if a.Socket == b.Socket {
		t.Fatalf("不同 data_dir 得到同一 socket：%s", a.Socket)
	}
	for _, p := range []Paths{a, b} {
		dir := filepath.Dir(p.Socket)
		if !strings.HasPrefix(dir, "/tmp/loopback-501-") || len(filepath.Base(dir)) != len("loopback-501-")+8 ||
			filepath.Base(p.Socket) != FallbackSocketName {
			t.Fatalf("回退路径格式不对：%s", p.Socket)
		}
		if len(p.Socket) > SocketMaxBytes {
			t.Fatalf("回退 socket 仍超长：%s", p.Socket)
		}
	}
}

// P-12：显式指定的超长路径是配置错误；Load 返回 ConfigError（服务据此进入降级模式），路径仍尽量给出。
func TestP12_ExplicitLongSocketDegraded(t *testing.T) {
	dir := t.TempDir()
	sock := "/" + strings.Repeat("s", SocketMaxBytes) // 104 字节
	env := Env{Getenv: envFromMap(map[string]string{EnvDataDir: dir, EnvSocket: sock, EnvConfigDir: filepath.Join(dir, "cfg")}), UID: os.Getuid()}
	st, cerr := Load(env)
	if cerr == nil || cerr.Key != KeySocket {
		t.Fatalf("期望 paths.socket 配置错误，实际 %v", cerr)
	}
	if st.Paths.DataDir != dir || st.Paths.UIToken != filepath.Join(dir, UITokenFile) {
		t.Fatalf("降级时仍应给出 data_dir：%+v", st.Paths)
	}
	if st.RPCMaxLineBytes != Defaults().RPCMaxLineBytes {
		t.Fatal("降级时其余配置应为默认值")
	}
}

// P-12：路径含非 ASCII 字符时正常（解析、长度按 UTF-8 字节计算、实际目录可用）。
func TestP12_NonASCIIPaths(t *testing.T) {
	base := filepath.Join(t.TempDir(), "回环 数据 🔁")
	if err := os.MkdirAll(base, 0o700); err != nil {
		t.Fatal(err)
	}
	env := Env{Getenv: envFromMap(map[string]string{EnvDataDir: base, EnvConfigDir: filepath.Join(base, "配置")}), UID: os.Getuid()}
	p, err := ResolvePaths(env)
	if err != nil {
		t.Fatal(err)
	}
	if p.DataDir != base || p.ConfigDir != filepath.Join(base, "配置") {
		t.Fatalf("非 ASCII 路径解析不对：%+v", p)
	}
	if want := len(filepath.Join(base, SocketRel)) > SocketMaxBytes; p.SocketFallback != want {
		t.Fatalf("回退判断应按字节：fallback=%v want=%v len=%d", p.SocketFallback, want, len(filepath.Join(base, SocketRel)))
	}
	st, cerr := Load(env)
	if cerr != nil {
		t.Fatalf("非 ASCII 路径加载失败：%v", cerr)
	}
	if st.Paths != p {
		t.Fatalf("Load 与 ResolvePaths 不一致：%+v vs %+v", st.Paths, p)
	}
}

// setupSocketDir 按 SocketDirCase.Setup 在 parent 下布置 "d"，返回目标路径与校验时使用的 uid。
func setupSocketDir(t *testing.T, parent, setup string) (string, int) {
	t.Helper()
	target := filepath.Join(parent, "d")
	uid := os.Getuid()
	switch {
	case setup == "missing":
	case strings.HasPrefix(setup, "mode_"):
		mode, err := strconv.ParseUint(strings.TrimPrefix(setup, "mode_"), 8, 32)
		if err != nil {
			t.Fatalf("坏的 setup %q", setup)
		}
		if err := os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		fm := os.FileMode(mode & 0o777)
		if mode&0o1000 != 0 {
			fm |= os.ModeSticky
		}
		if err := os.Chmod(target, fm); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(target, 0o700) })
	case setup == "owner_mismatch":
		if err := os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		uid++
	case setup == "symlink":
		real := filepath.Join(parent, "real")
		if err := os.Mkdir(real, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, target); err != nil {
			t.Fatal(err)
		}
	case setup == "dangling_symlink":
		if err := os.Symlink(filepath.Join(parent, "nowhere"), target); err != nil {
			t.Fatal(err)
		}
	case setup == "file":
		if err := os.WriteFile(target, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("未知 setup %q", setup)
	}
	return target, uid
}

// P-12：回退目录的 lstat 校验与 server/testdata/paths/socket_dir/*.json 金样例一致。
func TestP12_GoldenSocketDir(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(pathsGoldenDir, "socket_dir", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("没有找到回退目录金样例：%v", err)
	}
	setups := map[string]bool{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		var c SocketDirCase
		if err := dec.Decode(&c); err != nil {
			t.Fatalf("%s：%v", f, err)
		}
		setups[c.Setup] = true
		t.Run(c.Name, func(t *testing.T) {
			target, uid := setupSocketDir(t, t.TempDir(), c.Setup)
			err := CheckSocketDir(target, uid)
			if c.ExpectError == "" {
				if err != nil {
					t.Fatalf("期望通过，实际 %v", err)
				}
				fi, lerr := os.Lstat(target)
				if lerr != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
					t.Fatalf("通过后目录应为 0700：%v %v", fi, lerr)
				}
				return
			}
			var ce *ConfigError
			if !errors.As(err, &ce) || ce.Key != c.ExpectError {
				t.Fatalf("期望 ConfigError(%s)，实际 %v", c.ExpectError, err)
			}
		})
	}
	for _, s := range []string{"missing", "mode_0700", "owner_mismatch", "mode_0755", "symlink"} {
		if !setups[s] {
			t.Fatalf("回退目录金样例缺少 setup %s", s)
		}
	}
}

// P-12：umask 很严时新建的回退目录仍然是 0700。
func TestP12_CheckSocketDirCreatesWith0700(t *testing.T) {
	target := filepath.Join(t.TempDir(), "d")
	if err := CheckSocketDir(target, os.Getuid()); err != nil {
		t.Fatal(err)
	}
	if err := CheckSocketDir(target, os.Getuid()); err != nil {
		t.Fatalf("已存在的合法目录再次校验应通过：%v", err)
	}
	if err := CheckSocketDir("relative/dir", os.Getuid()); err == nil {
		t.Fatal("相对路径应被拒绝")
	}
	if err := CheckSocketDir(filepath.Join(t.TempDir(), "no", "parent"), os.Getuid()); err == nil {
		t.Fatal("父目录不存在时应报错")
	}
}

// P-12：回退目录已存在但属主错、权限过宽或是符号链接时，Load 返回 paths.socket 配置错误（服务进入降级模式）；
// 目录不存在时 Load 不创建它（留给绑定 socket 时创建）。
func TestP12_BadFallbackDirDegraded(t *testing.T) {
	root := t.TempDir()
	old := fallbackRoot
	fallbackRoot = root
	t.Cleanup(func() { fallbackRoot = old })

	dataDir := filepath.Join(t.TempDir(), strings.Repeat("d", 110))
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	uid := os.Getuid()
	env := Env{Getenv: envFromMap(map[string]string{EnvDataDir: dataDir, EnvConfigDir: filepath.Join(root, "cfg")}), UID: uid}
	fb := FallbackSocketDir(filepath.Clean(dataDir), uid)

	st, cerr := Load(env)
	if cerr != nil || !st.Paths.SocketFallback || filepath.Dir(st.Paths.Socket) != fb {
		t.Fatalf("目录不存在时应正常加载并回退：%+v %v", st.Paths, cerr)
	}
	if _, err := os.Lstat(fb); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Load 不应创建回退目录：%v", err)
	}

	cases := []struct {
		name  string
		setup func()
		uid   int
	}{
		{"mode_0755", func() { must(t, os.Mkdir(fb, 0o700)); must(t, os.Chmod(fb, 0o755)) }, uid},
		{"owner_mismatch", func() { must(t, os.Mkdir(fb, 0o700)) }, uid + 1},
		{"symlink", func() {
			real := filepath.Join(root, "real")
			must(t, os.Mkdir(real, 0o700))
			must(t, os.Symlink(real, fb))
		}, uid},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_ = os.RemoveAll(fb)
			_ = os.RemoveAll(filepath.Join(root, "real"))
			c.setup()
			e := env
			e.UID = c.uid
			if c.uid != uid {
				// 换 uid 后回退目录名也变了；把布置好的目录挪到新名字下。
				nfb := FallbackSocketDir(filepath.Clean(dataDir), c.uid)
				must(t, os.Rename(fb, nfb))
				t.Cleanup(func() { _ = os.RemoveAll(nfb) })
			}
			st, cerr := Load(e)
			if cerr == nil || cerr.Key != KeySocket {
				t.Fatalf("期望 paths.socket 配置错误，实际 %v", cerr)
			}
			if st.Paths.DataDir != filepath.Clean(dataDir) {
				t.Fatalf("降级时仍应给出 data_dir：%+v", st.Paths)
			}
		})
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// ResolvePaths 不访问文件系统：data_dir 不存在也照常解析；出错时返回已能确定的路径。
func TestP12_ResolvePathsPartialOnError(t *testing.T) {
	p, err := ResolvePaths(Env{Getenv: envFromMap(map[string]string{EnvDataDir: "/nonexistent/loopback", EnvSocket: "rel.sock"}), Home: "/Users/u"})
	var ce *ConfigError
	if !errors.As(err, &ce) || ce.Key != KeySocket {
		t.Fatalf("期望 paths.socket 错误，实际 %v", err)
	}
	if p.DataDir != "/nonexistent/loopback" || p.ConfigDir != "/Users/u/.config/loopback" ||
		p.Socket != "/nonexistent/loopback/run/loopbackd.sock" || p.SocketFallback {
		t.Fatalf("应给出已确定的路径，显式 socket 不合法时 socket 用默认推导：%+v", p)
	}
	// config_dir 无法确定（没有 HOME）不影响 data_dir 与 socket 的解析，供降级模式绑定。
	p, err = ResolvePaths(Env{Getenv: envFromMap(map[string]string{EnvDataDir: "/d"})})
	if !errors.As(err, &ce) || ce.Key != KeyConfigDir {
		t.Fatalf("期望 paths.config_dir 错误，实际 %v", err)
	}
	if p.DataDir != "/d" || p.Socket != "/d/run/loopbackd.sock" || p.UIToken != "/d/ui.token" {
		t.Fatalf("config_dir 出错时其余路径仍应给出：%+v", p)
	}
	// 显式 socket 超长：报错，同时给出按长 data_dir 推导的回退 socket。
	long := "/" + strings.Repeat("l", 100)
	p, err = ResolvePaths(Env{Getenv: envFromMap(map[string]string{EnvDataDir: long, EnvSocket: "/" + strings.Repeat("s", 120)}), Home: "/Users/u", UID: 7})
	if !errors.As(err, &ce) || ce.Key != KeySocket {
		t.Fatalf("期望 paths.socket 错误，实际 %v", err)
	}
	if !p.SocketFallback || p.Socket != filepath.Join(FallbackSocketDir(long, 7), FallbackSocketName) {
		t.Fatalf("应给出回退 socket 供降级模式使用：%+v", p)
	}
	if _, err := ResolvePaths(Env{}); err == nil {
		t.Fatal("没有 HOME 也没有环境变量时应报错")
	}
}

func TestP12_CheckSocketDirSymlinkTrailingSlash(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "alias")
	must(t, os.Symlink(dir, link))
	for _, suffix := range []string{"/", "/."} {
		if err := CheckSocketDir(link+suffix, os.Getuid()); err == nil {
			t.Fatalf("accepted link%s", suffix)
		}
	}
}
