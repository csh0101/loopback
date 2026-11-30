package commands

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/csh0101/loopback/server/internal/cli"
	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
)

func init() {
	reg("tasks submit", "提交成果：ID --lease L --summary S [--artifact PATH]…", runTasksSubmit)
}

// maxLineBytes 是协议默认的单行上限（§6.1、AM-006）。分块大小按它和 config.ChunkLineReserve 封顶（AM-003 P04-3）。
const maxLineBytes = 1 << 20

// maxChunkBytes 是一块原始数据的上限：base64(块) + ChunkLineReserve ≤ 1 MiB（§14.1 artifacts.chunk_bytes 补注）。
const maxChunkBytes = (maxLineBytes - config.ChunkLineReserve) / 4 * 3

// LocalArtifact 是本地检查过的一个成果文件（SPEC §7.2 `--artifact`）。
type LocalArtifact struct {
	identity fs.FileInfo
	Arg      string // 命令行上给的路径
	Resolved string // 解析符号链接后的最终目标
	Name     string // 上报的文件名：命令行路径的 basename（服务端再做规范化，§4.2）
	Size     int64
	SHA256   string
	ExecBit  bool
}

// InspectArtifact 检查 --artifact 指定的文件（SPEC §7.2、C-08）：符号链接解析到最终目标，
// 目标 MUST 是普通文件；目录、FIFO、设备文件、悬空链接一律是用法错误（退出码 1）。
// 在本地计算大小、sha256，并报告是否带执行权限。
func InspectArtifact(path string) (LocalArtifact, error) {
	a := LocalArtifact{Arg: path, Name: filepath.Base(path)}
	if path == "" {
		return a, cli.UsageError("--artifact 不能为空")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return a, cli.UsageErrorf("成果文件不存在（或是悬空的符号链接）：%s", path)
		}
		return a, cli.UsageErrorf("无法读取成果文件 %s：%v", path, err)
	}
	if abs, err := filepath.Abs(resolved); err == nil {
		resolved = abs
	}
	a.Resolved = resolved
	return inspectResolved(a)
}

func inspectResolved(a LocalArtifact) (LocalArtifact, error) {
	path := a.Arg
	f, err := openRegular(a.Resolved, path)
	if err != nil {
		return a, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return a, cli.UsageErrorf("无法读取成果文件 %s：%v", path, err)
	}
	if a.identity != nil && !os.SameFile(a.identity, st) {
		return a, cli.UsageErrorf("成果文件在重传前被替换：%s", path)
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return a, cli.UsageErrorf("无法读取成果文件 %s：%v", path, err)
	}
	a.identity = st
	a.Size = n
	a.SHA256 = hex.EncodeToString(h.Sum(nil))
	a.ExecBit = st.Mode().Perm()&0o111 != 0
	return a, nil
}

// openRegular 以非阻塞方式打开（FIFO 不会卡住），再用 fstat 确认是普通文件（§7.2）。
func openRegular(resolved, arg string) (*os.File, error) {
	st, err := os.Stat(resolved)
	if err != nil {
		return nil, cli.UsageErrorf("无法读取成果文件 %s：%v", arg, err)
	}
	if !st.Mode().IsRegular() {
		return nil, cli.UsageErrorf("成果必须是普通文件：%s（%s）", arg, fileKind(st.Mode()))
	}
	f, err := os.OpenFile(resolved, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, cli.UsageErrorf("无法打开成果文件 %s：%v", arg, err)
	}
	fst, err := f.Stat()
	if err != nil || !fst.Mode().IsRegular() || !os.SameFile(st, fst) {
		_ = f.Close()
		return nil, cli.UsageErrorf("成果文件在检查期间被替换：%s", arg)
	}
	return f, nil
}

// fileKind 描述非普通文件的类型，用于错误提示。
func fileKind(m fs.FileMode) string {
	switch {
	case m.IsDir():
		return "目录"
	case m&fs.ModeNamedPipe != 0:
		return "FIFO"
	case m&fs.ModeSocket != 0:
		return "socket"
	case m&fs.ModeDevice != 0:
		return "设备文件"
	default:
		return "特殊文件"
	}
}

// SubmitRequestIDs 返回 submit 各个 RPC 的 request_id（SPEC §18.5）：
// 第 i 个文件 begin 为 `<op>-b<i>`，chunk 为 `<op>-c<i>-<offset>`，commit 为 `<op>-m<i>`；最后的 submit 为 `<op>-s`。
// attempt > 0 是 AM-011 的整文件重传，在文件序号后加 `r<attempt>`（如 `<op>-b0r1`），与第一次上传的 id 互不相同。
func SubmitRequestIDs(op string) (begin func(i, attempt int) string, chunk func(i, attempt int, offset int64) string, commit func(i, attempt int) string, submit string) {
	file := func(i, attempt int) string {
		if attempt == 0 {
			return fmt.Sprintf("%d", i)
		}
		return fmt.Sprintf("%dr%d", i, attempt)
	}
	return func(i, attempt int) string { return fmt.Sprintf("%s-b%s", op, file(i, attempt)) },
		func(i, attempt int, offset int64) string {
			return fmt.Sprintf("%s-c%s-%d", op, file(i, attempt), offset)
		},
		func(i, attempt int) string { return fmt.Sprintf("%s-m%s", op, file(i, attempt)) },
		op + "-s"
}

// uploadRetries 是 commit 校验失败（ARTIFACT_INVALID）后整文件重传的次数（AM-011）。
const uploadRetries = 1

// errChanged 表示文件在检查之后、上传过程中被改动（本地发现的校验失败），与服务端的 ARTIFACT_INVALID 同样处理（AM-011）。
type errChanged struct{ msg string }

func (e *errChanged) Error() string { return e.msg }

// Only a commit rejection qualifies for the AM-011 server-side retry.
type commitInvalid struct{ error }

func (e *commitInvalid) Unwrap() error { return e.error }

func retryableUpload(err error) bool {
	var ch *errChanged
	if errors.As(err, &ch) {
		return true
	}
	var invalid *commitInvalid
	return errors.As(err, &invalid)
}

// uploadWithRetry 上传第 i 个文件（§6.5.2、AM-011）：commit 校验失败时，重新读文件、重新计算 sha256，
// 用新的 artifacts.begin 从头重传，最多一次；失败的那次上传由服务端按 1 小时规则清理（§13.3）。
// 第二次仍然失败时按 ARTIFACT_INVALID 结束（退出码 10）。
func uploadWithRetry(ctx context.Context, s *session, task protocol.Id, lease string, i int, a LocalArtifact) (string, error) {
	beginID, chunkID, commitID, _ := SubmitRequestIDs(s.op)
	for attempt := 0; ; attempt++ {
		if attempt > 0 {
			again, err := inspectResolved(a)
			if err != nil {
				return "", err
			}
			a = again
		}
		id, err := upload(ctx, s, task, lease, a, beginID(i, attempt),
			func(off int64) string { return chunkID(i, attempt, off) }, commitID(i, attempt))
		if err == nil {
			return id, nil
		}
		if !retryableUpload(err) {
			return "", err
		}
		if attempt >= uploadRetries {
			var ch *errChanged
			if errors.As(err, &ch) {
				return "", &cli.ExitError{Exit: protocol.ExitOther, Code: protocol.CodeArtifactInvalid, Err: errors.New(ch.msg)}
			}
			return "", err
		}
	}
}

// runTasksSubmit 实现 `tasks submit`（SPEC §7.2、§6.5.1 tasks.submit、§6.5.2、§18.5）：
// 先在本地检查全部文件（任何一个不合格都不发 RPC），再对每个文件依次 begin、chunk、commit，最后 submit。
// commit 校验失败（ARTIFACT_INVALID）时整文件重传一次（AM-011）。
// 人类可读输出的最后一行是 `CURSOR=<cursor>`，供随后用同一租约 `tasks wait --task ID --after <cursor>` 等验收结果（§8.2 第 5 条）。
func runTasksSubmit(ctx context.Context, c *cli.Context, args []string) error {
	p, id, lease, err := holderArgs(c, args, []flagSpec{{"--summary", flagString}, {"--artifact", flagList}})
	if err != nil {
		return err
	}
	if !p.has("--summary") || p.str("--summary") == "" {
		return cli.UsageError("需要 --summary")
	}
	if err := p.validateText("--summary", 1, 2000, true); err != nil {
		return err
	}
	var files []LocalArtifact
	for _, path := range p.list("--artifact") {
		a, err := InspectArtifact(path)
		if err != nil {
			return err
		}
		files = append(files, a)
	}

	s, err := open(ctx, c)
	if err != nil {
		return err
	}
	defer s.close()
	_, _, _, submitID := SubmitRequestIDs(s.op)
	ids := make(protocol.List[string], 0, len(files))
	for i, a := range files {
		artifactID, err := uploadWithRetry(ctx, s, id, lease, i, a)
		if err != nil {
			return err
		}
		ids = append(ids, artifactID)
	}
	params := protocol.TasksSubmitParams{TaskID: id, Lease: lease, Summary: p.str("--summary")}
	if len(ids) > 0 {
		params.ArtifactIDs = &ids
	}
	var res protocol.TaskResult
	if err := s.mutateID(ctx, submitID, protocol.MethodTasksSubmit, params, &res); err != nil {
		return err
	}
	return c.Emit(res, func(w io.Writer) {
		writeTask(w, res.Task)
		fmt.Fprintln(w, "已提交到回环，等待用户验收")
		fmt.Fprintf(w, "%s%d\n", CursorLinePrefix, res.Cursor)
	})
}

// upload 上传一个文件（SPEC §6.5.2）：begin 预占配额，按服务给出的 chunk_bytes 依次发送（offset 等于已发送的字节数），commit 校验大小和 sha256。
// 上传时再算一遍 sha256：文件在检查后被改动时返回 errChanged，不发 commit，由 uploadWithRetry 按 AM-011 重传。
func upload(ctx context.Context, s *session, task protocol.Id, lease string, a LocalArtifact,
	beginID string, chunkID func(int64) string, commitID string) (string, error) {
	f, err := openRegular(a.Resolved, a.Arg)
	if err != nil {
		return "", err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil || !os.SameFile(a.identity, st) || a.ExecBit != (st.Mode().Perm()&0111 != 0) {
		return "", cli.UsageErrorf("成果文件在上传前被替换或权限改变：%s", a.Arg)
	}
	var begin protocol.ArtifactsBeginResult
	if err := s.mutateID(ctx, beginID, protocol.MethodArtifactsBegin, protocol.ArtifactsBeginParams{
		TaskID: task, Lease: lease, Name: a.Name, Size: a.Size, SHA256: a.SHA256, ExecBit: a.ExecBit,
	}, &begin); err != nil {
		return "", err
	}
	chunk := begin.ChunkBytes
	if chunk <= 0 || chunk > maxChunkBytes {
		chunk = maxChunkBytes
	}
	buf := make([]byte, chunk)
	h := sha256.New()
	var offset int64
	for offset < a.Size {
		want := int64(chunk)
		if rest := a.Size - offset; rest < want {
			want = rest
		}
		n, err := io.ReadFull(f, buf[:want])
		if err != nil {
			return "", &errChanged{fmt.Sprintf("成果文件在上传过程中被改动：%s（%v）", a.Arg, err)}
		}
		h.Write(buf[:n])
		var res protocol.ArtifactsChunkResult
		if err := s.mutateID(ctx, chunkID(offset), protocol.MethodArtifactsChunk, protocol.ArtifactsChunkParams{
			UploadID: begin.UploadID, Lease: lease, Offset: offset, Data: base64.StdEncoding.EncodeToString(buf[:n]),
		}, &res); err != nil {
			return "", err
		}
		offset += int64(n)
		if res.Received != offset {
			return "", &cli.ExitError{Exit: protocol.ExitOther, Code: protocol.CodeArtifactInvalid,
				Err: fmt.Errorf("服务端已收到 %d 字节，与已发送的 %d 字节不一致：%s", res.Received, offset, a.Arg)}
		}
	}
	if extra, readErr := f.Read(buf[:1]); extra > 0 || readErr != io.EOF || hex.EncodeToString(h.Sum(nil)) != a.SHA256 {
		return "", &errChanged{fmt.Sprintf("成果文件在上传过程中被改动：%s", a.Arg)}
	}
	var commit protocol.ArtifactsCommitResult
	if err := s.mutateID(ctx, commitID, protocol.MethodArtifactsCommit, protocol.ArtifactsCommitParams{
		UploadID: begin.UploadID, Lease: lease,
	}, &commit); err != nil {
		var pe *protocol.Error
		if errors.As(err, &pe) && pe.Code == protocol.CodeArtifactInvalid {
			return "", &commitInvalid{err}
		}
		return "", err
	}
	return commit.ArtifactID, nil
}
