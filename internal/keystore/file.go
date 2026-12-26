//go:build linux || darwin

package keystore

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// Only Linux selects this backend. Build it on macOS too for permission tests.
type fileStore struct {
	dir      string
	syncFile func(*os.File) error
}

func openFiles(dir string) (Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := fileStore{dir: dir, syncFile: (*os.File).Sync}
	if err := s.checkDir(); err != nil {
		return nil, err
	}
	return s, nil
}

func (fileStore) IsFallback() bool { return true }

func (s fileStore) checkDir() error {
	info, err := os.Lstat(s.dir)
	if err != nil {
		return err
	}
	// Directories may inherit setgid from their parent without granting group access.
	if info.Mode()&^os.ModeSetgid != os.ModeDir|0o700 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return errors.New("keystore: expected a private, user-owned directory (0700)")
	}
	return nil
}

func (s fileStore) Set(name string, value []byte) error {
	if len(value) > MaxSize {
		return ErrTooLarge
	}
	if err := s.checkDir(); err != nil {
		return err
	}
	// CreateTemp starts with mode 0600. Replace atomically rather than
	// truncating an existing key or following a link at the destination.
	f, err := os.CreateTemp(s.dir, ".key-*")
	if err != nil {
		return err
	}
	_, err = f.Write(value)
	if err == nil {
		err = s.syncFile(f)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(s.dir, keyID(name)))
	}
	if err != nil {
		os.Remove(f.Name())
		return err
	}
	return s.syncDir()
}

func (s fileStore) Get(name string) ([]byte, error) {
	if err := s.checkDir(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.dir, keyID(name)), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Mode() != 0o600 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, errors.New("keystore: expected a private, user-owned file (0600)")
	}
	value, err := io.ReadAll(io.LimitReader(f, MaxSize+1))
	if err != nil {
		return nil, err
	}
	if len(value) > MaxSize {
		return nil, ErrTooLarge
	}
	return value, nil
}

func (s fileStore) Delete(name string) error {
	if err := s.checkDir(); err != nil {
		return err
	}
	err := syscall.Unlink(filepath.Join(s.dir, keyID(name)))
	if errors.Is(err, os.ErrNotExist) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return s.syncDir()
}

func (s fileStore) syncDir() error {
	dir, err := os.OpenFile(s.dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	return s.syncFile(dir)
}
