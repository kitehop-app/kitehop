package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"maps"

	"github.com/kitehop-app/kitehop/internal/logset"
)

// Inventory fixes the message headers at one commit without keeping a read
// transaction open. Use Get for current content, even for an older inventory.
type Inventory struct {
	Hash    [32]byte
	db      *Store
	through int64
	logs    map[[16]byte]logset.Summary
}

// Summaries returns an independent copy of the nonempty log table.
func (x Inventory) Summaries() map[[16]byte]logset.Summary {
	return maps.Clone(x.logs)
}

// Log loads only the requested log, in sequence and record ID order.
func (x Inventory) Log(ctx context.Context, id [16]byte) (Log, error) {
	if _, ok := x.logs[id]; !ok {
		return Log{ID: id}, nil
	}
	logs, err := x.db.logs(ctx, "WHERE log_id = ? AND rowid <= ?", id[:], x.through)
	if err != nil {
		return Log{}, err
	}
	if len(logs) != 1 {
		return Log{}, ErrInvalidRecord
	}
	return logs[0], nil
}

// Inventory reuses unchanged summaries across connections. Headers are
// append-only: even a deletion just updates content. SQLite assigns increasing
// rowids, so the same fence covers out-of-order inserts and other writers.
func (s *Store) Inventory(ctx context.Context) (Inventory, error) {
	s.inventoryMu.Lock()
	defer s.inventoryMu.Unlock()
	var through int64
	if err := s.db.QueryRowContext(ctx, "SELECT coalesce(max(rowid), 0) FROM records").Scan(&through); err != nil {
		return Inventory{}, err
	}
	prev := s.inventory
	if prev.db != nil && prev.through == through {
		return prev, nil
	}
	// Discover changed logs by insertion order, then stream their headers
	// from the covering log_order index. Never collect positions here.
	rows, err := s.db.QueryContext(ctx, `SELECT log_id, seq, id FROM records
		WHERE log_id IN (SELECT log_id FROM records NOT INDEXED
			WHERE rowid > ? AND rowid <= ? AND log_id IS NOT NULL)
		AND rowid <= ? ORDER BY log_id, seq, id`, prev.through, through, through)
	if err != nil {
		return Inventory{}, err
	}
	defer rows.Close()
	x := Inventory{db: s, through: through, logs: prev.Summaries()}
	if x.logs == nil {
		x.logs = make(map[[16]byte]logset.Summary)
	}
	var logID, id sql.RawBytes
	var seq int64
	var key [16]byte
	var summary logset.Summary
	var started bool
	h := sha256.New()
	finish := func() {
		if started {
			h.Sum(summary.Digest[:0])
			x.logs[key] = summary
		}
	}
	for rows.Next() {
		if err := rows.Scan(&logID, &seq, &id); err != nil {
			return Inventory{}, err
		}
		if len(logID) != 16 || len(id) != 32 {
			return Inventory{}, ErrInvalidRecord
		}
		if key != [16]byte(logID) {
			finish()
			key, summary = [16]byte(logID), logset.Summary{}
			h.Reset()
		}
		started = true
		if seq-summary.Contiguous == 1 {
			summary.Contiguous = seq
		}
		h.Write(id)
	}
	if err := rows.Err(); err != nil {
		return Inventory{}, err
	}
	finish()
	x.Hash = logset.InventoryHash(x.logs)
	s.inventory = x
	return x, nil
}
