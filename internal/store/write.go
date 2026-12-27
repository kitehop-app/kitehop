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

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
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

// Change describes a single committed message write. Deleted is true only
// when an item enters the deleted state (including a late arrival).
type Change struct {
	Inserted, Filled, Deleted, Gap bool
}

// SaveMessage reports changes from inside the same transaction as the write.
func (s *Store) SaveMessage(ctx context.Context, r Record) (Change, error) {
	if r.Kind < Item {
		return Change{}, ErrInvalidRecord
	}
	var change Change
	err := s.write(ctx, func(b *batch) error {
		b.change = &change
		if err := b.put(ctx, r, canAdvance(r.TimeMS, time.Now().UnixMilli())); err != nil {
			return err
		}
		if !change.Inserted || r.Seq == 1 {
			return nil
		}
		// Only an extension beyond the previous tail can expose a new gap.
		return b.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM records
			WHERE log_id = ? AND seq >= ? AND id != ?)`, r.LogID[:], r.Seq-1, r.ID[:]).Scan(&change.Gap)
	})
	if err != nil && !errors.Is(err, ErrCleanupPending) {
		return Change{}, err
	}
	return change, err
}

// NewLogID starts an independent sequence of local messages.
func NewLogID() (id [16]byte) {
	rand.Read(id[:])
	return id
}

// Append reserves the sequence and time while build signs the local message.
// build must not reenter the store. Only a committed message consumes a number.
func (s *Store) Append(ctx context.Context, logID [16]byte, build func(seq, timeMS int64) (Record, error)) ([32]byte, error) {
	id, _, err := s.AppendMessage(ctx, logID, build)
	return id, err
}

// AppendMessage is Append with the committed change for notification.
func (s *Store) AppendMessage(ctx context.Context, logID [16]byte, build func(seq, timeMS int64) (Record, error)) ([32]byte, Change, error) {
	return s.appendMessage(ctx, logID, build, nil)
}

func (s *Store) appendMessage(ctx context.Context, logID [16]byte, build func(seq, timeMS int64) (Record, error), file *StagedFile) ([32]byte, Change, error) {
	var id [32]byte
	var change Change
	err := s.write(ctx, func(b *batch) error {
		b.change = &change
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
		ms, err := nextTime(seen)
		if err != nil {
			return err
		}
		r, err := build(seq, ms)
		if err != nil {
			return err
		}
		if r.LogID != logID || r.Seq != seq || r.TimeMS != ms || r.Payload == nil {
			return ErrInvalidRecord
		}
		id = r.ID
		if err := b.put(ctx, r, true); err != nil {
			return err
		}
		if file != nil {
			return b.publishFile(ctx, r, file)
		}
		return nil
	})
	if err != nil && !errors.Is(err, ErrCleanupPending) {
		return [32]byte{}, Change{}, err
	}
	return id, change, err
}

func nextTime(seen sql.NullInt64) (int64, error) {
	ms := time.Now().UnixMilli()
	if !seen.Valid || seen.Int64 < ms {
		return ms, nil
	}
	if seen.Int64 == math.MaxInt64 {
		return 0, ErrTimeExhausted
	}
	return seen.Int64 + 1, nil
}

func canAdvance(ms, now int64) bool {
	const skew = 600000
	return now > math.MaxInt64-skew || ms <= now+skew
}

type batch struct {
	*sql.Tx
	s         *Store
	cleanupID []byte
	change    *Change
}

func (s *Store) write(ctx context.Context, run func(*batch) error) error {
	id, err := s.commit(ctx, run)
	if err != nil {
		return err
	}
	return s.finishCleanup(ctx, id)
}

// Separate the durable state change from any slower filesystem cleanup.
func (s *Store) commit(ctx context.Context, run func(*batch) error) ([]byte, error) {
	// BEGIN IMMEDIATE takes the writer lock before any state or sequence reads.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	b := &batch{Tx: tx, s: s}
	if err := run(b); err != nil {
		return nil, err
	}
	if b.cleanupID != nil {
		if _, err := tx.ExecContext(ctx, "UPDATE settings SET cleanup_id = ?", b.cleanupID); err != nil {
			return nil, err
		}
	}
	return b.cleanupID, tx.Commit()
}

const selectCleanupID = "SELECT cleanup_id FROM settings WHERE singleton = 1"

// Cleanup retries a committed deletion's checkpoint without waiting for locks.
// It returns ErrCleanupPending if a reader pins the WAL, or nil if no work remains.
func (s *Store) Cleanup(ctx context.Context) error {
	var id []byte
	if err := s.cleanupDB.QueryRowContext(ctx, selectCleanupID).Scan(&id); err != nil {
		var e *sqlite.Error
		if errors.As(err, &e) {
			switch e.Code() & 0xff { // Include extended busy and locked codes.
			case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED:
				return fmt.Errorf("%w: %w", ErrCleanupPending, err)
			}
		}
		return err
	}
	return s.finishCleanup(ctx, id)
}

// secure_delete clears freed cells, but older WAL frames can still contain
// ciphertext until a successful truncating checkpoint.
func (s *Store) finishCleanup(ctx context.Context, id []byte) error {
	if id == nil {
		return nil
	}
	// An in-use directory must not defer cleanup of unrelated ciphertext.
	blocksErr := s.cleanReleasedBlocks(ctx)
	var busy, frames, copied int
	walErr := s.cleanupDB.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &copied)
	if blocksErr != nil || walErr != nil {
		return errors.Join(ErrCleanupPending, blocksErr, walErr)
	}
	// Outside WAL mode SQLite reports (0, -1, -1), not a truncation.
	if busy != 0 || frames != 0 || copied != 0 {
		return ErrCleanupPending
	}
	// Never clear a newer deletion committed by another writer.
	if _, err := s.cleanupDB.ExecContext(ctx, "UPDATE settings SET cleanup_id = NULL WHERE cleanup_id = ?", id); err != nil {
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
		if b.change != nil {
			b.change.Filled = true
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
		if b.change != nil {
			b.change.Inserted, b.change.Deleted = true, deleted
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
	if err == nil && r.Kind == Item && r.Payload != nil {
		return b.indexFile(ctx, r)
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
		if err := b.deleteFile(ctx, *r.DeleteTarget); err != nil {
			return err
		}
		if b.change != nil {
			b.change.Deleted = true
		}
		b.cleanupID = r.ID[:]
	}
	return err
}
