package link

import (
	"context"
	"errors"

	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

var alreadyGranted = errors.New("link: existing invitation")

// Grant is called only for a public key returned by the selected paired
// installation over its authenticated primary connection. Sign a normal
// addition in this separate chat. Replaying a response cannot resurrect a
// removed identity or create a second edge for an existing grant.
func (m *Manager) Grant(ctx context.Context, spki []byte, name string) ([]*pb.Record, error) {
	target, err := record.DeviceID(spki)
	if err != nil || target == m.id || record.CheckDeviceName(name) != nil {
		return nil, wire.Record
	}
	_, err = m.writeDevice(ctx, nil, target, store.DeviceAdd, func(tx *store.LocalTx, d *devices) (*pb.Record, error) {
		if !d.Current[m.id] || d.Removed[target] {
			return nil, wire.Membership
		}
		if d.Current[target] {
			return nil, alreadyGranted
		}
		if d.Ever[target] {
			return nil, wire.Membership
		}
		ms, err := tx.NextTime()
		if err != nil {
			return nil, err
		}
		add, err := m.cfg.Key.NewDeviceAdd(m.cfg.GroupID, ms, spki, name)
		if err != nil {
			return nil, err
		}
		return add.Proto(), nil
	})
	if err != nil && !errors.Is(err, alreadyGranted) {
		return nil, err
	}
	current := m.snapshot()
	if !current.Current[m.id] || !current.Current[target] {
		return nil, wire.Membership
	}
	out := make([]*pb.Record, 0, len(current.rows))
	for _, id := range sortedIDs(current.rows) {
		out = append(out, current.rows[id].packetRecord())
	}
	return out, nil
}

// AddedBy checks the actual signed edge, not just two reachable keys.
func (d *DeviceSet) AddedBy(source, target ID) bool {
	if d.state == nil {
		return false
	}
	for _, r := range d.state.rows {
		if r.row.Kind == store.DeviceAdd && r.row.Author == source && r.target == target {
			return true
		}
	}
	return false
}
