package link

import (
	"context"
	"time"

	"github.com/kitehop-app/kitehop/internal/members"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

// DeviceSet is a verified snapshot. Its records and pages are immutable.
type DeviceSet struct {
	Members members.Result
	Rows    []store.Record
	state   *devices
}

func emptyDevices() *devices {
	return &devices{rows: make(map[ID]*device), keys: make(map[ID][]byte)}
}

func (d *DeviceSet) Pages() []*pb.Packet { return devicePages(d.state.rows) }

// VerifyDevices requires the batch to stand on its own, without cached keys.
func VerifyDevices(group [16]byte, root ID, raw []*pb.Record) (*DeviceSet, error) {
	m := Manager{cfg: Config{GroupID: group, RootID: root}}
	var batch deviceBatch
	if err := batch.add(&m, full, raw); err != nil {
		return nil, err
	}
	d, rows, err := m.merge(emptyDevices(), batch, full)
	if err != nil {
		return nil, err
	}
	return &DeviceSet{d.Result, rows, d}, nil
}

func StoredDevices(group [16]byte, root ID, rows []store.Record) (*DeviceSet, error) {
	raw := make([]*pb.Record, 0, len(rows))
	for _, r := range rows {
		raw = append(raw, &pb.Record{Header: r.Header, Signature: r.Signature, Payload: r.Payload})
	}
	return VerifyDevices(group, root, raw)
}

// AddDevice commits the pairing decision and its signed edge together.
func (s *Session) AddDevice(ctx context.Context, build func(*store.LocalTx, members.Result) (*pb.Record, error)) error {
	if s.c.client || s.c.purpose != wire.Pair || build == nil {
		return wire.Protocol
	}
	_, err := s.c.manager.writeDevice(ctx, s.c, s.c.peer, store.DeviceAdd, func(tx *store.LocalTx, d *devices) (*pb.Record, error) {
		return build(tx, d.Result)
	})
	return err
}

// RemoveDevice preserves exactly the direct children known at signing time.
// The returned record ID is the one to look for in peer confirmations.
func (m *Manager) RemoveDevice(ctx context.Context, target ID) (ID, error) {
	return m.writeDevice(ctx, nil, target, store.DeviceRemove, func(tx *store.LocalTx, d *devices) (*pb.Record, error) {
		if target == m.id || !d.Current[m.id] || !d.Ever[target] || d.Removed[target] {
			return nil, wire.Membership
		}
		var keep []ID
		for _, r := range d.rows {
			if r.row.Kind == store.DeviceAdd && r.row.Author == target {
				keep = append(keep, r.target)
			}
		}
		ms, err := tx.NextTime()
		if err != nil {
			return nil, err
		}
		r, err := m.cfg.Key.NewDeviceRemove(m.cfg.GroupID, ms, target, keep)
		if err != nil {
			return nil, err
		}
		return r.Proto(), nil
	})
}

// Serialize with incoming device batches, but base the decision on the graph
// read under the database writer lock, not a potentially older snapshot.
func (m *Manager) writeDevice(ctx context.Context, source *connection, target ID, kind store.Kind, build func(*store.LocalTx, *devices) (*pb.Record, error)) (ID, error) {
	if m.cfg.Store == nil {
		return ID{}, wire.Membership
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var next *devices
	var id ID
	err := m.cfg.Store.UpdateLocal(ctx, func(tx *store.LocalTx) error {
		rows, err := tx.Devices()
		if err != nil {
			return err
		}
		base, err := StoredDevices(m.cfg.GroupID, m.cfg.RootID, rows)
		if err != nil {
			return err
		}
		r, err := build(tx, base.state)
		if err != nil {
			return err
		}
		var batch deviceBatch
		if err := batch.add(m, local, []*pb.Record{r}); err != nil {
			return err
		}
		next, rows, err = m.merge(base.state, batch, local)
		if err != nil {
			return err
		}
		if len(rows) != 1 || rows[0].Kind != kind || rows[0].Author != m.id || next.rows[rows[0].ID].target != target {
			return wire.Record
		}
		id = rows[0].ID
		if err := tx.SaveDevices(rows); err != nil {
			return err
		}
		if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
			return wire.Timeout
		}
		return context.Cause(ctx)
	})
	if err != nil {
		return ID{}, err
	}
	m.publishLocked(next, source)
	return id, nil
}
