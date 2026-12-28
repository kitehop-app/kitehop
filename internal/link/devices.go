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
	name   string
	future bool
	keep   []members.ID
}

func (d *device) packetRecord() *pb.Record {
	return &pb.Record{Header: d.row.Header, Signature: d.row.Signature, Payload: d.row.Payload}
}

// Published snapshots, including their record bytes, are immutable.
type devices struct {
	rows        map[ID]*device
	keys        map[ID][]byte
	bytes       int
	ordinary    []members.Add
	boundaries  map[ID]members.Add
	removes     []members.Remove
	fullHistory members.Set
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
		d.future = p.GetDeviceAdd().FutureName != nil
		d.spki = p.GetDeviceAdd().Spki
		d.name = record.DeviceName(p.GetDeviceAdd())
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

type pendingDevice struct {
	*device
	signed *record.Record
	size   int
}

type deviceBatch struct {
	items []pendingDevice
	bytes int
}

// Decode each page immediately. The signing key may arrive on a later page.
func (b *deviceBatch) add(m *Manager, kind batchKind, raw []*pb.Record) error {
	if len(raw) > wire.MaxDeviceRecords-len(b.items) {
		return wire.Limit
	}
	for _, p := range raw {
		size := proto.Size(p)
		if size > wire.MaxDeviceBytes-b.bytes {
			return wire.Limit
		}
		d, r, err := parseDevice(m.cfg.GroupID, p)
		if err != nil {
			return err
		}
		if d.row.Kind == store.DeviceRemove && (kind == additions || kind == removal && d.target != m.id) {
			return wire.Record
		}
		b.items = append(b.items, pendingDevice{d, r, size})
		b.bytes += size
	}
	return nil
}

// Verify every supplied copy, even when its header is already known. Keys
// learned in the batch cannot grant authority until the graph is checked.
func (m *Manager) merge(base *devices, batch deviceBatch, kind batchKind) (*devices, []store.Record, error) {
	next := &devices{rows: maps.Clone(base.rows), keys: maps.Clone(base.keys), bytes: base.bytes}
	var fresh []store.Record
	var selfAdd, notice bool
	for _, d := range batch.items {
		if d.row.Kind == store.DeviceAdd {
			next.keys[d.target] = d.spki
			if d.target == m.cfg.RootID && d.row.Author == d.target {
				selfAdd = true
			}
		} else {
			notice = true
		}
		if next.rows[d.row.ID] == nil {
			if len(next.rows) >= wire.MaxDeviceRecords || d.size > wire.MaxDeviceBytes-next.bytes {
				return nil, nil, wire.Limit
			}
			next.rows[d.row.ID] = d.device
			next.bytes += d.size
			fresh = append(fresh, d.row)
		}
	}
	if kind == removal && !notice || kind == full && !selfAdd {
		return nil, nil, wire.Record
	}
	for _, d := range batch.items {
		if d.signed.Verify(next.keys[d.row.Author]) != nil {
			return nil, nil, wire.Record
		}
	}
	next.boundaries = make(map[ID]members.Add)
	var adds []members.Add
	var removes []members.Remove
	for _, d := range next.rows {
		if d.row.Kind == store.DeviceAdd {
			if d.row.Author == m.cfg.RootID && d.target == m.cfg.RootID {
				selfAdd = true
			}
			edge := members.Add{Author: d.row.Author, Target: d.target}
			if d.future {
				next.boundaries[d.row.ID] = edge
			} else {
				next.ordinary = append(next.ordinary, edge)
			}
			adds = append(adds, edge)
		} else {
			removes = append(removes, members.Remove{Author: d.row.Author, Target: d.target, KeepIDs: d.keep})
		}
	}
	if !selfAdd {
		return nil, nil, wire.Record
	}
	next.Result = members.Compute(m.cfg.RootID, adds, removes)
	next.removes = removes
	next.fullHistory = members.Visible(m.cfg.RootID, next.ordinary, removes, next.Ever)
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
	if m.cfg.Store == nil {
		return wire.Membership
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var batch deviceBatch
	if err := batch.add(m, local, records); err != nil {
		return err
	}
	return m.apply(ctx, nil, batch, local)
}

func (m *Manager) apply(ctx context.Context, source *connection, batch deviceBatch, kind batchKind) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cfg.Store == nil {
		return wire.Membership
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	next, rows, err := m.merge(m.state, batch, kind)
	if err != nil {
		return err
	}
	if source != nil && len(next.boundaries) != 0 && !source.history {
		return wire.Protocol
	}
	if kind == additions && (!next.Current[m.id] || !next.Current[source.peer]) {
		return wire.Membership
	}
	if len(rows) == 0 {
		return nil
	}
	if err = m.cfg.Store.Save(ctx, rows...); err != nil {
		return err
	}
	m.publishLocked(next, source)
	if kind == full && !source.allowed(next) {
		return wire.Membership
	}
	return nil
}

// Only publish committed changes. A full alignment handles its own source
// separately so it can report a lost path outside the manager lock.
func (m *Manager) publishLocked(next *devices, source *connection) {
	for c := range m.open {
		if c.purpose.Grouped() && next.Current[c.peer] {
			c.member = true
		}
		if c == source {
			// The source may finish reporting membership loss before close.
			// Do not leave pending clipboard offers readable during that drain.
			if c.relay != nil && !c.allowed(next) {
				c.relay.Close()
				if c.clipboard != nil {
					c.clipboard.Close()
				}
			}
			continue
		}
		if !c.allowed(next) {
			c.revoke()
		} else if c.purpose.Grouped() {
			c.trigger()
		}
	}
	for peer, ids := range m.confirmed {
		if !next.Current[peer] {
			m.confirmationCount -= len(ids)
			delete(m.confirmed, peer)
		}
	}
	m.state = next
	m.changed()
}

func (c *connection) revoke() {
	// Cancellation callbacks are asynchronous. Interrupt even a blocked TLS
	// write before returning to the caller that revoked access.
	c.stop(wire.Membership)
	c.conn.NetConn().Close()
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
	if remove {
		return d.evidence(root, nil, func(id ID) bool { return id == target })
	}
	return d.evidence(root, []ID{target}, nil)
}

// PreserveRemovals keeps an offline sponsor from reviving revoked identities
// during a local rejoin. Only signed removals and their proof chains cross.
func (m *Manager) PreserveRemovals(ctx context.Context, old *Manager) error {
	if m.cfg.GroupID != old.cfg.GroupID || m.cfg.RootID != old.cfg.RootID {
		return wire.Membership
	}
	proof := old.snapshot().evidence(m.cfg.RootID, nil, func(ID) bool { return true })
	rows := make([]*pb.Record, 0, len(proof))
	for _, d := range proof {
		rows = append(rows, d.packetRecord())
	}
	return m.ApplyDevices(ctx, rows...)
}

func (d *devices) evidence(root ID, todo []ID, removed func(ID) bool) map[ID]*device {
	in := make(map[ID][]*device)
	out := make(map[ID]*device)
	for _, r := range d.rows {
		if r.row.Kind == store.DeviceAdd {
			if r.target != root || r.row.Author == root {
				in[r.target] = append(in[r.target], r)
			}
		} else if removed != nil && removed(r.target) {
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

func (x *exchange) confirm(page *pb.IdPage) error {
	m := x.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.state.Current[x.peer] {
		return wire.Membership
	}
	// Cross-page uniqueness bounds the buffer by the local device table.
	for _, raw := range page.RecordIds {
		id := ID(raw)
		if d := m.state.rows[id]; d != nil && d.row.Kind == store.DeviceRemove {
			x.confirming = append(x.confirming, id)
		}
	}
	if page.GetMore() {
		return nil
	}
	prior := m.confirmed[x.peer]
	fresh := slices.DeleteFunc(x.confirming, func(id ID) bool { return prior[id] })
	x.confirming = nil
	if len(fresh) == 0 {
		return nil
	}
	if len(fresh) > wire.MaxConfirmations-m.confirmationCount {
		return wire.Limit
	}
	if prior == nil {
		prior = make(map[ID]bool)
		m.confirmed[x.peer] = prior
	}
	for _, id := range fresh {
		prior[id] = true
	}
	m.confirmationCount += len(fresh)
	m.changed()
	return nil
}
