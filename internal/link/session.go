package link

import (
	"context"
	"io"
	"time"

	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

type EventKind int

const (
	Packet EventKind = iota
	AlignStart
	AlignEnd
)

type Event struct {
	Kind   EventKind
	Packet *pb.Packet
}

// A handler must consume Events while sending and exit on ctx.Done().
// Events are in stream order. The first alignment precedes handler entry.
// On clean EOF in Pair or Result, Events closes after the last packet and
// the handler can finish saving before returning.
type Session struct {
	Peer         ID
	PeerSPKI     []byte
	Purpose      wire.Purpose
	Client       bool
	Started      time.Time
	PairExporter [32]byte
	Events       <-chan Event
	c            *connection
	send         chan request
	expect       chan time.Duration
}

type request struct {
	packet *pb.Packet
	load   func() (*pb.Record, error)
	done   chan error
}

func reserved(p *pb.Packet) bool {
	return p.GetDevices() != nil || p.GetGroupProof() != nil ||
		p.GetSignal() >= pb.Signal_SIGNAL_NEED_ADDS && p.GetSignal() <= pb.Signal_SIGNAL_DEVICES_OK ||
		p.GetIds().GetPurpose() == pb.IdPurpose_IDS_REMOVALS_APPLIED
}

// Send waits for a packet boundary and for any alignment to finish. Return a
// wire.Code from the handler instead of sending an error packet directly.
func (s *Session) Send(p *pb.Packet) error {
	if p == nil || p.GetError() != 0 || s.c.purpose.Grouped() && reserved(p) {
		return wire.Protocol
	}
	return s.submit(request{packet: p})
}

// SendRecord loads the current payload only once the sync writer is ready,
// after any device checks. A nil record skips the send.
func (s *Session) SendRecord(load func() (*pb.Record, error)) error {
	if s.c.purpose != wire.Sync || load == nil {
		return wire.Protocol
	}
	return s.submit(request{load: load})
}

func (s *Session) submit(r request) error {
	r.done = make(chan error, 1)
	select {
	case s.send <- r:
	case <-s.c.ctx.Done():
		return context.Cause(s.c.ctx)
	}
	// Once accepted, wait until the writer releases the caller's packet.
	return <-r.done
}

// CheckDevices coalesces requests. An unknown author during alignment needs
// another round even if the current round has already exchanged snapshots.
func (s *Session) CheckDevices() {
	if s.c.purpose.Grouped() {
		s.c.trigger()
	}
}

// Expect sets or refreshes an application response timeout. Zero disarms it.
// Only the handler knows which business packets count as related progress.
func (s *Session) Expect(d time.Duration) {
	select {
	case s.expect <- d:
	case <-s.c.ctx.Done():
	}
}

func (c *connection) initial() error {
	m := c.manager
	select {
	case <-c.check:
	default:
	}
	if c.client {
		if err := c.writeDevices(m.snapshot().rows); err != nil {
			return err
		}
	}
	if err := c.receiveDevices(nil, full); err != nil {
		return err
	}
	if err := c.requireMembers(); err != nil {
		return err
	}
	if !c.client {
		if err := c.writeDevices(m.snapshot().rows); err != nil {
			return err
		}
	}
	ok := signal(pb.Signal_SIGNAL_DEVICES_OK)
	if c.purpose == wire.Sync && m.cfg.Handlers.PrepareSync != nil {
		m.cfg.Handlers.PrepareSync(c.ctx, c.peer)
	}
	if c.client {
		if err := c.stream.Write(ok); err != nil {
			return err
		}
	}
	p, err := c.stream.Read(false)
	if err != nil {
		return err
	}
	if p.GetSignal() != pb.Signal_SIGNAL_DEVICES_OK {
		return wire.Protocol
	}
	if err = c.requireMembers(); err != nil {
		return err
	}
	if !c.client {
		return c.stream.Write(ok)
	}
	return nil
}

type input struct {
	packet *pb.Packet
	err    error
	key    int // fragment progress when both packet and err are nil
}

func (c *connection) readLoop(in chan<- input) {
	push := func(v input) {
		select {
		case in <- v:
		case <-c.ctx.Done():
		}
	}
	for c.ctx.Err() == nil {
		var key int
		var beforeMatch bool
		p, err := c.stream.ReadWithProgress(true, func(prefix []byte, last bool) {
			// A queued confirmation cannot become valid while the user types.
			if len(prefix) <= wire.MaxFragment && c.purpose == wire.Pair && !c.client {
				beforeMatch = !c.matched.Load()
			}
			if last && len(prefix) <= wire.MaxFragment {
				return // receive handles single-frame packets
			}
			if key == 0 {
				key = fragmentKey(prefix)
			}
			push(input{key: key})
		})
		if beforeMatch && p.GetPairConfirm() != "" {
			err = wire.Protocol
		}
		push(input{packet: p, err: err})
		if err != nil {
			return
		}
	}
}

// During a check allow one extra queue of in-flight packets and the two
// alignment markers. Overflow must fail rather than block the peer's OK.
const maxPausedEvents = 2*wire.MaxQueuedEvents + 2

func (c *connection) serve(admitted func()) error {
	h := c.manager.cfg.Handlers
	var handler Handler
	switch c.purpose {
	case wire.Sync:
		handler = h.Sync
	case wire.File:
		handler = h.File
	case wire.Pair:
		handler = h.Pair
	case wire.Result:
		handler = h.Result
	}
	if handler == nil {
		return wire.Busy
	}
	if c.purpose.Grouped() {
		if err := c.initial(); err != nil {
			return err
		}
		if c.purpose == wire.Sync {
			c.manager.mu.Lock()
			c.online = true
			c.manager.changed()
			c.manager.mu.Unlock()
		}
		// Pairing and result queries never become member sessions.
		if admitted != nil {
			admitted()
		}
	}
	events := make(chan Event)
	s := &Session{c: c, Peer: c.peer, PeerSPKI: append([]byte(nil), c.conn.ConnectionState().PeerCertificates[0].RawSubjectPublicKeyInfo...),
		Client: c.client, Purpose: c.purpose, Started: c.started, Events: events, send: make(chan request), expect: make(chan time.Duration)}
	if c.purpose == wire.Pair {
		s.PairExporter = c.exporter
	}
	in := make(chan input)
	finished := make(chan error, 1)
	c.wg.Go(func() { c.readLoop(in) })
	c.wg.Go(func() { finished <- handler(c.ctx, s) })
	x := &exchange{connection: c, limits: c.manager.cfg.Timeouts, wait: make(map[int]time.Time), reported: make(map[ID]bool)}
	if c.purpose.Grouped() {
		x.schedule()
		x.queueReports()
	} else {
		x.wait[response] = time.Now().Add(x.limits.Progress)
	}
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		if len(x.events) > maxPausedEvents {
			return wire.Limit
		}
		if x.writing == nil && len(x.control) > 0 {
			x.writeControl()
		}
		var send chan request
		if x.stage == running && x.writing == nil {
			if len(x.reports) > 0 {
				x.write(request{packet: x.reports[0]})
				x.reports = x.reports[1:]
			} else {
				send = s.send
			}
		}
		var out chan Event
		var next Event
		if len(x.events) > 0 {
			out = events
			next = x.events[0]
		}
		if in == nil && len(x.events) == 0 && events != nil {
			close(events)
			events = nil
		}
		read := in
		if x.stage == running && len(x.events) >= wire.MaxQueuedEvents || x.stage == finishing {
			read = nil
		}
		var tick <-chan time.Time
		if due := x.deadline(); !due.IsZero() {
			timer.Reset(time.Until(due))
			tick = timer.C
		}
		select {
		case <-c.ctx.Done():
			return context.Cause(c.ctx)
		case err := <-finished:
			return err
		case out <- next:
			x.events[0] = Event{}
			x.events = x.events[1:]
		case r := <-send:
			if in != nil && r.packet != nil {
				x.sent(r.packet)
			}
			x.write(r)
		case err := <-x.writing:
			x.writing = nil
			if err != nil {
				return err
			}
			if x.after != nil {
				x.after()
				x.after = nil
			}
		case d := <-s.expect:
			delete(x.wait, response)
			if d > 0 && in != nil {
				x.wait[response] = x.businessNow().Add(d)
			}
		case <-c.check:
			if x.stage != running {
				x.again = true
			} else {
				x.begin(true)
			}
		case <-tick:
			if err := x.expire(); err != nil {
				return err
			}
		case v := <-read:
			if v.err == io.EOF && !c.purpose.Grouped() {
				if x.expectDevices { // committed, but no final page
					return io.ErrUnexpectedEOF
				}
				// There can be no more responses, only local verification and saving.
				delete(x.wait, response)
				in = nil
				continue
			}
			if v.err != nil {
				return v.err
			}
			if v.packet == nil {
				x.fragment(v.key)
				continue
			}
			if err := x.receive(v.packet); err != nil {
				return err
			}
		}
	}
}

func (x *exchange) write(r request) {
	done := make(chan error, 1)
	x.writing = done
	x.wg.Go(func() {
		err := context.Cause(x.ctx)
		if err == nil && r.load != nil {
			var row *pb.Record
			row, err = r.load()
			if err == nil && row != nil {
				r.packet = &pb.Packet{Body: &pb.Packet_Record{Record: row}}
			}
			if cause := context.Cause(x.ctx); cause != nil {
				err = cause
			}
		}
		if err == nil && r.packet != nil {
			if r.packet.GetPairMatched() != nil {
				x.matched.Store(true)
			}
			err = x.stream.Write(r.packet)
		}
		if r.done != nil {
			r.done <- err
		}
		done <- err
	})
}

func (x *exchange) queueReports() {
	if x.purpose != wire.Sync {
		return
	}
	var ids [][]byte
	rows := x.manager.snapshot().rows
	for _, id := range sortedIDs(rows) {
		if rows[id].row.Kind == store.DeviceRemove && !x.reported[id] {
			x.reported[id] = true
			ids = append(ids, id[:])
		}
	}
	for len(ids) > 0 {
		n := min(wire.MaxEntries, len(ids))
		page := &pb.IdPage{Purpose: pb.IdPurpose_IDS_REMOVALS_APPLIED.Enum(), RecordIds: ids[:n], More: proto.Bool(n < len(ids))}
		x.reports = append(x.reports, &pb.Packet{Body: &pb.Packet_Ids{Ids: page}})
		ids = ids[n:]
	}
}
