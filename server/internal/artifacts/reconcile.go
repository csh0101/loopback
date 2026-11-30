package artifacts

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func regularFile(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode().IsRegular()
}

func filepathDir(p string) string { return filepath.Dir(p) }

// reconcile 在启动时对账（SPEC §13.3 清理、§16 F14、D-07）。整个过程在一个写事务里完成：写入通道串行，
// commit 的重命名也在写事务里，因此列目录与删文件之间不会有新的成果落盘。步骤：
//  1. 删上一轮（已提交事务）登记的待删除文件；
//  2. 成果仓库里有文件没记录的，删文件（包括重命名之后、写库之前中断留下的孤儿，D-07）；
//  3. 有记录没文件的，标为缺失（F14）；文件恢复后清除标记；
//  4. 过期的上传记录删除，uploads 目录里没有记录的 .part 删除（F2）。
func (s *Service) reconcile(ctx context.Context) error {
	_, err := s.core.Write(ctx, func(tx store.WriteTx) error {
		changed, err := s.flushDeletions(ctx, tx)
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
			known[want[i]] = true
		}
		if err := s.sweep(s.artifactsDir(), known); err != nil {
			return err
		}
		for i, a := range arts {
			missing := want[i] == "" || !regularFile(want[i])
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
			if !u.CreatedAt.Add(UploadExpiry).After(now) {
				if err := s.dropUpload(tx, u); err != nil {
					return err
				}
				changed++
				continue
			}
			if p := s.partPath(u.ID); p != u.PartPath {
				u.PartPath = p
				if err := tx.UpdateUpload(u); err != nil {
					return err
				}
				changed++
			}
			live[u.PartPath] = true
		}
		if err := s.sweep(s.uploadsDir(), live); err != nil {
			return err
		}
		if changed == 0 {
			return errNoChange
		}
		return nil
	})
	if errors.Is(err, errNoChange) {
		return nil
	}
	return err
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
	var dirs []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if p == root {
			return nil
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		if keep[filepath.Clean(p)] {
			return nil
		}
		return removeFile(p)
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i]) // 非空目录删除失败，正常
	}
	return nil
}
