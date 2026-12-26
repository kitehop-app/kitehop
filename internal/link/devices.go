package link

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/kitehop-app/kitehop/internal/members"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

type ID = [32]byte

type device struct {
	row    store.Record
	target ID
	spki   []byte
	keep   []members.ID
}

func (d *device) packetRecord() *pb.Record {
	return &pb.Record{Header: d.row.Header, Signature: d.row.Signature, Payload: d.row.Payload}
}

// Published snapshots, including their record bytes, are immutable.
type devices struct {
	rows map[ID]*device
	keys map[ID][]byte
	members.Result
}

type batchKind int

const (
	local batchKind = iota
	removal
	additions
	full
)

func parseDevice(group [16]byte, raw *pb.Record) (*device, *record.Record, error) {
	r, err := record.FromProto(raw, group)
	if errors.Is(err, record.ErrLimit) {
		return nil, nil, wire.Limit
	}
	if err != nil {
		return nil, nil, wire.Record
	}
	h, p := r.Header(), r.Payload()
	b := r.Proto()
	d := &device{row: store.Record{ID: r.ID(), Header: b.Header, Signature: b.Signature, Payload: b.Payload,
		PayloadHash: ID(h.PayloadHash), Kind: store.Kind(h.GetKind()), Author: ID(h.DeviceId), TimeMS: h.GetTimeMs()}}
	switch d.row.Kind {
	case store.DeviceAdd:
		d.spki = p.GetDeviceAdd().Spki
		d.target, err = record.DeviceID(d.spki)
		if err != nil {
			return nil, nil, wire.Record
		}
	case store.DeviceRemove:
		remove := p.GetDeviceRemove()
		d.target = ID(remove.TargetId)
		for _, id := range remove.KeepIds {
			d.keep = append(d.keep, members.ID(id))
		}
	default:
		return nil, nil, wire.Record
	}
	return d, r, nil
}

// Verify every supplied copy, even when its header is already known. Keys
// learned in the batch cannot grant authority until the graph is checked.
func (m *Manager) merge(raw []*pb.Record, kind batchKind) (*devices, []store.Record, error) {
	next := &devices{rows: maps.Clone(m.state.rows), keys: maps.Clone(m.state.keys)}
	var fresh []store.Record
	var verify []*record.Record
	var selfAdd, notice bool
	for _, b := range raw {
		d, r, err := parseDevice(m.cfg.GroupID, b)
		if err != nil {
			return nil, nil, err
		}
		if d.row.Kind == store.DeviceAdd {
			next.keys[d.target] = d.spki
			if d.target == m.cfg.RootID && d.row.Author == d.target {
				selfAdd = true
			}
		} else {
			if kind == additions || kind == removal && d.target != m.id {
				return nil, nil, wire.Record
			}
			notice = true
		}
		verify = append(verify, r)
		if next.rows[d.row.ID] == nil {
			next.rows[d.row.ID] = d
			fresh = append(fresh, d.row)
		}
	}
	if kind == removal && !notice || kind == full && !selfAdd {
		return nil, nil, wire.Record
	}
	for _, r := range verify {
		if r.Verify(next.keys[ID(r.Header().DeviceId)]) != nil {
			return nil, nil, wire.Record
		}
	}
	var adds []members.Add
	var removes []members.Remove
	for _, d := range next.rows {
		if d.row.Kind == store.DeviceAdd {
			if d.row.Author == m.cfg.RootID && d.target == m.cfg.RootID {
				selfAdd = true
			}
			adds = append(adds, members.Add{Author: d.row.Author, Target: d.target})
		} else {
			removes = append(removes, members.Remove{Author: d.row.Author, Target: d.target, KeepIDs: d.keep})
		}
	}
	if !selfAdd {
		return nil, nil, wire.Record
	}
	next.Result = members.Compute(m.cfg.RootID, adds, removes)
	for _, r := range fresh {
		if !next.Ever[r.Author] {
			return nil, nil, wire.Record
		}
	}
	return next, fresh, nil
}

// ApplyDevices is the write path for local device changes, including the
// initial root self-add. Validation and publication are serialized with peers.
func (m *Manager) ApplyDevices(ctx context.Context, records ...*pb.Record) error {
	return m.apply(ctx, nil, records, local)
}

func (m *Manager) apply(ctx context.Context, source *connection, records []*pb.Record, kind batchKind) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cfg.Store == nil {
		return wire.Membership
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	next, rows, err := m.merge(records, kind)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	if err = m.cfg.Store.Save(ctx, rows...); err != nil {
		return err
	}
	m.state = next
	for c := range m.open {
		if c == source {
			continue
		}
		if !c.allowed(next) {
			c.stop(wire.Membership)
		} else if c.purpose.Grouped() {
			c.trigger()
		}
	}
	return nil
}

func (m *Manager) snapshot() *devices {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

func (m *Manager) Members() members.Result {
	d := m.snapshot()
	return members.Result{Ever: maps.Clone(d.Ever), Removed: maps.Clone(d.Removed), Reachable: maps.Clone(d.Reachable), Current: maps.Clone(d.Current)}
}

func (m *Manager) AuthorKey(id ID) []byte { return bytes.Clone(m.snapshot().keys[id]) }

func sortedIDs[V any](items map[ID]V) []ID {
	return slices.SortedFunc(maps.Keys(items), func(a, b ID) int { return bytes.Compare(a[:], b[:]) })
}

func (d *devices) proof(root, target ID, remove bool) map[ID]*device {
	in := make(map[ID][]*device)
	out := make(map[ID]*device)
	var todo []ID
	if !remove {
		todo = append(todo, target)
	}
	for _, r := range d.rows {
		if r.row.Kind == store.DeviceAdd {
			if r.target != root || r.row.Author == root {
				in[r.target] = append(in[r.target], r)
			}
		} else if remove && r.target == target {
			out[r.row.ID] = r
			todo = append(todo, r.row.Author)
		}
	}
	seen := make(map[ID]bool)
	for len(todo) > 0 {
		id := todo[0]
		todo = todo[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		for _, r := range in[id] {
			out[r.row.ID] = r
			todo = append(todo, r.row.Author)
		}
	}
	return out
}

func devicePages(rows map[ID]*device) []*pb.Packet {
	var pages []*pb.Packet
	ids := sortedIDs(rows)
	for {
		d := &pb.DevicePage{More: proto.Bool(true)}
		p := &pb.Packet{Body: &pb.Packet_Devices{Devices: d}}
		for len(ids) > 0 && len(d.Records) < wire.MaxDevices {
			d.Records = append(d.Records, rows[ids[0]].packetRecord())
			if proto.Size(p) > wire.MaxPacket {
				d.Records = d.Records[:len(d.Records)-1]
				break
			}
			ids = ids[1:]
		}
		pages = append(pages, p)
		if len(ids) == 0 {
			*d.More = false
			return pages
		}
	}
}

// Confirmations returns direct reports, not inferences from a peer's records.
func (m *Manager) Confirmations(peer ID) []ID {
	m.mu.Lock()
	defer m.mu.Unlock()
	return sortedIDs(m.confirmed[peer])
}

func (c *connection) confirm(ids []ID) {
	m := c.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.confirmed[c.peer] == nil {
		m.confirmed[c.peer] = make(map[ID]bool)
	}
	for _, id := range ids {
		m.confirmed[c.peer][id] = true
	}
}
