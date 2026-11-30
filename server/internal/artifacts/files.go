package artifacts

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// 目录与文件权限（SPEC §13.3、§17.5、§3.6 数据目录 0700）。
const (
	dirPerm   = 0o700
	partPerm  = 0o600
	finalPerm = 0o400
)

// 上传与成果 ID 的前缀。成果 ID 由上传 ID 推出（同一个 ULID），commit 重试时最终路径确定（§13.3 两阶段写入）。
const (
	uploadPrefix   = "upl_"
	artifactPrefix = "art_"
)

func (s *Service) uploadsDir() string   { return filepath.Join(s.dataDir, "uploads") }
func (s *Service) artifactsDir() string { return filepath.Join(s.dataDir, "artifacts") }

func (s *Service) partPath(uploadID string) string {
	return filepath.Join(s.uploadsDir(), uploadID+".part")
}

// finalPath 返回 <data_dir>/artifacts/<item_id>/r<round>/<artifact_id>-<文件名>（§13.3 第 2 步），并确认不越出成果仓库根目录（W-07）。
func (s *Service) finalPath(item *store.Item, artifactID, name string) (string, error) {
	p := filepath.Join(s.artifactsDir(), item.ID(), "r"+strconv.Itoa(item.Round), artifactID+"-"+name)
	if !within(s.artifactsDir(), p) {
		return "", fmt.Errorf("artifacts: path escapes repository: %q", p)
	}
	return p, nil
}

// within 报告 p 是否严格位于 root 之下（按词法清理后比较，不跟随符号链接）。
func within(root, p string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(p))
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// fsErr 把磁盘满折算成 store.ErrFull（rpc 折算为 STORAGE_FULL，§16 F9）。
func fsErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return fmt.Errorf("%w: %v", store.ErrFull, err)
	}
	return err
}

func errInvalid(msg string) *protocol.Error {
	return protocol.NewError(protocol.CodeArtifactInvalid, msg)
}
func errTooLarge(msg string) *protocol.Error {
	return protocol.NewError(protocol.CodeArtifactTooLarge, msg)
}

// writeChunk 把 data 写到 .part 文件的 offset 处。文件先截到 offset：之前回滚的事务可能多写了字节（§13.3）。
// 文件比 offset 短说明数据已丢失，返回 ARTIFACT_INVALID。
func writeChunk(part string, offset int64, data []byte) error {
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|syscall.O_NOFOLLOW, partPerm)
	if err != nil {
		return fsErr(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errInvalid("上传数据不是普通文件")
	}
	if st.Size() < offset {
		return errInvalid("上传数据已丢失，请重新上传")
	}
	if err := f.Truncate(offset); err != nil {
		return fsErr(err)
	}
	if _, err := f.WriteAt(data, offset); err != nil {
		return fsErr(err)
	}
	return fsErr(f.Close())
}

// hashFile 返回普通文件的 sha256（hex）与字节数。
func hashFile(path string) (string, int64, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if !st.Mode().IsRegular() {
		return "", 0, errInvalid("上传数据不是普通文件")
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// finalize 执行 §13.3 第 2 步：fsync、加 quarantine、改为 0400，再原子重命名到最终路径并 fsync 目录。
func finalize(part, final string, now time.Time) error {
	f, err := os.OpenFile(part, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fsErr(err)
	}
	if err := f.Close(); err != nil {
		return err
	}
	// 上次 finalize 可能在 chmod 0400 之后中断（重命名失败、进程终止）：先恢复可写，否则加扩展属性会 EACCES。
	if err := os.Chmod(part, partPerm); err != nil {
		return err
	}
	if err := setQuarantine(part, now); err != nil {
		return fsErr(err)
	}
	if err := os.Chmod(part, finalPerm); err != nil {
		return err
	}
	dir := filepath.Dir(final)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fsErr(err)
	}
	if err := os.Rename(part, final); err != nil {
		return fsErr(err)
	}
	return syncDir(dir)
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return fsErr(d.Sync())
}

// removeFile 删除普通文件或符号链接本身；不存在视为成功。
func removeFile(p string) error {
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// pruneEmptyDirs 自 dir 起向上删除空目录，直到 root（不含）。失败（目录非空等）即停。
func pruneEmptyDirs(root, dir string) {
	for within(root, dir) {
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}
