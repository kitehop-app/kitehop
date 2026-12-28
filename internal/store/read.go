package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
)

const selectRecords = `SELECT id, header, signature, payload_hash, log_id, coalesce(seq, 0),
	kind, author, time_ms, payload, payload IS NOT NULL, deleted FROM records `

// Get reads the current content state, including for IDs from an older snapshot.
// A missing record returns sql.ErrNoRows.
func (s *Store) Get(ctx context.Context, id [32]byte) (Record, error) {
	return s.scan(s.db.QueryRowContext(ctx, selectRecords+"WHERE id = ?", id[:]))
}

func (s *Store) scan(row interface{ Scan(...any) error }) (Record, error) {
	var r Record
	var id, hash, logID, author, object []byte
	var present, deleted bool
	if err := row.Scan(&id, &r.Header, &r.Signature, &hash, &logID, &r.Seq,
		&r.Kind, &author, &r.TimeMS, &object, &present, &deleted); err != nil {
		return Record{}, err
	}
	if len(id) != 32 || len(hash) != 32 || len(author) != 32 || (r.Kind >= Item && len(logID) != 16) {
		return Record{}, ErrInvalidRecord
	}
	r.ID, r.PayloadHash, r.Author = [32]byte(id), [32]byte(hash), [32]byte(author)
	copy(r.LogID[:], logID)
	switch {
	case deleted:
		if present || r.Kind != Item {
			return Record{}, ErrInvalidRecord
		}
		r.State = Deleted
	case present:
		if err := s.decrypt(&r, object); err != nil {
			return Record{}, err
		}
	default:
		r.State = Missing
	}
	if err := r.validate(); err != nil {
		return Record{}, err
	}
	return r, nil
}

type Position struct {
	Seq int64
	ID  [32]byte
}

type Log struct {
	ID        [16]byte
	Positions []Position
}

// After returns all positions beyond seq, including gaps and same-sequence forks.
func (l Log) After(seq int64) []Position {
	i := sort.Search(len(l.Positions), func(i int) bool { return l.Positions[i].Seq > seq })
	return l.Positions[i:]
}

// Logs takes one ordered snapshot of all message headers, never their payloads.
func (s *Store) Logs(ctx context.Context) ([]Log, error) {
	return s.logs(ctx, "WHERE log_id IS NOT NULL")
}

func (s *Store) logs(ctx context.Context, where string, args ...any) ([]Log, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT log_id, seq, id FROM records "+where+" ORDER BY log_id, seq, id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var logs []Log
	for rows.Next() {
		var logID, id []byte
		var seq int64
		if err := rows.Scan(&logID, &seq, &id); err != nil {
			return nil, err
		}
		if len(logID) != 16 || len(id) != 32 {
			return nil, ErrInvalidRecord
		}
		if len(logs) == 0 || logs[len(logs)-1].ID != [16]byte(logID) {
			logs = append(logs, Log{ID: [16]byte(logID)})
		}
		l := &logs[len(logs)-1]
		l.Positions = append(l.Positions, Position{Seq: seq, ID: [32]byte(id)})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return logs, nil
}

// After visits a log tail without pinning old payloads or a read transaction
// across calls to visit. For an existing snapshot use Log.After and Get.
func (s *Store) After(ctx context.Context, logID [16]byte, seq int64, visit func(Record) error) error {
	logs, err := s.logs(ctx, "WHERE log_id = ? AND seq > ?", logID[:], seq)
	if err != nil || len(logs) == 0 {
		return err
	}
	for _, p := range logs[0].Positions {
		r, err := s.Get(ctx, p.ID)
		if err != nil {
			return err
		}
		if err := visit(r); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Missing(ctx context.Context) ([][32]byte, error) {
	return s.MissingVisible(ctx, nil)
}

// MissingVisible applies a precomputed membership snapshot without
// acquiring a network lock while a database cursor is held.
func (s *Store) MissingVisible(ctx context.Context, visible func([]byte) bool) ([][32]byte, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,header FROM records WHERE payload IS NULL AND deleted = 0 ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids [][32]byte
	for rows.Next() {
		var id, header []byte
		if err := rows.Scan(&id, &header); err != nil {
			return nil, err
		}
		if len(id) != 32 {
			return nil, ErrInvalidRecord
		}
		if visible == nil || visible(header) {
			ids = append(ids, [32]byte(id))
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

const selectDevices = selectRecords + "WHERE log_id IS NULL ORDER BY id"

func (s *Store) Devices(ctx context.Context) ([]Record, error) {
	rows, err := s.db.QueryContext(ctx, selectDevices)
	if err != nil {
		return nil, err
	}
	return s.collect(rows, 0, nil)
}

type Cursor struct {
	TimeMS int64
	ID     [32]byte
}

// History returns complete items strictly after the cursor in display order.
// reachable is the caller's current membership predicate; nil selects all authors.
func (s *Store) History(ctx context.Context, after *Cursor, limit int, reachable func([32]byte) bool) ([]Record, error) {
	if limit <= 0 {
		return nil, errors.New("store: history limit must be positive")
	}
	q := selectRecords + "WHERE kind = 3 AND payload IS NOT NULL"
	var args []any
	if after != nil {
		q += " AND (time_ms, id) > (?, ?)"
		args = []any{after.TimeMS, after.ID[:]}
	}
	rows, err := s.db.QueryContext(ctx, q+" ORDER BY time_ms, id", args...)
	if err != nil {
		return nil, err
	}
	return s.collect(rows, limit, reachable)
}

// Recent reads a bounded page newest-first. The full key keeps identical
// timestamps stable across pages, including after a deletion.
func (s *Store) Recent(ctx context.Context, before *Cursor, limit int, reachable func([32]byte) bool) ([]Record, error) {
	if limit <= 0 {
		return nil, errors.New("store: history limit must be positive")
	}
	q := selectRecords + "WHERE kind = 3 AND payload IS NOT NULL"
	var args []any
	if before != nil {
		q += " AND (time_ms, id) < (?, ?)"
		args = []any{before.TimeMS, before.ID[:]}
	}
	rows, err := s.db.QueryContext(ctx, q+" ORDER BY time_ms DESC, id DESC", args...)
	if err != nil {
		return nil, err
	}
	return s.collect(rows, limit, reachable)
}

func (s *Store) collect(rows *sql.Rows, limit int, reachable func([32]byte) bool) ([]Record, error) {
	defer rows.Close()
	var records []Record
	for rows.Next() {
		r, err := s.scan(rows)
		if err != nil {
			return nil, err
		}
		if reachable != nil && !reachable(r.Author) {
			continue
		}
		records = append(records, r)
		if len(records) == limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return records, nil
}
