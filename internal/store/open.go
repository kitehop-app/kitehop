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
	"sync"

	"github.com/kitehop-app/kitehop/internal/keystore"
	"github.com/kitehop-app/kitehop/internal/seal"
	_ "modernc.org/sqlite"
)

const (
	databaseName  = "store.db"
	keyPurpose    = "storage-key-check"
	busyTimeoutMS = 15000
)

var (
	ErrInitLock    = errors.New("store: locking new database")
	ErrInitFile    = errors.New("store: creating temporary database file")
	ErrKeyLookup   = errors.New("store: looking up storage key")
	ErrInitSchema  = errors.New("store: initializing database")
	ErrKeySave     = errors.New("store: saving storage key")
	ErrPublish     = errors.New("store: publishing new database")
	ErrKeyMissing  = errors.New("store: storage key missing; existing data cannot be read")
	ErrKeyMismatch = errors.New("store: storage key does not match the database")
	ErrSchema      = errors.New("store: unsupported or incomplete database schema")
)

type Store struct {
	db          *sql.DB
	cleanupDB   *sql.DB
	box         *seal.Box
	storageName string
	dir         string
	stageMu     sync.RWMutex
	stages      map[[32]byte]*os.File
	closed      bool

	inventoryMu sync.Mutex
	inventory   Inventory
}

// Open needs a dedicated private directory. The caller selects the credential
// backend so that a file-based fallback can be reported before use.
func Open(ctx context.Context, dir string, keys keystore.Store) (*Store, error) {
	return open(ctx, dir, keys, true)
}

// OpenExisting never initializes a replacement for a missing database.
func OpenExisting(ctx context.Context, dir string, keys keystore.Store) (*Store, error) {
	return open(ctx, dir, keys, false)
}

func open(ctx context.Context, dir string, keys keystore.Store, create bool) (*Store, error) {
	if dir == "" || keys == nil {
		return nil, errors.New("store: directory and keystore required")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := prepareDir(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, databaseName)
	if _, err := os.Lstat(path); create && errors.Is(err, os.ErrNotExist) {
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
	db, err := connect(path, busyTimeoutMS)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	// Cleanup must not queue behind a reader using the only connection, or
	// wait on SQLite locks. A separate, lazy pool leaves normal writes alone.
	cleanupDB, err := connect(path, 0)
	if err != nil {
		db.Close()
		return nil, err
	}
	cleanupDB.SetMaxOpenConns(1)
	s := &Store{db: db, cleanupDB: cleanupDB, dir: dir}
	if err := s.unlock(ctx, keys); err != nil {
		s.Close()
		return nil, err
	}
	if err := s.removeAbandonedStages(ctx); err != nil && !errors.Is(err, ErrCleanupPending) {
		s.Close()
		return nil, err
	}
	if err := s.removeOrphanBlocks(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	err := errors.Join(s.cleanupDB.Close(), s.db.Close())
	s.stageMu.Lock()
	defer s.stageMu.Unlock()
	s.closed = true
	for token, f := range s.stages {
		err = errors.Join(err, f.Close())
		delete(s.stages, token)
	}
	return err
}

// StorageCredential identifies the key checked on open, without exposing its
// contents. A retired history keeps this credential. A discarded staging
// database can drop it.
func (s *Store) StorageCredential() string { return s.storageName }

var sidecars = []string{"-wal", "-shm", "-journal"}

func prepareDir(dir string) error {
	if err := makePrivateDir(dir); err != nil {
		return err
	}
	return checkPath(dir, os.ModeDir|0o700)
}

// OpenLockFile prepares a private directory and opens a private regular file.
// The caller acquires the lock and closes the file to release it.
func OpenLockFile(path string) (*os.File, error) {
	if err := prepareDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	// Never create a file through a dangling link. Check existing paths before opening them.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if err := checkPath(path, 0o600); err != nil {
		if f != nil {
			f.Close()
		}
		return nil, err
	}
	if f == nil {
		return os.OpenFile(path, os.O_RDWR, 0)
	}
	return f, nil
}

func checkPath(path string, want os.FileMode) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode().Type() != want.Type() {
		return fmt.Errorf("store: unsupported path type at %s: SQLite WAL requires local locking and shared memory; use regular files in a local directory, not links or synced folders such as OneDrive", path)
	}
	ok, err := privateMode(path, info, want)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("store: expected a trusted owner and private permissions (%04o): %s", want.Perm(), path)
	}
	return nil
}

func connect(path string, timeoutMS int) (*sql.DB, error) {
	// Apply connection-local settings even when database/sql replaces a connection.
	return sql.Open("sqlite", sqliteURL(path, "mode=rw&_txlock=immediate"+
		fmt.Sprintf("&_pragma=busy_timeout(%d)", timeoutMS)+
		"&_pragma=secure_delete(ON)&_pragma=synchronous(FULL)"+
		"&_pragma=temp_store(MEMORY)&_pragma=trusted_schema(OFF)&_pragma=journal_size_limit(16777216)"))
}

func sqliteURL(path, query string) string {
	path = filepath.ToSlash(path)
	if path[0] != '/' { // Windows drive letter.
		path = "/" + path
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: query}
	return u.String()
}

// Only initialization needs a separate lock: the database cannot serialize
// creation of its own credential before it exists. Closing releases the lock
// even if the process dies. Publish only a closed, complete database.
func initialize(ctx context.Context, path string, keys keystore.Store, syncDir func(string) error) error {
	lock, err := OpenLockFile(path + ".lock")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInitLock, err)
	}
	defer lock.Close()
	if err := lockFile(lock); err != nil {
		return fmt.Errorf("%w: %w", ErrInitLock, err)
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
		return fmt.Errorf("%w: %w", ErrInitFile, err)
	}
	tmp := f.Name()
	defer func() {
		for _, suffix := range sidecars {
			os.Remove(tmp + suffix)
		}
		os.Remove(tmp)
	}()
	if err := f.Close(); err != nil {
		return fmt.Errorf("%w: %w", ErrInitFile, err)
	}
	var id [16]byte
	rand.Read(id[:])
	name := keyName(id[:])
	if _, err := keys.Get(name); !errors.Is(err, keystore.ErrNotFound) {
		if err == nil {
			return errors.New("store: storage key name already in use")
		}
		return fmt.Errorf("%w: %w", ErrKeyLookup, err)
	}
	key := make([]byte, seal.KeySize)
	rand.Read(key)
	box, err := seal.New(key)
	if err != nil {
		return err
	}
	db, err := connect(tmp, busyTimeoutMS)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInitSchema, err)
	}
	err = createSchema(ctx, db, id[:], box.Seal(keyPurpose, id[:], nil))
	if closeErr := db.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInitSchema, err)
	}
	if err := keys.Set(name, key); err != nil {
		return fmt.Errorf("%w: %w", ErrKeySave, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = keys.Delete(name)
		return fmt.Errorf("%w: %w", ErrPublish, err)
	}
	// Once published, the database needs its key even if syncing fails.
	return syncDir(filepath.Dir(path))
}

func keyName(id []byte) string { return "store/" + hex.EncodeToString(id) }

func (s *Store) unlock(ctx context.Context, keys keystore.Store) error {
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 1 || version > schemaVersion {
		return fmt.Errorf("%w: version %d", ErrSchema, version)
	}
	var mode string
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return err
	}
	if mode != "wal" {
		return fmt.Errorf("%w: expected WAL mode, got %q", ErrSchema, mode)
	}
	id, check, cleanupID, box, err := readStorageBox(ctx, s.db, keys)
	if err != nil {
		return err
	}
	if version != schemaVersion {
		if err := migrate(ctx, s.db, version, id, check, box); err != nil {
			return err
		}
	}
	s.box = box
	s.storageName = keyName(id)
	_ = s.finishCleanup(ctx, cleanupID) // A pinned WAL must not prevent opening the store.
	return nil
}

// readStorageBox verifies the database's storage credential without changing
// the schema, journal or cleanup state.
func readStorageBox(ctx context.Context, db *sql.DB, keys keystore.Store) (id, check, cleanupID []byte, box *seal.Box, err error) {
	if err = db.QueryRowContext(ctx, "SELECT key_id, key_check, cleanup_id FROM settings WHERE singleton = 1").Scan(&id, &check, &cleanupID); err != nil {
		err = fmt.Errorf("%w: key check: %w", ErrSchema, err)
		return
	}
	if len(id) != 16 {
		err = ErrSchema
		return
	}
	key, getErr := keys.Get(keyName(id))
	if errors.Is(getErr, keystore.ErrNotFound) {
		err = ErrKeyMissing
		return
	}
	if getErr != nil {
		err = fmt.Errorf("%w: %w", ErrKeyLookup, getErr)
		return
	}
	box, err = seal.New(key)
	if err != nil {
		err = ErrKeyMismatch
		return
	}
	if p, openErr := box.Open(keyPurpose, id, check); openErr != nil || len(p) != 0 {
		err = ErrKeyMismatch
		return
	}
	return
}
