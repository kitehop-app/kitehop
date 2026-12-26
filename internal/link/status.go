package link

import (
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
)

// Device includes past members. Confirmations are removal record IDs reported
// directly by this device during the current run, never relayed acknowledgments.
type Device struct {
	ID                                  ID
	Name                                string
	Current, Removed, Reachable, Online bool
	Removals, Confirmations             []ID
}

// Changes coalesces notifications. Read Devices for the latest state.
func (m *Manager) Changes() <-chan struct{} { return m.changes }

func (m *Manager) changed() {
	select {
	case m.changes <- struct{}{}:
	default:
	}
}

func (m *Manager) Devices() []Device {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.state
	byID := make(map[ID]Device)
	// Use the first addition in record order, as in the pairing result.
	for _, id := range sortedIDs(d.rows) {
		r := d.rows[id]
		dev := byID[r.target]
		if r.row.Kind == store.DeviceRemove {
			dev.Removals = append(dev.Removals, id)
		} else if dev.Name == "" {
			dev.Name = r.name
		}
		byID[r.target] = dev
	}
	devices := make([]Device, 0, len(byID))
	for _, id := range sortedIDs(byID) {
		dev := byID[id]
		dev.ID, dev.Current, dev.Removed, dev.Reachable = id, d.Current[id], d.Removed[id], d.Reachable[id]
		c := m.active[slot{id, wire.Sync}]
		dev.Online = c != nil && c.online && c.ctx.Err() == nil
		dev.Confirmations = sortedIDs(m.confirmed[id])
		devices = append(devices, dev)
	}
	return devices
}
