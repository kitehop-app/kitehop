package home

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/members"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

type admission struct {
	Attempt
	Group Group
	Added *[32]byte
}

func (a Attempt) index() string {
	h := sha256.New()
	h.Write(a.OldID[:])
	h.Write(a.NewID[:])
	h.Write(a.Commitment[:])
	return "admission/" + hex.EncodeToString(h.Sum(nil))
}

func (a Attempt) read(tx *store.LocalTx) (admission, error) {
	var entry admission
	b, err := tx.Get(a.index())
	if err != nil {
		return entry, err
	}
	if json.Unmarshal(b, &entry) != nil || !a.Matches(entry.Attempt) {
		return admission{}, ErrState
	}
	return entry, nil
}

// Remember makes a failed exchange distinguishable from an unknown query,
// even if this process dies immediately after notifying the other device.
func (h *Home) Remember(ctx context.Context, g Group, a Attempt) error {
	return h.db.UpdateLocal(ctx, func(tx *store.LocalTx) error {
		if _, err := a.read(tx); err == nil {
			return wire.PairFailed
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return put(tx, a.index(), admission{Attempt: a, Group: g})
	})
}

// Commit binds the exact signed addition to its query, never to a later edge
// for the same public key. ctx also bounds the lifetime of the admission.
func (h *Home) Commit(ctx context.Context, s *link.Session, a Attempt, name string, future bool) error {
	key := h.Key()
	return s.AddDevice(ctx, func(tx *store.LocalTx, m members.Result) (*pb.Record, error) {
		st, err := readState(tx)
		if err != nil {
			return nil, err
		}
		entry, err := a.read(tx)
		if err != nil {
			return nil, err
		}
		if entry.Added != nil || s.Peer != a.NewID || key == nil || a.OldID != key.ID() || st.DeviceID != a.OldID ||
			st.Group == nil || *st.Group != entry.Group || !m.Current[a.OldID] || m.Removed[a.NewID] || m.Current[a.NewID] {
			return nil, wire.Membership
		}
		ms, err := tx.NextTime()
		if err != nil {
			return nil, err
		}
		if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
			return nil, wire.Timeout
		}
		if err := context.Cause(ctx); err != nil {
			return nil, err
		}
		sign := key.NewDeviceAdd
		if future {
			sign = key.NewFutureDevice
		}
		add, err := sign(entry.Group.ID, ms, s.PeerSPKI, name)
		if err != nil {
			return nil, err
		}
		id := add.ID()
		entry.Added = &id
		if err := put(tx, a.index(), entry); err != nil {
			return nil, err
		}
		return add.Proto(), nil
	})
}

// Lookup takes a single snapshot of the decision and the current graph. The
// caller excludes a still-running attempt before asking for a terminal answer.
func (h *Home) Lookup(ctx context.Context, a Attempt) (pb.PairStatus, *link.DeviceSet, error) {
	status := pb.PairStatus_PAIR_INVALID
	var result *link.DeviceSet
	err := h.db.UpdateLocal(ctx, func(tx *store.LocalTx) error {
		entry, err := a.read(tx)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		st, err := readState(tx)
		if err != nil {
			return err
		}
		if st.DeviceID != a.OldID || st.Group == nil || *st.Group != entry.Group {
			return nil
		}
		rows, err := tx.Devices()
		if err != nil {
			return err
		}
		d, err := link.StoredDevices(entry.Group.ID, entry.Group.RootID, rows)
		if err != nil {
			return err
		}
		m := d.Members
		if !m.Current[a.OldID] || m.Removed[a.NewID] {
			return nil
		}
		if entry.Added == nil {
			if !m.Current[a.NewID] {
				status = pb.PairStatus_PAIR_NOT_COMMITTED
			}
			return nil
		}
		if m.Current[a.NewID] {
			for _, r := range d.Rows {
				if r.ID == *entry.Added && r.Kind == store.DeviceAdd && r.Author == a.OldID {
					status, result = pb.PairStatus_PAIR_COMMITTED, d
					break
				}
			}
		}
		return nil
	})
	return status, result, err
}
