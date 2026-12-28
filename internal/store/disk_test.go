package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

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
	fail := func(want error, stages ...error) {
		t.Helper()
		s, err := Open(ctx, dir, keys)
		if s != nil || !errors.Is(err, want) {
			t.Fatalf("Open: want %v, got %v, %v", want, s, err)
		}
		for _, stage := range stages {
			if !errors.Is(err, stage) {
				t.Fatalf("Open: missing stage %v in %v", stage, err)
			}
		}
	}
	fail(denied, ErrKeyLookup)
	if keys.sets != 0 {
		t.Fatal("created a key on lookup error")
	}
	keys.getErr, keys.setErr = nil, denied
	fail(denied, ErrKeySave)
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
	fail(denied, ErrKeyLookup)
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

type conflictingKeys struct {
	*testKeys
	database string
}

func (k conflictingKeys) Set(name string, value []byte) error {
	// Simulate leftover SQLite files and a destination that cannot be replaced.
	dir := filepath.Dir(k.database)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".new-") {
			continue
		}
		for _, suffix := range []string{"-wal", "-shm", "-journal"} {
			if err := os.WriteFile(filepath.Join(dir, entry.Name()+suffix), nil, 0o600); err != nil {
				return err
			}
		}
		if err := os.Mkdir(k.database, 0o700); err != nil {
			return err
		}
		return k.testKeys.Set(name, value)
	}
	return errors.New("temporary database not found")
}

func TestFailedPublishRemovesTemporaryFilesAndKey(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	keys := conflictingKeys{&testKeys{dir: t.TempDir()}, filepath.Join(dir, databaseName)}
	var rename *os.LinkError
	if _, err := Open(t.Context(), dir, keys); !errors.Is(err, ErrPublish) || !errors.As(err, &rename) || rename.Op != "rename" || keys.sets != 1 {
		t.Fatalf("expected rename failure after saving key: %v", err)
	}
	if entries, err := os.ReadDir(keys.dir); err != nil || len(entries) != 0 {
		t.Fatalf("unused keys: %v, %v", entries, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".new-") {
			t.Errorf("leftover temporary file: %s", entry.Name())
		}
	}
}

func TestSyncAfterPublish(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := makePrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	keys := &testKeys{dir: t.TempDir()}
	path := filepath.Join(dir, databaseName)
	failure := errors.New("directory sync failed")
	err := initialize(t.Context(), path, keys, func(got string) error {
		if _, err := os.Stat(path); err != nil || got != dir {
			t.Fatalf("syncing %q before publication or in wrong directory: %v", got, err)
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatalf("sync failure: %v", err)
	}
	openTest(t, dir, keys)
	if keys.sets != 1 {
		t.Fatal("replaced key after publication")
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
	for _, retry := range []string{"Open", "Cleanup"} {
		t.Run(retry, func(t *testing.T) { testResumeDeletionCleanup(t, retry) })
	}
}

func testResumeDeletionCleanup(t *testing.T, retry string) {
	t.Helper()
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
	del := deletion(1, r)
	if err := s.Save(ctx, del); !errors.Is(err, ErrCleanupPending) {
		t.Fatalf("expected deferred checkpoint: %v", err)
	}
	checkRecord(t, s, r, Deleted)
	if retry == "Cleanup" {
		// Opening and writing must still work while a snapshot is pinned.
		reopened := openTest(t, dir, keys)
		checkRecord(t, reopened, r, Deleted)
		other := item(2, "unrelated")
		save(t, reopened, other)
		checkRecord(t, s, other, Present)
		// Bound the test even if cleanup queues behind its own open rows.
		guard, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		for _, store := range []*Store{s, reader} {
			if err := store.Cleanup(guard); !errors.Is(err, ErrCleanupPending) || guard.Err() != nil {
				t.Fatalf("cleanup while pinned: %v (context: %v)", err, guard.Err())
			}
		}
		checkCleanupID(t, s, del.ID[:])
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	// Once the reader exits a retry would succeed. Neither write should try.
	save(t, s, item(3, "new message"))
	checkCleanupID(t, s, del.ID[:])
	if _, err := s.Append(ctx, testLog, func(seq, ms int64) (Record, error) {
		return record(testLog, seq, ms, Item, []byte("local message")), nil
	}); err != nil {
		t.Fatal(err)
	}
	checkCleanupID(t, s, del.ID[:])
	path := filepath.Join(dir, databaseName)
	if !bytes.Contains(readFile(t, path+"-wal"), cipher) {
		t.Fatal("expected old WAL frame before recovery")
	}
	if retry == "Open" {
		checkRecord(t, openTest(t, dir, keys), r, Deleted)
	} else if err := s.Cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	checkCleanupID(t, s, nil)
	if bytes.Contains(readFile(t, path+"-wal"), cipher) || bytes.Contains(readFile(t, path), cipher) {
		t.Fatal("old ciphertext still present after cleanup")
	}
	if err := s.Cleanup(ctx); err != nil {
		t.Fatalf("cleanup with no pending marker: %v", err)
	}
}

func checkCleanupID(t *testing.T, s *Store, want []byte) {
	t.Helper()
	var got []byte
	if err := s.db.QueryRow(selectCleanupID).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cleanup ID = %x, want %x", got, want)
	}
}

func TestRejectNonWAL(t *testing.T) {
	dir, keys := filepath.Join(t.TempDir(), "data"), &testKeys{dir: t.TempDir()}
	s := openTest(t, dir, keys)
	var mode string
	if err := s.db.QueryRow("PRAGMA journal_mode = DELETE").Scan(&mode); err != nil || mode != "delete" {
		t.Fatalf("switch journal mode: %s, %v", mode, err)
	}
	id := item(1, "marker").ID
	if _, err := s.db.Exec("UPDATE settings SET cleanup_id = ?", id[:]); err != nil {
		t.Fatal(err)
	}
	if err := s.Cleanup(t.Context()); !errors.Is(err, ErrCleanupPending) {
		t.Fatalf("non-WAL checkpoint: %v", err)
	}
	checkCleanupID(t, s, id[:])
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := Open(t.Context(), dir, keys); got != nil || !errors.Is(err, ErrSchema) {
		t.Fatalf("Open in DELETE mode: %v, %v", got, err)
	}
}

func TestCleanupMarkerBusy(t *testing.T) {
	s := newTest(t)
	// In rollback mode an exclusive writer also blocks the marker read.
	var mode string
	if err := s.db.QueryRow("PRAGMA journal_mode = DELETE").Scan(&mode); err != nil || mode != "delete" {
		t.Fatalf("journal mode: %s, %v", mode, err)
	}
	if _, err := s.db.Exec("BEGIN EXCLUSIVE"); err != nil {
		t.Fatal(err)
	}
	defer s.db.Exec("ROLLBACK")
	if err := s.Cleanup(t.Context()); !errors.Is(err, ErrCleanupPending) {
		t.Fatalf("locked marker: %v", err)
	}
}

func TestConnectionSettings(t *testing.T) {
	s := newTest(t)
	if got := s.cleanupDB.Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("cleanup connection limit = %d", got)
	}
	// Force replacement connections so one-time settings cannot pass.
	s.db.SetMaxIdleConns(0)
	s.cleanupDB.SetMaxIdleConns(0)
	for _, db := range []*sql.DB{s.db, s.cleanupDB} {
		for _, setting := range []struct {
			name string
			want int
		}{{"trusted_schema", 0}, {"temp_store", 2}, {"secure_delete", 1}, {"synchronous", 2}} {
			var got int
			if err := db.QueryRow("PRAGMA " + setting.name).Scan(&got); err != nil || got != setting.want {
				t.Fatalf("%s = %d, expected %d, %v", setting.name, got, setting.want, err)
			}
		}
	}
	var limit, timeout int
	if err := s.db.QueryRow("PRAGMA journal_size_limit").Scan(&limit); err != nil || limit != 16<<20 {
		t.Fatalf("journal_size_limit = %d, %v", limit, err)
	}
	if err := s.db.QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout != 15000 {
		t.Fatalf("write busy_timeout = %d, %v", timeout, err)
	}
	if err := s.cleanupDB.QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout != 0 {
		t.Fatalf("cleanup busy_timeout = %d, %v", timeout, err)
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
