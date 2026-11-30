package artifacts

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"

	"golang.org/x/sys/unix"
)

// reconcile 在启动时对账（SPEC §13.3 清理、§16 F14、D-07）。整个过程在一个写事务里完成：写入通道串行，
// commit 的重命名也在写事务里，因此列目录与删文件之间不会有新的成果落盘。步骤：
//  1. 读取待删除登记，让目录扫描跳过这些文件，事务提交后由 DeletePendingFiles 处理；
//  2. 成果仓库里有文件没记录的，删文件（包括重命名之后、写库之前中断留下的孤儿，D-07）；
//  3. 有记录没文件的，标为缺失（F14）；文件恢复后清除标记；
//  4. 过期的上传记录删除，uploads 目录里没有记录的 .part 删除（F2）。
func (s *Service) reconcile(ctx context.Context) error {
	_, err := s.core.Write(ctx, func(tx store.WriteTx) error {
		changed := 0
		pending, err := tx.PendingFileDeletions()
		if err != nil {
			return err
		}
		arts, err := tx.ListArtifacts(store.ArtifactQuery{})
		if err != nil {
			return err
		}
		// 按当前数据目录重新推出每条记录的存储位置：数据目录被移动或换了写法（符号链接、/private 前缀）时，
		// 绝对路径对不上，不能因此把所有文件当成孤儿删掉。
		known := make(map[string]bool, len(arts))
		want := make([]string, len(arts))
		for i, a := range arts {
			want[i] = s.expectedPath(a)
			known[want[i]] = false
		}
		protectQueued(s.artifactsDir(), pending, known)
		if err := s.sweep(s.artifactsDir(), known); err != nil {
			return err
		}
		for i, a := range arts {
			missing := want[i] == "" || !s.available(want[i])
			if missing == a.Missing && (want[i] == "" || want[i] == a.StoredPath) {
				continue
			}
			a.Missing = missing
			if want[i] != "" {
				a.StoredPath = want[i]
			}
			if err := tx.UpdateArtifact(a); err != nil {
				return err
			}
			changed++
		}
		now := s.core.Clock.Now()
		ups, err := tx.ListUploads(time.Time{})
		if err != nil {
			return err
		}
		live := make(map[string]bool, len(ups))
		for _, u := range ups {
			if p := s.partPath(u.ID); p != u.PartPath {
				u.PartPath = p
				if err := tx.UpdateUpload(u); err != nil {
					return err
				}
				changed++
			}
			live[u.PartPath] = false
			if !u.CreatedAt.Add(UploadExpiry).After(now) {
				if err := s.dropUpload(tx, u); err != nil {
					return err
				}
				changed++
			}
		}
		protectQueued(s.uploadsDir(), pending, live)
		if err := s.sweep(s.uploadsDir(), live); err != nil {
			return err
		}
		if changed == 0 {
			return errNoChange
		}
		return nil
	})
	if err != nil && !errors.Is(err, errNoChange) {
		return err
	}
	return s.DeletePendingFiles(ctx)
}

// expectedPath 返回成果在当前数据目录下应在的位置：<artifacts>/<item_id>/r<round>/<存储文件名>（§13.3）。
// 存储文件名必须以成果 ID 开头，否则返回空串（视为缺失）。
func (s *Service) expectedPath(a *store.Artifact) string {
	base := filepath.Base(a.StoredPath)
	if a.StoredPath == "" || !strings.HasPrefix(base, a.ID+"-") {
		return ""
	}
	p := filepath.Join(s.artifactsDir(), protocol.FormatItemID(a.ItemSeq), "r"+strconv.Itoa(a.Round), base)
	if !within(s.artifactsDir(), p) {
		return ""
	}
	return p
}

// sweep 删除 root 下不在 keep 里的普通文件与符号链接（不跟随符号链接），然后删掉空目录。
func (s *Service) sweep(root string, keep map[string]bool) error {
	d, err := s.dir(root, false)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
		return nil
	}
	if err != nil {
		return err
	}
	defer d.Close()
	// APFS/HFS can resolve a recorded name even when ReadDir returns another
	// spelling (case or Unicode normalization). Protect those same files too.
	recorded := make(map[storedEntry]bool)
	for path, protectDir := range keep {
		if !within(root, path) {
			continue
		}
		parent, err := s.dir(filepath.Dir(path), false)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
				continue
			}
			return err
		}
		id, links, err := identityAt(parent, filepath.Base(path))
		if err == nil && id.directory && !protectDir {
			parent.Close()
			continue
		}
		// For a multiply-linked file, byte-identical names identify the registered
		// entry. Do not protect other directory entries solely by inode.
		entry := storedEntry{file: id}
		if err == nil && links > 1 {
			names, readErr := parent.Readdirnames(-1)
			if readErr != nil {
				parent.Close()
				return readErr
			}
			if slices.Contains(names, filepath.Base(path)) {
				entry.name = filepath.Base(path)
				entry.parent, _, err = identityAt(parent, ".")
			}
		}
		parent.Close()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		recorded[entry] = true
	}
	return sweepDir(d, keep, recorded)
}

type fileIdentity struct {
	device    uint64
	inode     uint64
	directory bool
}

type storedEntry struct {
	file, parent fileIdentity
	name         string
}

func identityAt(parent *os.File, name string) (fileIdentity, uint64, error) {
	var st unix.Stat_t
	err := unix.Fstatat(int(parent.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW)
	return fileIdentity{uint64(st.Dev), uint64(st.Ino), st.Mode&unix.S_IFMT == unix.S_IFDIR}, uint64(st.Nlink), err
}

func sweepDir(dir *os.File, keep map[string]bool, recorded map[storedEntry]bool) error {
	parent, _, err := identityAt(dir, ".")
	if err != nil {
		return err
	}
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return err
	}
	fd := int(dir.Fd())
	for _, e := range entries {
		name := e.Name()
		path := filepath.Join(dir.Name(), name)
		if protectDir, registered := keep[path]; registered && (!e.IsDir() || protectDir) {
			continue
		}
		id, _, err := identityAt(dir, name)
		if err != nil {
			return err
		}
		if recorded[storedEntry{file: id}] || recorded[storedEntry{file: id, parent: parent, name: name}] {
			continue
		}
		if e.IsDir() {
			childFD, err := unix.Openat(fd, name, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
			if err != nil {
				return err
			}
			child := os.NewFile(uintptr(childFD), path)
			err = sweepDir(child, keep, recorded)
			child.Close()
			if err != nil {
				return err
			}
			err = unix.Unlinkat(fd, name, unix.AT_REMOVEDIR)
			if err != nil && !errors.Is(err, unix.ENOTEMPTY) {
				return err
			}
		} else {
			if err := unix.Unlinkat(fd, name, 0); err != nil {
				return err
			}
		}
	}
	return nil
}

func protectQueued(root string, pending []string, keep map[string]bool) {
	for _, path := range pending {
		if !within(root, path) {
			continue
		}
		keep[path] = true
		for p := filepath.Dir(path); within(root, p); p = filepath.Dir(p) {
			if st, err := os.Lstat(p); err == nil && st.Mode()&os.ModeSymlink != 0 {
				keep[p] = true
			}
		}
	}
}
