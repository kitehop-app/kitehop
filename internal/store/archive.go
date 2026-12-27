package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kitehop-app/kitehop/internal/keystore"
)

// ErrArchive means a stored history is not a finished, immutable archive.
var ErrArchive = errors.New("store: archive is incomplete or mutable")

// Archive provides read-only access to a closed local history. It exposes no
// write operations, and it never creates, migrates or cleans up a database.
type Archive struct {
	store   *Store
	version int
}

// PrepareArchive releases the final SQLite connections so the last writer
// checkpoints and removes its sidecars. The caller must have drained all
// users. If publication fails, either pool can reconnect normally.
func (s *Store) PrepareArchive(ctx context.Context) error {
	if err := s.Cleanup(ctx); err != nil {
		return err
	}
	for _, db := range []*sql.DB{s.cleanupDB, s.db} {
		db.SetMaxIdleConns(0)
		db.SetMaxIdleConns(1)
	}
	return nil
}

// StorageCredential identifies the verified archive even if two histories
// belong to the same conversation.
func (a *Archive) StorageCredential() string { return a.store.storageName }

// OpenArchive opens only a fully checkpointed existing database. The caller
// supplies the storage-key backend, never an identity or signing credential.
func OpenArchive(ctx context.Context, dir string, keys keystore.Store) (*Archive, error) {
	if dir == "" || keys == nil {
		return nil, errors.New("store: directory and keystore required")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := checkPath(dir, os.ModeDir|0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, databaseName)
	if err := checkPath(path, 0o600); err != nil {
		return nil, err
	}
	for _, suffix := range sidecars {
		if _, err := os.Lstat(path + suffix); err == nil {
			return nil, fmt.Errorf("%w: %s exists", ErrArchive, suffix)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	db, err := connectArchive(path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, dir: dir}
	a := &Archive{store: s}
	if err := a.unlockArchive(ctx, keys); err != nil {
		db.Close()
		return nil, err
	}
	return a, nil
}

func connectArchive(path string) (*sql.DB, error) {
	return sql.Open("sqlite", sqliteURL(path, "mode=ro&immutable=1&_pragma=temp_store(MEMORY)"+
		"&_pragma=query_only(1)&_pragma=trusted_schema(OFF)"))
}

func (a *Archive) unlockArchive(ctx context.Context, keys keystore.Store) error {
	s := a.store
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 2 || version > schemaVersion {
		return fmt.Errorf("%w: version %d", ErrSchema, version)
	}
	id, _, cleanupID, box, err := readStorageBox(ctx, s.db, keys)
	if err != nil {
		return err
	}
	if cleanupID != nil {
		return ErrArchive
	}
	s.box = box
	s.storageName = keyName(id)
	a.version = version
	return nil
}

// Close releases the read-only database handle.
func (a *Archive) Close() error { return a.store.db.Close() }

// Devices returns the archived device records for computing original
// visibility. Returned records are decrypted and validated.
func (a *Archive) Devices(ctx context.Context) ([]Record, error) {
	return a.store.Devices(ctx)
}

// History returns archived complete items in display order. The caller may
// filter authors according to the archived device records.
func (a *Archive) History(ctx context.Context, after *Cursor, limit int, reachable func([32]byte) bool) ([]Record, error) {
	return a.store.History(ctx, after, limit, reachable)
}
