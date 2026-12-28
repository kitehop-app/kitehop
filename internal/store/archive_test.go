package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kitehop-app/kitehop/internal/keystore"
)

func closeArchiveSource(t *testing.T, s *Store) {
	t.Helper()
	if err := s.Cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func openArchiveTest(t *testing.T, dir string, keys keystore.Store) *Archive {
	t.Helper()
	a, err := OpenArchive(t.Context(), dir, keys)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	return a
}

type recordedArchiveKeys struct {
	*testKeys
	gets []string
}

func (k *recordedArchiveKeys) Get(name string) ([]byte, error) {
	k.gets = append(k.gets, name)
	return k.testKeys.Get(name)
}

func TestOpenArchiveReadsFinishedHistory(t *testing.T) {
	dir, keys := filepath.Join(t.TempDir(), "history"), &testKeys{dir: t.TempDir()}
	s := openTest(t, dir, keys)
	device := record([16]byte{}, 0, 0, DeviceAdd, []byte("device"))
	visible := item(1, "visible")
	hidden := record([16]byte{2}, 1, 2, Item, []byte("hidden"))
	deleted := item(3, "deleted")
	save(t, s, device, visible, hidden, deleted, deletion(1, deleted))
	closeArchiveSource(t, s)

	path := filepath.Join(dir, databaseName)
	before := readFile(t, path)
	archiveKeys := &recordedArchiveKeys{testKeys: keys}
	a := openArchiveTest(t, dir, archiveKeys)
	a.store.db.SetMaxIdleConns(0)
	var trusted, queryOnly int
	if err := a.store.db.QueryRow("PRAGMA trusted_schema").Scan(&trusted); err != nil || trusted != 0 {
		t.Fatalf("archive trusted_schema = %d, %v", trusted, err)
	}
	if err := a.store.db.QueryRow("PRAGMA query_only").Scan(&queryOnly); err != nil || queryOnly != 1 {
		t.Fatalf("archive query_only = %d, %v", queryOnly, err)
	}
	if _, err := a.store.db.Exec("CREATE TABLE unexpected (n INTEGER)"); err == nil {
		t.Fatal("archive accepted a write")
	}
	var tempStore int
	if err := a.store.db.QueryRowContext(t.Context(), "PRAGMA temp_store").Scan(&tempStore); err != nil || tempStore != 2 {
		t.Fatalf("expected in-memory temporary storage, got %d: %v", tempStore, err)
	}
	if len(archiveKeys.gets) != 1 || !strings.HasPrefix(archiveKeys.gets[0], "store/") {
		t.Fatalf("unexpected credential lookup: %v", archiveKeys.gets)
	}
	devices, err := a.Devices(t.Context())
	if err != nil || len(devices) != 1 || devices[0].ID != device.ID {
		t.Fatalf("devices: %v, %v", devices, err)
	}
	history, err := a.History(t.Context(), nil, 10, func(author [32]byte) bool { return author == visible.Author })
	if err != nil || len(history) != 1 || history[0].ID != visible.ID || string(history[0].Payload) != "visible" {
		t.Fatalf("history: %v, %v", history, err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, readFile(t, path)) {
		t.Fatal("archive read changed the database")
	}
	for _, suffix := range sidecars {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("archive created sidecar %s: %v", suffix, err)
		}
	}
}

func TestOpenArchiveRejectsMutableOrInvalidSources(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "missing")
		_, err := OpenArchive(context.Background(), dir, &testKeys{dir: t.TempDir()})
		if err == nil || !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("archive open created a directory", err)
		}
	})

	newSource := func(t *testing.T) (string, *testKeys, *Store) {
		t.Helper()
		dir, keys := filepath.Join(t.TempDir(), "history"), &testKeys{dir: t.TempDir()}
		return dir, keys, openTest(t, dir, keys)
	}
	t.Run("missing database", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "history")
		if err := makePrivateDir(dir); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenArchive(t.Context(), dir, &testKeys{dir: t.TempDir()}); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if _, err := os.Lstat(filepath.Join(dir, databaseName)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("created missing database", err)
		}
	})
	t.Run("sidecar", func(t *testing.T) {
		dir, keys, s := newSource(t)
		save(t, s, item(1, "saved"))
		closeArchiveSource(t, s)
		path := filepath.Join(dir, databaseName)
		for _, suffix := range []string{"-shm", "-wal", "-journal"} {
			if err := os.WriteFile(path+suffix, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := OpenArchive(t.Context(), dir, keys); !errors.Is(err, ErrArchive) {
				t.Fatalf("%s: %v", suffix, err)
			}
			if err := os.Remove(path + suffix); err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("pending cleanup", func(t *testing.T) {
		dir, keys, s := newSource(t)
		save(t, s, item(1, "saved"))
		if _, err := s.db.Exec("UPDATE settings SET cleanup_id = zeroblob(32)"); err != nil {
			t.Fatal(err)
		}
		if err := s.db.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(new(int), new(int), new(int)); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenArchive(t.Context(), dir, keys); !errors.Is(err, ErrArchive) {
			t.Fatal(err)
		}
	})
	t.Run("missing key", func(t *testing.T) {
		dir, keys, s := newSource(t)
		save(t, s, item(1, "saved"))
		var id []byte
		if err := s.db.QueryRow("SELECT key_id FROM settings").Scan(&id); err != nil {
			t.Fatal(err)
		}
		closeArchiveSource(t, s)
		if err := keys.Delete(keyName(id)); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenArchive(t.Context(), dir, keys); !errors.Is(err, ErrKeyMissing) {
			t.Fatal(err)
		}
	})
	t.Run("older schema", func(t *testing.T) {
		dir, keys, s := newSource(t)
		save(t, s, item(1, "saved"))
		if _, err := s.db.Exec("PRAGMA user_version = 1"); err != nil {
			t.Fatal(err)
		}
		if err := s.db.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(new(int), new(int), new(int)); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		before := readFile(t, filepath.Join(dir, databaseName))
		if _, err := OpenArchive(t.Context(), dir, keys); !errors.Is(err, ErrSchema) {
			t.Fatal(err)
		}
		if after := readFile(t, filepath.Join(dir, databaseName)); !bytes.Equal(before, after) {
			t.Fatal("archive open migrated the database")
		}
	})
	t.Run("wrong key", func(t *testing.T) {
		dir, keys, s := newSource(t)
		save(t, s, item(1, "saved"))
		var id []byte
		if err := s.db.QueryRow("SELECT key_id FROM settings").Scan(&id); err != nil {
			t.Fatal(err)
		}
		closeArchiveSource(t, s)
		if err := os.WriteFile(keys.path(keyName(id)), make([]byte, 32), 0o600); err != nil {
			t.Fatal(err)
		}
		sets := keys.sets
		if _, err := OpenArchive(t.Context(), dir, keys); !errors.Is(err, ErrKeyMismatch) {
			t.Fatal(err)
		}
		if keys.sets != sets {
			t.Fatal("archive open changed the storage key")
		}
	})
	t.Run("permissions", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows permissions are covered by the platform path check")
		}
		dir, keys, s := newSource(t)
		save(t, s, item(1, "saved"))
		closeArchiveSource(t, s)
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenArchive(t.Context(), dir, keys); err == nil {
			t.Fatal("opened non-private archive directory")
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, databaseName)
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenArchive(t.Context(), dir, keys); err == nil {
			t.Fatal("opened non-private database")
		}
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path, path+".saved"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path+".saved", path); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenArchive(t.Context(), dir, keys); err == nil {
			t.Fatal("followed database symlink")
		}
	})
}
