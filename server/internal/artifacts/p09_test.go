package artifacts

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func smallLimits(c *config.Static) {
	c.ArtifactsChunkBytes = 4096
	c.ArtifactsMaxFileBytes = 10000
	c.ArtifactsMaxTotalBytesSubmit = 12000
	c.ArtifactsMaxPendingBytesPerCl = 25000
	c.ArtifactsMaxFilesPerSubmit = 3
}

// W-05：上传的各种失败：sha256 不符、偏移不连续、超出单个大小、超出配额、1 小时没有 commit。
func TestW05_UploadFailures(t *testing.T) {
	e := newEnv(t, smallLimits)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	data := bytes.Repeat([]byte("x"), 5000)

	t.Run("sha256 不符", func(t *testing.T) {
		up, err := e.begin(seq, "alpha", lease, "a.txt", int64(len(data)), sum([]byte("other")), false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.chunk("alpha", lease, up, 0, data[:4096]); err != nil {
			t.Fatal(err)
		}
		if _, err := e.chunk("alpha", lease, up, 4096, data[4096:]); err != nil {
			t.Fatal(err)
		}
		_, err = e.commit("alpha", lease, up)
		wantCode(t, err, protocol.CodeArtifactInvalid)
		var n int
		e.read(func(tx store.ReadTx) error {
			arts, err := tx.ListArtifacts(store.ArtifactQuery{ItemSeq: seq})
			n = len(arts)
			return err
		})
		if n != 0 {
			t.Fatalf("sha256 不符时不应产生成果记录，got %d", n)
		}
	})

	t.Run("偏移不连续", func(t *testing.T) {
		up, err := e.begin(seq, "alpha", lease, "b.txt", int64(len(data)), sum(data), false)
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.chunk("alpha", lease, up, 100, data[:100])
		wantCode(t, err, protocol.CodeBadRequest)
		if fieldOf(err) != "offset" {
			t.Fatalf("field = %q, want offset", fieldOf(err))
		}
		if got, err := e.chunk("alpha", lease, up, 0, data[:4096]); err != nil || got != 4096 {
			t.Fatalf("chunk = %d, %v", got, err)
		}
		// 重复发送已收到的块（offset 落后）也是不连续。
		_, err = e.chunk("alpha", lease, up, 0, data[:4096])
		wantCode(t, err, protocol.CodeBadRequest)
		// 超过声明的大小。
		_, err = e.chunk("alpha", lease, up, 4096, bytes.Repeat([]byte("y"), 2000))
		wantCode(t, err, protocol.CodeArtifactInvalid)
		// 还没收完就 commit。
		_, err = e.commit("alpha", lease, up)
		wantCode(t, err, protocol.CodeArtifactInvalid)
		if _, err := e.chunk("alpha", lease, up, 4096, data[4096:]); err != nil {
			t.Fatal(err)
		}
		if _, err := e.commit("alpha", lease, up); err != nil {
			t.Fatalf("commit: %v", err)
		}
	})

	t.Run("超出单个大小", func(t *testing.T) {
		_, err := e.begin(seq, "alpha", lease, "big.bin", e.cfg.ArtifactsMaxFileBytes+1, sum(nil), false)
		wantCode(t, err, protocol.CodeArtifactTooLarge)
		if _, err := e.begin(seq, "alpha", lease, "ok.bin", e.cfg.ArtifactsMaxFileBytes, sum(nil), false); err != nil {
			t.Fatalf("恰好等于上限应接受：%v", err)
		}
	})

	t.Run("超出配额", func(t *testing.T) {
		// 已占用：上一子测试的 b.txt（5000，committed）+ ok.bin（10000，预占）+ 第一个子测试的 a.txt（5000，未 commit 预占）。
		var pending int64
		e.read(func(tx store.ReadTx) error { var err error; pending, err = tx.PendingBytes(e.ids["alpha"]); return err })
		if pending != 20000 {
			t.Fatalf("pending = %d, want 20000", pending)
		}
		_, err := e.begin(seq, "alpha", lease, "c.bin", 5001, sum(nil), false)
		wantCode(t, err, protocol.CodeQuotaExceeded)
		if _, err := e.begin(seq, "alpha", lease, "d.bin", 5000, sum(nil), false); err != nil {
			t.Fatalf("恰好用满配额应接受：%v", err)
		}
		// 配额按客户端计：另一个智能体不受影响。
		seq2 := e.create()
		lease2 := e.claim(seq2, "beta")
		if _, err := e.begin(seq2, "beta", lease2, "e.bin", 5001, sum(nil), false); err != nil {
			t.Fatalf("beta begin: %v", err)
		}
	})

	t.Run("1 小时没有 commit", func(t *testing.T) {
		up, err := e.begin(seq, "alpha", lease, "slow.txt", 10, sum([]byte("0123456789")), false)
		if err == nil {
			t.Fatal("配额已满，begin 应失败")
		}
		wantCode(t, err, protocol.CodeQuotaExceeded)
		// 放行配额：过 1 小时，前面所有未 commit 的上传都被删除。
		var parts []string
		var stale string
		e.read(func(tx store.ReadTx) error {
			ups, err := tx.ListUploads(time.Time{})
			for _, u := range ups {
				if u.CommittedArtifactID == "" && exists(u.PartPath) {
					parts = append(parts, u.PartPath)
					stale = u.ID
				}
			}
			return err
		})
		if len(parts) == 0 {
			t.Fatal("应有写了一半的 .part 文件")
		}
		e.clk.Advance(UploadExpiry - time.Second)
		e.expire()
		var left int
		e.read(func(tx store.ReadTx) error { ups, err := tx.ListUploads(time.Time{}); left = len(ups); return err })
		if left == 0 {
			t.Fatal("不到 1 小时不应删除")
		}
		e.clk.Advance(time.Second)
		e.expire()
		e.read(func(tx store.ReadTx) error { ups, err := tx.ListUploads(time.Time{}); left = len(ups); return err })
		if left != 0 {
			t.Fatalf("1 小时后上传记录应全部删除，剩 %d", left)
		}
		// 文件在提交之后删除：下一次巡检删掉上一次登记的文件（§13.4 删除顺序）。
		e.expire()
		for _, p := range parts {
			if exists(p) {
				t.Fatalf(".part 未删除：%s", p)
			}
		}
		var pending int64
		e.read(func(tx store.ReadTx) error { var err error; pending, err = tx.PendingBytes(e.ids["alpha"]); return err })
		if pending != 5000 { // 只剩已 commit 的 b.txt
			t.Fatalf("pending = %d, want 5000", pending)
		}
		// 过期的上传再 chunk、commit：NOT_FOUND，客户端用新的 begin 重来。
		_, err = e.commit("alpha", lease, stale)
		wantCode(t, err, protocol.CodeNotFound)
		up, err = e.begin(seq, "alpha", lease, "slow.txt", 10, sum([]byte("0123456789")), false)
		if err != nil {
			t.Fatal(err)
		}
		e.clk.Advance(UploadExpiry + time.Minute)
		e.expire()
		_, err = e.chunk("alpha", lease, up, 0, []byte("0123456789"))
		wantCode(t, err, protocol.CodeNotFound)
	})

	t.Run("持有与归属", func(t *testing.T) {
		_, err := e.begin(seq, "alpha", "wrong-lease", "x.txt", 1, sum([]byte("x")), false)
		wantCode(t, err, protocol.CodeTaskNotHeld)
		up, err := e.begin(seq, "alpha", lease, "y.txt", 1, sum([]byte("y")), false)
		if err != nil {
			t.Fatal(err)
		}
		// 别人的上传与不存在一样。
		seq3 := e.create()
		lease3 := e.claim(seq3, "beta")
		_, err = e.chunk("beta", lease3, up, 0, []byte("y"))
		wantCode(t, err, protocol.CodeNotFound)
		_, err = e.commit("beta", lease3, "upl_nope")
		wantCode(t, err, protocol.CodeNotFound)
		_, err = e.chunk("alpha", "wrong-lease", up, 0, []byte("y"))
		wantCode(t, err, protocol.CodeTaskNotHeld)
	})
}

// W-05：字段级校验（§5.10 第 5 级）。
func TestW05_ValidateFields(t *testing.T) {
	cfg := config.Defaults()
	good := sum(nil)
	for _, tc := range []struct {
		p     protocol.ArtifactsBeginParams
		field string
	}{
		{protocol.ArtifactsBeginParams{TaskID: "x", Lease: "l", SHA256: good}, "task_id"},
		{protocol.ArtifactsBeginParams{TaskID: "task_1", SHA256: good}, "lease"},
		{protocol.ArtifactsBeginParams{TaskID: "task_1", Lease: "l", Size: -1, SHA256: good}, "size"},
		{protocol.ArtifactsBeginParams{TaskID: "task_1", Lease: "l", SHA256: "abc"}, "sha256"},
		{protocol.ArtifactsBeginParams{TaskID: "task_1", Lease: "l", SHA256: strings.Repeat("g", 64)}, "sha256"},
	} {
		err := ValidateBegin(&tc.p)
		if codeOf(err) != protocol.CodeBadRequest || fieldOf(err) != tc.field {
			t.Errorf("ValidateBegin(%+v) = %v, want BAD_REQUEST(%s)", tc.p, err, tc.field)
		}
	}
	if err := ValidateBegin(&protocol.ArtifactsBeginParams{TaskID: "7", Lease: "l", SHA256: strings.ToUpper(good)}); err != nil {
		t.Errorf("合法参数被拒：%v", err)
	}
	b64 := func(n int) string { return base64Std(bytes.Repeat([]byte("a"), n)) }
	for _, tc := range []struct {
		p     protocol.ArtifactsChunkParams
		field string
	}{
		{protocol.ArtifactsChunkParams{Lease: "l", Data: b64(1)}, "upload_id"},
		{protocol.ArtifactsChunkParams{UploadID: "u", Data: b64(1)}, "lease"},
		{protocol.ArtifactsChunkParams{UploadID: "u", Lease: "l", Offset: -1, Data: b64(1)}, "offset"},
		{protocol.ArtifactsChunkParams{UploadID: "u", Lease: "l", Data: "!!!"}, "data"},
		{protocol.ArtifactsChunkParams{UploadID: "u", Lease: "l", Data: ""}, "data"},
		{protocol.ArtifactsChunkParams{UploadID: "u", Lease: "l", Data: b64(cfg.ArtifactsChunkBytes + 1)}, "data"},
	} {
		_, err := ValidateChunk(cfg, &tc.p)
		if codeOf(err) != protocol.CodeBadRequest || fieldOf(err) != tc.field {
			t.Errorf("ValidateChunk(%s) = %v, want BAD_REQUEST(%s)", tc.field, err, tc.field)
		}
	}
	if d, err := ValidateChunk(cfg, &protocol.ArtifactsChunkParams{UploadID: "u", Lease: "l", Data: b64(cfg.ArtifactsChunkBytes)}); err != nil || len(d) != cfg.ArtifactsChunkBytes {
		t.Errorf("满块被拒：%v", err)
	}
	if err := ValidateCommit(&protocol.ArtifactsCommitParams{Lease: "l"}); fieldOf(err) != "upload_id" {
		t.Errorf("ValidateCommit = %v", err)
	}
	if err := ValidateCommit(&protocol.ArtifactsCommitParams{UploadID: "u"}); fieldOf(err) != "lease" {
		t.Errorf("ValidateCommit = %v", err)
	}
	if err := ValidatePath(&protocol.ItemsArtifactPathParams{}); fieldOf(err) != "artifact_id" {
		t.Errorf("ValidatePath = %v", err)
	}
}

// W-06：提交引用别人的、上一代的或重复的 artifact_id。
func TestW06_SubmitReferences(t *testing.T) {
	e := newEnv(t, smallLimits)

	t.Run("别人的", func(t *testing.T) {
		s1, s2 := e.create(), e.create()
		la, lb := e.claim(s1, "alpha"), e.claim(s2, "beta")
		theirs := e.upload(s2, "beta", lb, "b.txt", []byte("beta"), false)
		wantCode(t, e.submit(s1, "alpha", la, theirs), protocol.CodeArtifactInvalid)
		// 同一个智能体在另一个事项上传的也不行。
		s3 := e.create()
		la3 := e.claim(s3, "alpha")
		other := e.upload(s3, "alpha", la3, "c.txt", []byte("c"), false)
		wantCode(t, e.submit(s1, "alpha", la, other), protocol.CodeArtifactInvalid)
		wantCode(t, e.submit(s1, "alpha", la, "art_does_not_exist"), protocol.CodeArtifactInvalid)
		// 失败的提交不改变成果状态。
		if a := e.artifact(theirs); a.State != store.ArtifactCommitted {
			t.Fatalf("state = %s", a.State)
		}
	})

	t.Run("上一代的", func(t *testing.T) {
		seq := e.create()
		lease := e.claim(seq, "alpha")
		old := e.upload(seq, "alpha", lease, "old.txt", []byte("old"), false)
		e.write(func(tx store.WriteTx) error {
			_, err := e.c.Transitions.AgentRelease(e.ctx, tx, e.agent("alpha"), &protocol.TasksReleaseParams{TaskID: taskID(seq), Lease: lease})
			return err
		})
		if a := e.artifact(old); a.State != store.ArtifactOrphaned || a.OrphanedAt == nil {
			t.Fatalf("释放后应为 orphaned：%+v", a)
		}
		lease2 := e.claim(seq, "alpha")
		wantCode(t, e.submit(seq, "alpha", lease2, old), protocol.CodeArtifactInvalid)
		fresh := e.upload(seq, "alpha", lease2, "new.txt", []byte("new"), false)
		if err := e.submit(seq, "alpha", lease2, fresh); err != nil {
			t.Fatalf("submit: %v", err)
		}
	})

	t.Run("重复的", func(t *testing.T) {
		seq := e.create()
		lease := e.claim(seq, "alpha")
		a := e.upload(seq, "alpha", lease, "a.txt", []byte("aaa"), false)
		b := e.upload(seq, "alpha", lease, "b.txt", []byte("bbb"), false)
		// 去重后不超过上限（3）：a、b、a、b 计为 2 个。
		if err := e.submit(seq, "alpha", lease, a, b, a, b); err != nil {
			t.Fatalf("submit: %v", err)
		}
		var subs []store.Submission
		e.read(func(tx store.ReadTx) error { var err error; subs, err = tx.Submissions(seq, 0); return err })
		if len(subs) != 1 || strings.Join(subs[0].ArtifactIDs, ",") != a+","+b {
			t.Fatalf("submission = %+v", subs)
		}
		for _, id := range []string{a, b} {
			if st := e.artifact(id).State; st != store.ArtifactAttached {
				t.Fatalf("%s state = %s", id, st)
			}
		}
		// 已挂接的成果不能在下一轮再次使用（打回后重新领取）。
		e.write(func(tx store.WriteTx) error {
			_, err := e.c.Transitions.Reject(e.ctx, tx, ui(), &protocol.ItemsRejectParams{ItemID: taskID(seq), Feedback: "再改改",
				ExpectedVersion: &e.item(seq).Version})
			return err
		})
		lease2 := e.claim(seq, "alpha")
		wantCode(t, e.submit(seq, "alpha", lease2, a), protocol.CodeArtifactInvalid)
		// 已挂接的成果不会被 DropUnattached 作废。
		if st := e.artifact(a).State; st != store.ArtifactAttached {
			t.Fatalf("state = %s", st)
		}
	})

	t.Run("数量与总大小", func(t *testing.T) {
		seq := e.create()
		lease := e.claim(seq, "alpha")
		var ids []string
		for _, n := range []string{"1", "2", "3", "4"} {
			ids = append(ids, e.upload(seq, "alpha", lease, n+".txt", []byte(n), false))
		}
		wantCode(t, e.submit(seq, "alpha", lease, ids...), protocol.CodeArtifactTooLarge)
		big1 := e.upload(seq, "alpha", lease, "big1.bin", bytes.Repeat([]byte("1"), 7000), false)
		big2 := e.upload(seq, "alpha", lease, "big2.bin", bytes.Repeat([]byte("2"), 6000), false)
		wantCode(t, e.submit(seq, "alpha", lease, big1, big2), protocol.CodeArtifactTooLarge)
		// 先校验归属再校验上限（§18.5）：混入无效 ID 时报 ARTIFACT_INVALID。
		wantCode(t, e.submit(seq, "alpha", lease, append(ids, "art_x")...), protocol.CodeArtifactInvalid)
		if err := e.submit(seq, "alpha", lease, ids[:3]...); err != nil {
			t.Fatalf("submit: %v", err)
		}
	})
}

// W-07：文件名 ../../etc/passwd 存成 passwd，路径不越出成果仓库根目录。
func TestW07_FileNameAndPath(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	id := e.upload(seq, "alpha", lease, "../../etc/passwd", []byte("root:x:0:0"), false)
	a := e.artifact(id)
	if a.Name != "passwd" {
		t.Fatalf("name = %q", a.Name)
	}
	root := filepath.Join(e.dir, "artifacts")
	if !within(root, a.StoredPath) {
		t.Fatalf("stored_path 越出成果仓库：%s", a.StoredPath)
	}
	want := filepath.Join(root, taskID(seq), "r1", id+"-passwd")
	if a.StoredPath != want {
		t.Fatalf("stored_path = %s, want %s", a.StoredPath, want)
	}
	if got, _ := os.ReadFile(a.StoredPath); string(got) != "root:x:0:0" {
		t.Fatalf("content = %q", got)
	}
	if exists(filepath.Join(e.dir, "etc")) || exists(filepath.Join(filepath.Dir(e.dir), "etc", "passwd")) {
		t.Fatal("写到了成果仓库之外")
	}
	for _, name := range []string{"..", ".", "/", "a/..", "x:/..//", "\x00\x01"} {
		id := e.upload(seq, "alpha", lease, name, []byte("z"), false)
		a := e.artifact(id)
		if !within(root, a.StoredPath) || a.Name == ".." || a.Name == "." || strings.ContainsAny(a.Name, "/:\x00") {
			t.Errorf("name %q → %q %s", name, a.Name, a.StoredPath)
		}
	}
}

// W-07：§4.2 文件名规范化。
func TestW07_NormalizeFileName(t *testing.T) {
	long := strings.Repeat("长", 60) + ".markdown" // 180 + 9 字节
	for _, tc := range []struct{ in, want string }{
		{"../../etc/passwd", "passwd"},
		{"report.pdf", "report.pdf"},
		{"dir/sub/a.txt", "dir/sub/a.txt"[8:]},
		{"a:b.txt", "ab.txt"},
		{"a\x00b\x07c\x7f.txt", "abc.txt"},
		{"evil\u202Etxt.app", "eviltxt.app"},
		{"\u0085x.txt", "x.txt"},
		{"", DefaultName},
		{"..", DefaultName},
		{".", DefaultName},
		{"dir/", DefaultName},
		{":::", DefaultName},
		{"bad\xffname.txt", "badname.txt"},
		{"  spaced.txt  ", "spaced.txt"},
		{".hidden", ".hidden"},
	} {
		if got := NormalizeFileName(tc.in); got != tc.want {
			t.Errorf("NormalizeFileName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	got := NormalizeFileName(long)
	if len(got) > MaxNameBytes || !strings.HasSuffix(got, ".markdown") || !strings.HasPrefix(got, "长") {
		t.Fatalf("截断：%q（%d 字节）", got, len(got))
	}
	if strings.ContainsRune(got, '\uFFFD') {
		t.Fatal("截断切断了码点")
	}
	noExt := strings.Repeat("a", 300)
	if got := NormalizeFileName(noExt); len(got) != MaxNameBytes {
		t.Fatalf("len = %d", len(got))
	}
	weirdExt := strings.Repeat("b", 100) + "." + strings.Repeat("e", 40) // 扩展名过长时不当扩展名
	if got := NormalizeFileName(weirdExt); len(got) > MaxNameBytes {
		t.Fatalf("len = %d", len(got))
	}
}

// W-10：UTI 白名单：每种类型的 open_policy；带执行位的文本文件也是 reveal_only；存储的文件有 quarantine 属性。
func TestW10_UTIPolicyAndQuarantine(t *testing.T) {
	preview, reveal := protocol.OpenPreview, protocol.OpenRevealOnly
	for _, tc := range []struct {
		name string
		uti  string
		want protocol.OpenPolicy
	}{
		{"a.txt", "public.plain-text", preview},
		{"a.log", "public.log", preview},
		{"a.json", "public.json", preview},
		{"a.md", "net.daringfireball.markdown", preview},
		{"A.MARKDOWN", "net.daringfireball.markdown", preview},
		{"a.png", "public.png", preview},
		{"a.jpeg", "public.jpeg", preview},
		{"a.gif", "com.compuserve.gif", preview},
		{"a.heic", "public.heic", preview},
		{"a.pdf", "com.adobe.pdf", preview},
		{"a.mov", "com.apple.quicktime-movie", preview},
		{"a.mp4", "public.mpeg-4", preview},
		{"a.mp3", "public.mp3", preview},
		{"a.m4a", "com.apple.m4a-audio", preview},
		{"a.go", "public.source-code", preview},
		{"a.html", "public.html", reveal},
		{"a.htm", "public.html", reveal},
		{"a.svg", "public.svg-image", reveal},
		{"a.sh", "public.shell-script", reveal},
		{"a.py", "public.python-script", reveal},
		{"a.command", "com.apple.terminal.shell-script", reveal},
		{"a.terminal", "com.apple.terminal.session", reveal},
		{"a.webloc", "com.apple.web-internet-location", reveal},
		{"a.inetloc", "com.apple.internet-location", reveal},
		{"a.fileloc", "com.apple.file-internet-location", reveal},
		{"a.workflow", "com.apple.automator-workflow", reveal},
		{"a.app", "com.apple.application-bundle", reveal},
		{"a.pkg", "com.apple.installer-package-archive", reveal},
		{"a.dmg", "com.apple.disk-image-udif", reveal},
		{"a.mobileconfig", "com.apple.mobileconfig", reveal},
		{"a.jar", "com.sun.java-archive", reveal},
		{"a.zip", "public.zip-archive", reveal},
		{"a.csv", "public.comma-separated-values-text", reveal},
		{"a.xml", "public.xml", reveal},
		{"noext", "public.data", reveal},
		{"a.unknownext", "public.data", reveal},
		{"trailingdot.", "public.data", reveal},
	} {
		uti := UTIForName(tc.name)
		if uti != tc.uti {
			t.Errorf("UTIForName(%q) = %s, want %s", tc.name, uti, tc.uti)
		}
		if got := OpenPolicyFor(uti, false); got != tc.want {
			t.Errorf("OpenPolicyFor(%s) = %s, want %s", uti, got, tc.want)
		}
		if got := OpenPolicyFor(uti, true); got != reveal {
			t.Errorf("OpenPolicyFor(%s, exec) = %s, want reveal_only", uti, got)
		}
	}
	// 白名单的根类型本身，以及表外的未知类型。
	for _, w := range PreviewUTIs {
		if OpenPolicyFor(w, false) != preview {
			t.Errorf("%s 应可预览", w)
		}
	}
	if OpenPolicyFor("com.example.unknown", false) != reveal || OpenPolicyFor("", false) != reveal {
		t.Error("未知类型应为 reveal_only")
	}

	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	txt := e.upload(seq, "alpha", lease, "notes.txt", []byte("hello"), false)
	execTxt := e.upload(seq, "alpha", lease, "run.txt", []byte("#!/bin/sh\necho hi\n"), true)
	page := e.upload(seq, "alpha", lease, "index.html", []byte("<script>alert(1)</script>"), false)
	for id, want := range map[string]protocol.OpenPolicy{txt: preview, execTxt: reveal, page: reveal} {
		a := e.artifact(id)
		if a.OpenPolicy != want {
			t.Errorf("%s open_policy = %s, want %s", a.Name, a.OpenPolicy, want)
		}
		if a.Name == "run.txt" && !a.ExecBit {
			t.Error("exec_bit 应记录在字段里")
		}
		fi, err := os.Lstat(a.StoredPath)
		if err != nil {
			t.Fatal(err)
		}
		if perm := fi.Mode().Perm(); perm != 0o400 {
			t.Errorf("%s perm = %o, want 0400", a.Name, perm)
		}
		if !hasQuarantine(a.StoredPath) {
			t.Errorf("%s 缺少 %s 属性", a.Name, QuarantineAttr)
		}
	}
}

// D-07：成果的两阶段写入：在重命名之后、写库之前终止进程，重启对账后删除孤儿文件；有记录没文件的标为缺失。
func TestD07_TwoPhaseWriteAndReconcile(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	kept := e.upload(seq, "alpha", lease, "kept.txt", []byte("kept"), false)
	gone := e.upload(seq, "alpha", lease, "gone.txt", []byte("gone"), false)

	data := []byte("half-written artifact")
	up, err := e.begin(seq, "alpha", lease, "crash.txt", int64(len(data)), sum(data), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.chunk("alpha", lease, up, 0, data); err != nil {
		t.Fatal(err)
	}
	// commit：重命名已经完成、记录已写入事务，但事务在 COMMIT 之前失败（进程终止）。
	e.failing.Store(true)
	if _, err := e.commit("alpha", lease, up); err == nil {
		t.Fatal("commit 应失败")
	}
	e.failing.Store(false)
	orphan := filepath.Join(e.dir, "artifacts", taskID(seq), "r1", artifactPrefix+strings.TrimPrefix(up, uploadPrefix)+"-crash.txt")
	if !exists(orphan) {
		t.Fatalf("重命名之后应留下孤儿文件 %s", orphan)
	}
	if e.artifactOrNil(artifactPrefix+strings.TrimPrefix(up, uploadPrefix)) != nil {
		t.Fatal("事务未提交，不应有记录")
	}

	// 有记录没文件。
	if err := os.Remove(e.artifact(gone).StoredPath); err != nil {
		t.Fatal(err)
	}
	// 没有记录的 .part 与仓库里的杂项文件。
	strayPart := filepath.Join(e.dir, "uploads", "upl_STRAY.part")
	if err := os.WriteFile(strayPart, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	strayDir := filepath.Join(e.dir, "artifacts", "task_999", "r1")
	if err := os.MkdirAll(strayDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(strayDir, "art_X-x.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	e.restart()
	if err := e.svc.Reconcile(e.ctx); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if exists(orphan) {
		t.Fatal("对账后孤儿文件应被删除")
	}
	if exists(strayPart) || exists(filepath.Join(e.dir, "artifacts", "task_999")) {
		t.Fatal("没有记录的 .part 与空目录应被删除")
	}
	if a := e.artifact(gone); !a.Missing {
		t.Fatal("文件丢失的成果应标为缺失")
	}
	if a := e.artifact(kept); a.Missing || !exists(a.StoredPath) {
		t.Fatalf("正常的成果不受影响：%+v", a)
	}
	// 缺失的成果不能再用于提交；正常的可以。
	wantCode(t, e.submit(seq, "alpha", lease, gone), protocol.CodeArtifactInvalid)
	// 中断的上传：数据已随孤儿文件删除，重试 commit 得到 ARTIFACT_INVALID，客户端重新上传。
	_, err = e.commit("alpha", lease, up)
	wantCode(t, err, protocol.CodeArtifactInvalid)
	again := e.upload(seq, "alpha", lease, "crash.txt", data, false)
	if err := e.submit(seq, "alpha", lease, kept, again); err != nil {
		t.Fatalf("submit: %v", err)
	}
	// 再次对账不改变任何东西（幂等）。
	before := e.artifact(kept)
	if err := e.svc.Reconcile(e.ctx); err != nil {
		t.Fatal(err)
	}
	if after := e.artifact(kept); after.Missing != before.Missing || after.State != before.State {
		t.Fatal("重复对账改变了记录")
	}
}

// D-07：重命名之后事务回滚、进程没有终止时，用新的 request_id 重试 commit 会校验已落盘的文件并补写记录。
func TestD07_CommitRetryAfterRollback(t *testing.T) {
	e := newEnv(t, nil)
	seq := e.create()
	lease := e.claim(seq, "alpha")
	data := []byte("retry me")
	up, err := e.begin(seq, "alpha", lease, "r.txt", int64(len(data)), sum(data), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.chunk("alpha", lease, up, 0, data); err != nil {
		t.Fatal(err)
	}
	e.failing.Store(true)
	if _, err := e.commit("alpha", lease, up); err == nil {
		t.Fatal("commit 应失败")
	}
	e.failing.Store(false)
	id, err := e.commit("alpha", lease, up)
	if err != nil {
		t.Fatalf("重试 commit：%v", err)
	}
	a := e.artifact(id)
	if a.State != store.ArtifactCommitted || !exists(a.StoredPath) || !hasQuarantine(a.StoredPath) {
		t.Fatalf("artifact = %+v", a)
	}
	// 已 commit 的上传再次 commit（换 request_id）返回同一个 ID；再 chunk 被拒。
	if id2, err := e.commit("alpha", lease, up); err != nil || id2 != id {
		t.Fatalf("commit again = %s, %v", id2, err)
	}
	_, err = e.chunk("alpha", lease, up, int64(len(data)), []byte("x"))
	wantCode(t, err, protocol.CodeArtifactInvalid)
	// chunk 事务回滚多写的字节，下一块会先截掉。
	data2 := []byte("0123456789")
	up2, err := e.begin(seq, "alpha", lease, "c.txt", int64(len(data2)), sum(data2), false)
	if err != nil {
		t.Fatal(err)
	}
	e.failing.Store(true)
	if _, err := e.chunk("alpha", lease, up2, 0, []byte("XXXXX")); err == nil {
		t.Fatal("chunk 应失败")
	}
	e.failing.Store(false)
	if _, err := e.chunk("alpha", lease, up2, 0, data2[:5]); err != nil {
		t.Fatal(err)
	}
	if _, err := e.chunk("alpha", lease, up2, 5, data2[5:]); err != nil {
		t.Fatal(err)
	}
	if _, err := e.commit("alpha", lease, up2); err != nil {
		t.Fatalf("commit: %v", err)
	}
	// 空文件：没有 chunk，直接 commit。
	upEmpty, err := e.begin(seq, "alpha", lease, "empty.txt", 0, sum(nil), false)
	if err != nil {
		t.Fatal(err)
	}
	idEmpty, err := e.commit("alpha", lease, upEmpty)
	if err != nil {
		t.Fatalf("commit empty: %v", err)
	}
	if fi, err := os.Stat(e.artifact(idEmpty).StoredPath); err != nil || fi.Size() != 0 {
		t.Fatalf("empty: %v", err)
	}
}

func base64Std(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
