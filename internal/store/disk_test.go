package store

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/kitehop-app/kitehop/internal/seal"
)

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestOpenFailsClosed(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "data #100%")
	denied := errors.New("locked backend")
	keys := &testKeys{dir: t.TempDir(), getErr: denied}
	fail := func(want error) {
		t.Helper()
		s, err := Open(ctx, dir, keys)
		if s != nil || !errors.Is(err, want) {
			t.Fatalf("Open: want %v, got %v, %v", want, s, err)
		}
	}
	fail(denied)
	if keys.sets != 0 {
		t.Fatal("created a key on lookup error")
	}
	keys.getErr, keys.setErr = nil, denied
	fail(denied)
	keys.setErr = nil
	s := openTest(t, dir, keys)
	r := item(1, "keep this message")
	save(t, s, r)
	var id []byte
	if err := s.db.QueryRow("SELECT key_id FROM settings").Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	name := keyName(id)
	key, err := keys.Get(name)
	if err != nil || len(key) != seal.KeySize {
		t.Fatalf("storage key: %v", err)
	}
	path := filepath.Join(dir, databaseName)
	original := readFile(t, path)
	if bytes.Contains(original, key) {
		t.Fatal("raw key in database")
	}
	if err := keys.Delete(name); err != nil {
		t.Fatal(err)
	}
	sets := keys.sets
	fail(ErrKeyMissing)
	keys.getErr = denied
	fail(denied)
	keys.getErr = nil
	for _, wrong := range [][]byte{make([]byte, 32), []byte("truncated")} {
		if err := os.WriteFile(keys.path(name), wrong, 0o600); err != nil {
			t.Fatal(err)
		}
		fail(ErrKeyMismatch)
		if !bytes.Equal(readFile(t, keys.path(name)), wrong) {
			t.Fatal("replaced mismatched key")
		}
	}
	if keys.sets != sets || !bytes.Equal(original, readFile(t, path)) {
		t.Fatal("failed open changed key or database")
	}
	if err := os.WriteFile(keys.path(name), key, 0o600); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, dir, keys)
	checkRecord(t, s, r, Present)
	if _, err := s.db.Exec("UPDATE settings SET key_check = zeroblob(length(key_check))"); err != nil {
		t.Fatal(err)
	}
	fail(ErrKeyMismatch)
	for _, sql := range []string{"PRAGMA user_version = 99", "PRAGMA user_version = 0"} {
		if _, err := s.db.Exec(sql); err != nil {
			t.Fatal(err)
		}
		fail(ErrSchema)
	}
	if keys.sets != sets {
		t.Fatal("invalid metadata triggered key generation")
	}
}

func TestRejectInsecurePaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix mode bits")
	}
	dir := filepath.Join(t.TempDir(), "data")
	keys := &testKeys{dir: t.TempDir()}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.Context(), dir, keys); err == nil {
		t.Fatal("accepted shared directory")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "elsewhere"), filepath.Join(dir, databaseName)); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.Context(), dir, keys); err == nil || keys.sets != 0 {
		t.Fatal("accepted database symlink")
	}
}

func TestAtRestAndErasure(t *testing.T) {
	root := t.TempDir()
	dir, tmp := filepath.Join(root, "data"), filepath.Join(root, "tmp")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"SQLITE_TMPDIR", "TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, tmp)
	}
	keys := &testKeys{dir: t.TempDir()}
	s := openTest(t, dir, keys)
	var mode string
	if err := s.db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal mode: %s, %v", mode, err)
	}
	marker := []byte("private:" + rand.Text())
	a := item(1, string(marker))
	b := record(testLog, 2, 2, Item, bytes.Repeat(marker, 30000))
	dev := record([16]byte{}, 0, 0, DeviceAdd, append([]byte("name:"), marker...))
	save(t, s, a, dev)
	if _, err := s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	save(t, s, b)
	ciphertext := func(r Record) []byte {
		t.Helper()
		var raw []byte
		if err := s.db.QueryRow("SELECT payload FROM records WHERE id = ?", r.ID[:]).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	small, large := ciphertext(a), ciphertext(b)
	dbPath := filepath.Join(dir, databaseName)
	if !bytes.Contains(readFile(t, dbPath), small) || !bytes.Contains(readFile(t, dbPath+"-wal"), large[8192:8224]) {
		t.Fatal("expected encrypted objects in both the database and WAL")
	}
	scan := func(forbidden ...[]byte) {
		t.Helper()
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if runtime.GOOS != "windows" && path != root {
				want := fs.FileMode(0o600)
				if d.IsDir() {
					want = 0o700
				}
				if info.Mode().Perm() != want {
					t.Fatalf("%s: permissions %o", path, info.Mode().Perm())
				}
			}
			if !d.IsDir() {
				data := readFile(t, path)
				for _, needle := range forbidden {
					if bytes.Contains(data, needle) {
						t.Fatalf("found forbidden bytes in %s", path)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	scan(marker)
	checkRecord(t, s, b, Present)
	save(t, s, deletion(1, a), deletion(2, b))
	if ciphertext(a) != nil || ciphertext(b) != nil {
		t.Fatal("deleted payload still stored")
	}
	scan(marker, small, large[8192:8224], large[len(large)-64:len(large)-32])
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, dir, keys)
	save(t, s, a, b)
	checkRecord(t, s, a, Deleted)
	checkRecord(t, s, b, Deleted)
	checkRecord(t, s, dev, Present)
	scan(marker, small, large[8192:8224])
}

func TestResumeDeletionCleanup(t *testing.T) {
	ctx := t.Context()
	dir, keys := filepath.Join(t.TempDir(), "data"), &testKeys{dir: t.TempDir()}
	s := openTest(t, dir, keys)
	r := item(1, "reader pins an older WAL frame")
	save(t, s, r)
	reader := openTest(t, dir, keys)
	rows, err := reader.db.QueryContext(ctx, "SELECT payload FROM records")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var cipher []byte
	if !rows.Next() {
		t.Fatalf("read snapshot: %v", rows.Err())
	}
	if err := rows.Scan(&cipher); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("PRAGMA busy_timeout = 20"); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(ctx, deletion(1, r)); !errors.Is(err, ErrCleanupPending) {
		t.Fatalf("expected deferred checkpoint: %v", err)
	}
	checkRecord(t, s, r, Deleted)
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, databaseName)
	if !bytes.Contains(readFile(t, path+"-wal"), cipher) {
		t.Fatal("expected old WAL frame before recovery")
	}
	reopened := openTest(t, dir, keys)
	checkRecord(t, reopened, r, Deleted)
	if bytes.Contains(readFile(t, path+"-wal"), cipher) || bytes.Contains(readFile(t, path), cipher) {
		t.Fatal("reopening did not finish cleanup")
	}
}

func TestObjectSubstitution(t *testing.T) {
	ctx, s := t.Context(), newTest(t)
	a, b := item(1, "same payload"), item(2, "same payload")
	save(t, s, a, b)
	if _, err := s.db.Exec("UPDATE records SET payload = (SELECT payload FROM records WHERE id = ?) WHERE id = ?", a.ID[:], b.ID[:]); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Get(ctx, b.ID); !errors.Is(err, seal.ErrInvalid) || !reflect.DeepEqual(got, Record{}) {
		t.Fatalf("substitution returned a record: %v", err)
	}
	if page, err := s.History(ctx, nil, 10, nil); !errors.Is(err, seal.ErrInvalid) || page != nil {
		t.Fatalf("returned a partial page: %v", err)
	}
}
