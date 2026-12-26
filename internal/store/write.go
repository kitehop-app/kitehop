package store

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"
)

var (
	ErrSeqExhausted  = errors.New("store: log sequence exhausted")
	ErrTimeExhausted = errors.New("store: message clock exhausted")
	// ErrCleanupPending means the deletion committed. Retry Cleanup, not the write.
	ErrCleanupPending = errors.New("store: deletion committed; WAL cleanup pending")
)

// Save atomically inserts a batch, fills absent payloads and applies deletions.
// Supplying a verified complete copy is the only way to fill a missing payload.
func (s *Store) Save(ctx context.Context, records ...Record) error {
	return s.write(ctx, func(b *batch) error {
		now := time.Now().UnixMilli()
		for _, r := range records {
			if err := b.put(ctx, r, canAdvance(r.TimeMS, now)); err != nil {
				return err
			}
		}
		return nil
	})
}

// NewLogID is called once per writing process on its first local message.
func NewLogID() (id [16]byte) {
	rand.Read(id[:])
	return id
}

// Append reserves the sequence and time while build signs the local message.
// build must not reenter the store. Only a committed message consumes a number.
func (s *Store) Append(ctx context.Context, logID [16]byte, build func(seq, timeMS int64) (Record, error)) ([32]byte, error) {
	var id [32]byte
	err := s.write(ctx, func(b *batch) error {
		var seq int64
		var seen sql.NullInt64
		err := b.QueryRowContext(ctx, `SELECT coalesce((SELECT max(seq) FROM records WHERE log_id = ?), 0), max_time
			FROM settings WHERE singleton = 1`, logID[:]).Scan(&seq, &seen)
		if err != nil {
			return err
		}
		if seq == math.MaxInt64 {
			return ErrSeqExhausted
		}
		seq++
		ms := time.Now().UnixMilli()
		if seen.Valid && seen.Int64 >= ms {
			if seen.Int64 == math.MaxInt64 {
				return ErrTimeExhausted
			}
			ms = seen.Int64 + 1
		}
		r, err := build(seq, ms)
		if err != nil {
			return err
		}
		if r.LogID != logID || r.Seq != seq || r.TimeMS != ms || r.Payload == nil {
			return ErrInvalidRecord
		}
		id = r.ID
		return b.put(ctx, r, true)
	})
	if err != nil && !errors.Is(err, ErrCleanupPending) {
		return [32]byte{}, err
	}
	return id, err
}

func canAdvance(ms, now int64) bool {
	const skew = 600000
	return now > math.MaxInt64-skew || ms <= now+skew
}

type batch struct {
	*sql.Tx
	s         *Store
	cleanupID []byte
}

func (s *Store) write(ctx context.Context, run func(*batch) error) error {
	// BEGIN IMMEDIATE takes the writer lock before any state or sequence reads.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	b := &batch{Tx: tx, s: s}
	if err := run(b); err != nil {
		return err
	}
	var pending []byte
	if b.cleanupID != nil {
		if _, err := tx.ExecContext(ctx, "UPDATE settings SET cleanup_id = ?", b.cleanupID); err != nil {
			return err
		}
	} else if err := tx.QueryRowContext(ctx, selectCleanupID).Scan(&pending); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if b.cleanupID != nil {
		return finishCleanup(ctx, s.db, b.cleanupID)
	}
	retryCleanup(ctx, s.db, pending)
	return nil
}

const selectCleanupID = "SELECT cleanup_id FROM settings WHERE singleton = 1"

// Cleanup retries the checkpoint for a committed deletion. It is safe to call
// when nothing is pending. A pinned reader can still cause ErrCleanupPending.
func (s *Store) Cleanup(ctx context.Context) error {
	var id []byte
	if err := s.db.QueryRowContext(ctx, selectCleanupID).Scan(&id); err != nil {
		return err
	}
	return finishCleanup(ctx, s.db, id)
}

// Don't make Open or an unrelated write wait for the full busy timeout.
// The marker stays set if a reader still prevents truncation.
func retryCleanup(ctx context.Context, db *sql.DB, id []byte) {
	if id == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	_ = finishCleanup(ctx, db, id)
}

// secure_delete clears freed cells, but older WAL frames can still contain
// ciphertext until a successful truncating checkpoint.
func finishCleanup(ctx context.Context, db *sql.DB, id []byte) error {
	if id == nil {
		return nil
	}
	var busy, frames, copied int
	if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &copied); err != nil {
		return fmt.Errorf("%w: %w", ErrCleanupPending, err)
	}
	// Outside WAL mode SQLite reports (0, -1, -1), not a truncation.
	if busy != 0 || frames != 0 || copied != 0 {
		return ErrCleanupPending
	}
	// Never clear a newer deletion committed by another writer.
	if _, err := db.ExecContext(ctx, "UPDATE settings SET cleanup_id = NULL WHERE cleanup_id = ?", id); err != nil {
		return fmt.Errorf("%w: %w", ErrCleanupPending, err)
	}
	return nil
}

func (b *batch) put(ctx context.Context, r Record, advance bool) error {
	if err := r.validate(); err != nil {
		return err
	}
	var logID, seq any
	if r.Kind >= Item {
		logID, seq = r.LogID[:], r.Seq
	}
	var hash []byte
	var missing, same bool
	err := b.QueryRowContext(ctx, `SELECT payload_hash, payload IS NULL AND deleted = 0,
		header = ? AND log_id IS ? AND seq IS ? AND kind = ? AND author = ? AND time_ms = ?
		FROM records WHERE id = ?`, r.Header, logID, seq, r.Kind, r.Author[:], r.TimeMS, r.ID[:]).Scan(&hash, &missing, &same)
	switch {
	case err == nil:
		if !same || subtle.ConstantTimeCompare(hash, r.PayloadHash[:]) != 1 {
			return ErrInvalidRecord
		}
		if !missing || r.Payload == nil {
			return nil
		}
		object, targetID := b.s.encrypt(r)
		_, err = b.ExecContext(ctx, `UPDATE records SET payload = ?, target_id = ? WHERE id = ?`, object, targetID, r.ID[:])
	case errors.Is(err, sql.ErrNoRows):
		var deleted bool
		if r.Kind == Item {
			err = b.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM records WHERE target_id = ?)", r.ID[:]).Scan(&deleted)
			if err != nil {
				return err
			}
			if deleted {
				r.Payload = nil
			}
		}
		object, targetID := b.s.encrypt(r)
		_, err = b.ExecContext(ctx, `INSERT INTO records
			(id, header, signature, payload_hash, log_id, seq, kind, author, time_ms, payload, deleted, target_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, r.ID[:], r.Header, r.Signature, r.PayloadHash[:],
			logID, seq, r.Kind, r.Author[:], r.TimeMS, object, deleted, targetID)
		if err == nil && advance {
			_, err = b.ExecContext(ctx, "UPDATE settings SET max_time = ? WHERE max_time IS NULL OR max_time < ?", r.TimeMS, r.TimeMS)
		}
	}
	if err != nil || r.DeleteTarget == nil {
		return err
	}
	res, err := b.ExecContext(ctx, `UPDATE records SET deleted = 1, payload = NULL
		WHERE id = ? AND kind = ? AND deleted = 0`, r.DeleteTarget[:], Item)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if n > 0 {
		b.cleanupID = r.ID[:]
	}
	return err
}
