//go:build unix

package store

import (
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
	for {
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX)
		if err != unix.EINTR {
			return err
		}
	}
}
