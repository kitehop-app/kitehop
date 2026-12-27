//go:build unix

package store

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func makePrivateDir(path string) error { return os.MkdirAll(path, 0o700) }

func privateMode(_ string, info os.FileInfo, want os.FileMode) (bool, error) {
	mode := info.Mode()
	if info.IsDir() {
		mode &^= os.ModeSetgid
	}
	return mode == want && info.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid()), nil
}

func syncDir(path string) error {
	dir, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func lockFile(f *os.File) error {
	return flock(f, unix.LOCK_EX)
}

func flock(f *os.File, flags int) error {
	for {
		err := unix.Flock(int(f.Fd()), flags)
		if err != unix.EINTR {
			return err
		}
	}
}

func holdStages(f *os.File) error { return flock(f, unix.LOCK_SH) }

func tryStageCleanup(f *os.File) (bool, error) {
	err := flock(f, unix.LOCK_EX|unix.LOCK_NB)
	if err == unix.EWOULDBLOCK {
		return false, nil
	}
	return err == nil, err
}

func availableBytes(dir string) (uint64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(dir, &stat); err != nil {
		return 0, err
	}
	if stat.Bavail > stat.Blocks || stat.Bsize <= 0 {
		return 0, ErrFileSpace
	}
	return uint64(stat.Bavail) * uint64(stat.Bsize), nil
}

func diskFull(err error) bool {
	return errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT)
}
