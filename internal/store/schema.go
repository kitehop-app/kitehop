package store

import (
	"context"
	"database/sql"
	"errors"
)

const schemaVersion = 2

const schemaV2 = `
CREATE TABLE local_state (
    name TEXT PRIMARY KEY,
    object BLOB NOT NULL
) STRICT;
PRAGMA user_version = 2;`

const schemaV1 = `
CREATE TABLE settings (
    singleton INTEGER PRIMARY KEY CHECK(singleton = 1),
    key_id BLOB NOT NULL CHECK(length(key_id) = 16),
    key_check BLOB NOT NULL,
    cleanup_id BLOB,
    max_time INTEGER
) STRICT;
CREATE TABLE records (
    id BLOB PRIMARY KEY CHECK(length(id) = 32),
    header BLOB NOT NULL,
    signature BLOB NOT NULL,
    payload_hash BLOB NOT NULL CHECK(length(payload_hash) = 32),
    log_id BLOB,
    seq INTEGER,
    kind INTEGER NOT NULL CHECK(kind > 0),
    author BLOB NOT NULL CHECK(length(author) = 32),
    time_ms INTEGER NOT NULL,
    payload BLOB,
    deleted INTEGER NOT NULL CHECK(deleted IN (0, 1)),
    target_id BLOB CHECK(length(target_id) = 32),
    CHECK((kind IN (1, 2) AND log_id IS NULL AND seq IS NULL AND payload IS NOT NULL)
       OR (kind >= 3 AND log_id IS NOT NULL AND length(log_id) = 16 AND seq IS NOT NULL AND seq > 0)),
    CHECK(deleted = 0 OR (kind = 3 AND payload IS NULL)),
    CHECK((target_id IS NOT NULL) = (kind = 4 AND payload IS NOT NULL))
) STRICT;
CREATE INDEX log_order ON records(log_id, seq, id) WHERE log_id IS NOT NULL;
CREATE INDEX device_records ON records(id) WHERE log_id IS NULL;
CREATE INDEX delete_targets ON records(target_id) WHERE target_id IS NOT NULL;
CREATE INDEX missing_payload ON records(id) WHERE payload IS NULL AND deleted = 0;
CREATE INDEX display_order ON records(time_ms, id) WHERE kind = 3 AND payload IS NOT NULL;
PRAGMA user_version = 1;`

func createSchema(ctx context.Context, db *sql.DB, id, check []byte) error {
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode = WAL").Scan(&mode); err != nil {
		return err
	}
	if mode != "wal" {
		return errors.New("store: WAL mode unavailable")
	}
	return migrate(ctx, db, 0, id, check)
}

// Version zero is reserved for a new, unpublished database.
func migrate(ctx context.Context, db *sql.DB, from int, id, check []byte) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
		return err
	}
	if current == schemaVersion {
		return nil
	}
	if current != from {
		return ErrSchema
	}
	switch current {
	case 0:
		if _, err := tx.ExecContext(ctx, schemaV1); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO settings(singleton, key_id, key_check) VALUES(1, ?, ?)", id, check); err != nil {
			return err
		}
		fallthrough
	case 1:
		if _, err := tx.ExecContext(ctx, schemaV2); err != nil {
			return err
		}
	default:
		return ErrSchema
	}
	return tx.Commit()
}
