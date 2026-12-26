package home

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/kitehop-app/kitehop/internal/store"
)

// Addresses are local preferences, not replicated membership records.
func (h *Home) Addresses(ctx context.Context) ([]string, error) {
	var addresses []string
	err := h.db.UpdateLocal(ctx, func(tx *store.LocalTx) error {
		b, err := tx.Get("addresses")
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return json.Unmarshal(b, &addresses)
	})
	return addresses, err
}

func (h *Home) SaveAddresses(ctx context.Context, addresses []string) error {
	return h.db.UpdateLocal(ctx, func(tx *store.LocalTx) error {
		return put(tx, "addresses", addresses)
	})
}
