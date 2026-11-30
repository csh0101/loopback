package artifacts

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// dir opens each component beneath the configured repository by descriptor. Only
// the configured data directory itself may be reached through a filesystem alias.
func (s *Service) dir(path string, create bool) (*os.File, error) {
	if path != s.dataDir && !within(s.dataDir, path) {
		return nil, os.ErrInvalid
	}
	fd, err := unix.Open(s.dataDir, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(s.dataDir, path)
	if err != nil {
		unix.Close(fd)
		return nil, err
	}
	if rel != "." {
		for _, name := range strings.Split(rel, string(filepath.Separator)) {
			flags := unix.O_DIRECTORY | unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC
			next, err := unix.Openat(fd, name, flags, 0)
			if create && errors.Is(err, unix.ENOENT) {
				err = unix.Mkdirat(fd, name, dirPerm)
				if err == nil {
					err = unix.Fsync(fd)
				}
				if err == nil || errors.Is(err, unix.EEXIST) {
					next, err = unix.Openat(fd, name, flags, 0)
				}
			}
			unix.Close(fd)
			if err != nil {
				return nil, fsErr(err)
			}
			fd = next
		}
	}
	return os.NewFile(uintptr(fd), path), nil
}

func (s *Service) openFile(path string, flags int, createDir bool) (*os.File, error) {
	d, err := s.dir(filepath.Dir(path), createDir)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	fd, err := unix.Openat(int(d.Fd()), filepath.Base(path), flags|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, partPerm)
	if err != nil {
		return nil, fsErr(err)
	}
	f := os.NewFile(uintptr(fd), path)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		f.Close()
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		f.Close()
		return nil, errInvalid("成果必须是独立的普通文件")
	}
	return f, nil
}

func (s *Service) available(path string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !within(s.artifactsDir(), path) {
		return false
	}
	f, err := s.openFile(path, unix.O_RDONLY, false)
	if err != nil {
		return false
	}
	f.Close()
	return true
}
