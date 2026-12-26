package store

import (
	"context"
	"database/sql"
	"time"
)

// LocalTx ties encrypted local state to the device records it describes.
// Names are plaintext indexes. Values are authenticated against their names.
type LocalTx struct {
	ctx context.Context
	b   *batch
}

// UpdateLocal takes the writer lock before reading. Do not reenter the store
// or retain tx after the callback returns.
func (s *Store) UpdateLocal(ctx context.Context, fn func(tx *LocalTx) error) error {
	return s.write(ctx, func(b *batch) error { return fn(&LocalTx{ctx, b}) })
}

func (tx *LocalTx) Get(name string) ([]byte, error) {
	var object []byte
	if err := tx.b.QueryRowContext(tx.ctx, "SELECT object FROM local_state WHERE name = ?", name).Scan(&object); err != nil {
		return nil, err
	}
	return tx.b.s.box.Open("local-state", []byte(name), object)
}

func (tx *LocalTx) Put(name string, value []byte) error {
	object := tx.b.s.box.Seal("local-state", []byte(name), value)
	_, err := tx.b.ExecContext(tx.ctx, `INSERT INTO local_state(name, object) VALUES(?, ?)
		ON CONFLICT(name) DO UPDATE SET object = excluded.object`, name, object)
	return err
}

func (tx *LocalTx) Devices() ([]Record, error) {
	rows, err := tx.b.QueryContext(tx.ctx, selectDevices)
	if err != nil {
		return nil, err
	}
	return tx.b.s.collect(rows, 0, nil)
}

func (tx *LocalTx) NextTime() (int64, error) {
	var seen sql.NullInt64
	if err := tx.b.QueryRowContext(tx.ctx, "SELECT max_time FROM settings WHERE singleton = 1").Scan(&seen); err != nil {
		return 0, err
	}
	return nextTime(seen)
}

func (tx *LocalTx) SaveDevices(rows []Record) error {
	now := time.Now().UnixMilli()
	for _, r := range rows {
		if r.Kind != DeviceAdd && r.Kind != DeviceRemove {
			return ErrInvalidRecord
		}
		if err := tx.b.put(tx.ctx, r, canAdvance(r.TimeMS, now)); err != nil {
			return err
		}
	}
	return nil
}
