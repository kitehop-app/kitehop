// Package store persists verified records for one group per directory.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	"github.com/kitehop-app/kitehop/internal/keystore"
	"github.com/kitehop-app/kitehop/internal/seal"
	_ "modernc.org/sqlite"
)

const (
	databaseName = "store.db"
	keyPurpose   = "storage-key-check"
)

var (
	ErrKeyMissing  = errors.New("store: storage key missing; existing data cannot be read")
	ErrKeyMismatch = errors.New("store: storage key does not match the database")
	ErrSchema      = errors.New("store: unsupported or incomplete database schema")
)

type Store struct {
	db  *sql.DB
	box *seal.Box
}

// Open needs a dedicated private directory. The caller selects the credential
// backend so that a file-based fallback can be reported before use.
func Open(ctx context.Context, dir string, keys keystore.Store) (*Store, error) {
	if dir == "" || keys == nil {
		return nil, errors.New("store: directory and keystore required")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := makePrivateDir(dir); err != nil {
		return nil, err
	}
	if err := checkPath(dir, os.ModeDir|0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, databaseName)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		if err := initialize(ctx, path, keys, syncDir); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if err := checkPath(path, 0o600); err != nil {
		return nil, err
	}
	for _, suffix := range sidecars {
		if err := checkPath(path+suffix, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	db, err := connect(path)
	if err != nil {
		return nil, err
	}
	box, err := unlock(ctx, db, keys)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, box: box}, nil
}

func (s *Store) Close() error { return s.db.Close() }

var sidecars = []string{"-wal", "-shm", "-journal"}

func checkPath(path string, want os.FileMode) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode().Type() != want.Type() {
		return fmt.Errorf("store: unexpected file type: %s", path)
	}
	ok, err := privateMode(path, info, want)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("store: expected a private, user-owned path (%04o): %s", want.Perm(), path)
	}
	return nil
}

func connect(path string) (*sql.DB, error) {
	path = filepath.ToSlash(path)
	if path[0] != '/' { // Windows drive letter.
		path = "/" + path
	}
	// Apply connection-local settings even when database/sql replaces a connection.
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw&_txlock=immediate" +
		"&_pragma=busy_timeout(15000)&_pragma=secure_delete(ON)&_pragma=synchronous(FULL)" +
		"&_pragma=temp_store(MEMORY)&_pragma=trusted_schema(OFF)&_pragma=journal_size_limit(16777216)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// Only initialization needs a separate lock: the database cannot serialize
// creation of its own credential before it exists. Closing releases the lock
// even if the process dies. Publish only a closed, complete database.
func initialize(ctx context.Context, path string, keys keystore.Store, syncDir func(string) error) error {
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := checkPath(lock.Name(), 0o600); err != nil {
		return err
	}
	if err := lockFile(lock); err != nil {
		return err
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return err // Another opener may have just published it.
	}
	for _, suffix := range sidecars {
		if _, err := os.Lstat(path + suffix); err == nil {
			return fmt.Errorf("%w: orphaned %s", ErrSchema, suffix)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		for _, suffix := range sidecars {
			os.Remove(tmp + suffix)
		}
		os.Remove(tmp)
	}()
	if err := f.Close(); err != nil {
		return err
	}
	var id [16]byte
	rand.Read(id[:])
	name := keyName(id[:])
	if _, err := keys.Get(name); !errors.Is(err, keystore.ErrNotFound) {
		if err == nil {
			return errors.New("store: storage key name already in use")
		}
		return fmt.Errorf("store: looking up storage key: %w", err)
	}
	key := make([]byte, seal.KeySize)
	rand.Read(key)
	box, err := seal.New(key)
	if err != nil {
		return err
	}
	db, err := connect(tmp)
	if err != nil {
		return err
	}
	err = createSchema(ctx, db, id[:], box.Seal(keyPurpose, id[:], nil))
	if closeErr := db.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := keys.Set(name, key); err != nil {
		return fmt.Errorf("store: saving storage key: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = keys.Delete(name)
		return err
	}
	// Once published, the database needs its key even if syncing fails.
	return syncDir(filepath.Dir(path))
}

func keyName(id []byte) string { return "store/" + hex.EncodeToString(id) }

func unlock(ctx context.Context, db *sql.DB, keys keystore.Store) (*seal.Box, error) {
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return nil, err
	}
	if version < 1 || version > schemaVersion {
		return nil, fmt.Errorf("%w: version %d", ErrSchema, version)
	}
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return nil, err
	}
	if mode != "wal" {
		return nil, fmt.Errorf("%w: expected WAL mode, got %q", ErrSchema, mode)
	}
	var id, check, cleanupID []byte
	if err := db.QueryRowContext(ctx, "SELECT key_id, key_check, cleanup_id FROM settings WHERE singleton = 1").Scan(&id, &check, &cleanupID); err != nil {
		return nil, fmt.Errorf("%w: key check: %w", ErrSchema, err)
	}
	if len(id) != 16 {
		return nil, ErrSchema
	}
	key, err := keys.Get(keyName(id))
	if errors.Is(err, keystore.ErrNotFound) {
		return nil, ErrKeyMissing
	}
	if err != nil {
		return nil, fmt.Errorf("store: reading storage key: %w", err)
	}
	box, err := seal.New(key)
	if err != nil {
		return nil, ErrKeyMismatch
	}
	if p, err := box.Open(keyPurpose, id, check); err != nil || len(p) != 0 {
		return nil, ErrKeyMismatch
	}
	if version != schemaVersion {
		if err := migrate(ctx, db, version, id, check); err != nil {
			return nil, err
		}
	}
	retryCleanup(ctx, db, cleanupID)
	return box, nil
}
