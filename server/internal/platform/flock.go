package platform

import (
	"errors"
	"os"
	"sync"
	"syscall"
)

// flock.go：单实例锁的真实实现（SPEC §16 F7、§18.1、D-08）。归 P04。

func init() { tryLock = flockTryLock }

// fileLock 是持有中的 flock。锁跟随打开的文件描述，进程退出（含崩溃）时由内核释放。
type fileLock struct {
	once sync.Once
	f    *os.File
	err  error
}

// Release 解锁并关闭文件；重复调用返回第一次的结果。
func (l *fileLock) Release() error {
	l.once.Do(func() {
		uerr := flockRetry(int(l.f.Fd()), syscall.LOCK_UN)
		cerr := l.f.Close()
		l.err = errors.Join(uerr, cerr)
	})
	return l.err
}

// flockTryLock 打开（必要时以 0600 创建）path，不跟随符号链接，再加非阻塞排他 flock（§16 F7）。
// 已被其他打开实例持有时返回 acquired=false 和 nil 错误，调用方据此以退出码 0 退出（§3.6）。
func flockTryLock(path string) (Lock, bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, false, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		if err == nil {
			err = &os.PathError{Op: "flock", Path: path, Err: syscall.EINVAL}
		}
		return nil, false, err
	}
	if err := flockRetry(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, false, nil
		}
		return nil, false, &os.PathError{Op: "flock", Path: path, Err: err}
	}
	// 对已打开的 inode 加锁后，确认路径仍指向它。持锁期间调用方须保留锁文件。
	named, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, named) {
		_ = f.Close()
		if err == nil {
			err = &os.PathError{Op: "flock", Path: path, Err: syscall.ESTALE}
		}
		return nil, false, err
	}
	return &fileLock{f: f}, true, nil
}

func flockRetry(fd, how int) error {
	for {
		err := syscall.Flock(fd, how)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}
