//go:build linux || darwin

package keystore

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFileStore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	s, err := openFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !s.IsFallback() {
		t.Fatal("file storage not reported as fallback")
	}
	testStore(t, s)
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("expected no leftover files, got %d: %v", len(entries), err)
	}
}

func TestFilePermissionsAndPersistence(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	s, err := openFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	const name = "../Key\nwith special characters"
	want := []byte{0, 1, 255}
	if err := s.Set(name, want); err != nil {
		t.Fatal(err)
	}
	for path, mode := range map[string]os.FileMode{
		dir:                             os.ModeDir | 0o700,
		filepath.Join(dir, keyID(name)): 0o600,
	} {
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		got := info.Mode()
		if path == dir {
			got &^= os.ModeSetgid
		}
		if got != mode {
			t.Errorf("%s: want mode %v, got %v", path, mode, info.Mode())
		}
	}
	reopened, err := openFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := reopened.Get(name); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("Get after reopen failed: %v", err)
	}
	if _, err := reopened.Get("../key\nwith special characters"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("different name: want ErrNotFound, got %v", err)
	}
}

func TestFileStoreSetgidDirectory(t *testing.T) {
	for _, mode := range []os.FileMode{0o700, 0o750, os.ModeSticky | 0o700, os.ModeSetuid | 0o700} {
		dir := t.TempDir()
		if err := os.Chmod(dir, os.ModeSetgid|mode); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != os.ModeDir|os.ModeSetgid|mode {
			t.Fatalf("could not set directory mode: got %v", info.Mode())
		}
		s, err := openFiles(dir)
		if mode == 0o700 {
			if err != nil {
				t.Fatal(err)
			}
			testStore(t, s)
		} else if err == nil {
			t.Errorf("accepted directory with mode %v", info.Mode())
		}
	}
}

func TestFileStoreDirectorySync(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	store, err := openFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := store.(fileStore)
	path := filepath.Join(dir, keyID("key"))
	syncErr := errors.New("directory sync failed")
	var temp string
	s.syncFile = func(f *os.File) error {
		if f.Name() != dir {
			temp = f.Name()
			return f.Sync()
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != "value" {
			t.Fatalf("directory sync before rename: %v", err)
		}
		// Another writer can reuse the temporary name as soon as rename succeeds.
		if err := os.WriteFile(temp, []byte("other"), 0o600); err != nil {
			t.Fatal(err)
		}
		return syncErr
	}
	if err := s.Set("key", []byte("value")); !errors.Is(err, syncErr) {
		t.Fatalf("Set: expected directory sync error, got %v", err)
	}
	if got, err := os.ReadFile(temp); err != nil || string(got) != "other" {
		t.Fatalf("Set removed a reused temporary name: %v", err)
	}
	s.syncFile = func(f *os.File) error {
		if f.Name() != dir {
			t.Fatalf("Delete synced %s instead of the directory", f.Name())
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("directory sync before unlink: %v", err)
		}
		return syncErr
	}
	if err := s.Delete("key"); !errors.Is(err, syncErr) {
		t.Fatalf("Delete: expected directory sync error, got %v", err)
	}
}

func TestFileStoreRenameFailure(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	s, err := openFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, keyID("key")), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("key", nil); err == nil {
		t.Fatal("expected rename to fail")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != keyID("key") {
		t.Fatalf("unexpected files after failed rename: %v, %v", entries, err)
	}
}

func TestFileAccessErrors(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	s, err := openFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	const name = "key"
	path := filepath.Join(dir, keyID(name))
	if err := os.WriteFile(path, make([]byte, MaxSize+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Get(name); got != nil || !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized file: want nil and ErrTooLarge, got %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(name); err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrTooLarge) {
		t.Fatalf("expected an access error for insecure file, got %v", err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := openFiles(dir); err == nil {
		t.Fatal("opened insecure directory")
	}
	if err := s.Set(name, nil); err == nil {
		t.Fatal("wrote to insecure directory")
	}
}

func TestFileStoreDoesNotFollowLinks(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "keys")
	s, err := openFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, err := openFiles(link); err == nil {
		t.Fatal("accepted a symlink as the key directory")
	}
	target := filepath.Join(base, "target")
	if err := os.WriteFile(target, []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, keyID("key"))); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("key"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("expected symlink access error, got %v", err)
	}
	if err := s.Set("key", []byte("replacement")); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "untouched" {
		t.Fatalf("Set changed link target: %v", err)
	}
}
