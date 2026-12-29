package link

import (
	"context"
	"io"
	"net"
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
	Kind        EventKind
	Packet      *pb.Packet
	pausedBytes int
	// A file response can arrive before a queued request reaches the writer.
	// Mark that at receipt, before later sends can change the answer.
	Unsolicited bool
}

// A handler must consume Events while sending and exit on ctx.Done().
// Events are in stream order. The first alignment precedes handler entry.
// On clean EOF in Pair or Result, Events closes after the last packet and
// the handler can finish saving before returning.
type Session struct {
	SupportsHistory bool
	Peer            ID
	PeerSPKI        []byte
	Purpose         wire.Purpose
	Client          bool
	Started         time.Time
	PairExporter    [32]byte
	Events          <-chan Event
	c               *connection
	send            chan request
	expect          chan time.Duration
}

type request struct {
	packet *pb.Packet
	load   func() (*pb.Packet, error)
	done   chan error
}

func reserved(p *pb.Packet) bool {
	return p.GetDevices() != nil || p.GetGroupProof() != nil || p.GetClipboard() != nil ||
		p.GetSignal() >= pb.Signal_SIGNAL_NEED_ADDS && p.GetSignal() <= pb.Signal_SIGNAL_DEVICES_OK ||
		p.GetIds().GetPurpose() == pb.IdPurpose_IDS_REMOVALS_APPLIED
}

// Send waits for a packet boundary and for any alignment to finish. Return a
// wire.Code from the handler instead of sending an error packet directly.
func (s *Session) Send(p *pb.Packet) error {
	if p == nil || p.GetError() != 0 || s.c.purpose.Grouped() && reserved(p) {
		return wire.Protocol
	}
	// The inbound handler must first be able to reject a closed or busy
	// pairing window, even for a removed peer.
	if s.Purpose == wire.Pair && !s.Client && !s.c.allowed(s.c.manager.snapshot()) {
		return wire.Membership
	}
	return s.submit(request{packet: p})
}

// SendRecord loads the current payload only once the sync writer is ready,
// after any device checks. A nil record skips the send.
func (s *Session) SendRecord(load func() (*pb.Record, error)) error {
	if s.c.purpose != wire.Sync || load == nil {
		return wire.Protocol
	}
	return s.submit(request{load: func() (*pb.Packet, error) {
		row, err := load()
		if row == nil || err != nil {
			return nil, err
		}
		return &pb.Packet{Body: &pb.Packet_Record{Record: row}}, nil
	}})
}

// SendFileReply resolves a request at the writer, after any device checks.
// A deletion or local eviction during the wait can change the answer.
func (s *Session) SendFileReply(load func() (*pb.Packet, error)) error {
	if s.c.purpose != wire.File || load == nil {
		return wire.Protocol
	}
	return s.submit(request{load: func() (*pb.Packet, error) {
		p, err := load()
		if err == nil && !fileReply(p) {
			return nil, wire.Protocol
		}
		return p, err
	}})
}

func fileReply(p *pb.Packet) bool {
	switch p.GetBody().(type) {
	case *pb.Packet_FileManifest, *pb.Packet_FileBlock:
		return true
	}
	return p.GetSignal() == pb.Signal_SIGNAL_UNAVAILABLE
}

// DialFile reuses the connected sync endpoint and pins its authenticated
// identity. An inbound peer's ephemeral port is never a dial target.
func (s *Session) DialFile() error {
	if !s.c.client || s.c.purpose != wire.Sync {
		return wire.Protocol
	}
	return s.c.manager.Dial(s.c.ctx, wire.File, s.c.conn.RemoteAddr().String(), &s.c.peer)
}

// A clipboard send waits only for admission to this session's writer.
// The peer receipt, not a local socket write, confirms delivery. Canceling
// during a device check must not enqueue anything to be sent later.
func (s *Session) sendClipboard(ctx context.Context, clip *pb.Clipboard) error {
	r := request{load: func() (*pb.Packet, error) {
		if ctx.Err() != nil {
			return nil, nil
		}
		return &pb.Packet{Body: &pb.Packet_Clipboard{Clipboard: clip}}, nil
	}}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.c.ctx.Done():
		return context.Cause(s.c.ctx)
	case s.send <- r:
		return nil
	}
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

// An empty input marks the start of a multi-frame packet.
type input struct {
	packet *pb.Packet
	size   int
	err    error
}

func (c *connection) readLoop(in chan<- input) {
	push := func(v input) {
		select {
		case in <- v:
		case <-c.ctx.Done():
		}
	}
	for c.ctx.Err() == nil {
		var beforeMatch bool
		p, size, err := c.stream.ReadSized(c.ctx, true, func(multi bool) {
			// A queued confirmation cannot become valid while the user types.
			beforeMatch = c.purpose == wire.Pair && !c.client && !c.matched.Load()
			if multi {
				push(input{})
			}
		})
		if beforeMatch && p.GetPairConfirm() != "" {
			err = wire.Protocol
		}
		push(input{packet: p, size: size, err: err})
		if err != nil {
			return
		}
	}
}

func (c *connection) serve() error {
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
	}
	events := make(chan Event)
	s := &Session{c: c, Peer: c.peer, PeerSPKI: append([]byte(nil), c.conn.ConnectionState().PeerCertificates[0].RawSubjectPublicKeyInfo...),
		Client: c.client, Purpose: c.purpose, Started: c.started, Events: events, send: make(chan request), expect: make(chan time.Duration)}
	if c.purpose == wire.Pair {
		s.PairExporter = c.exporter
		s.SupportsHistory = wire.Purpose(c.conn.ConnectionState().NegotiatedProtocol) == wire.PairHistory
	}
	if c.purpose == wire.Sync {
		m := c.manager
		m.mu.Lock()
		if m.live(c.slot) != c || !c.allowed(m.state) {
			m.mu.Unlock()
			return wire.Membership
		}
		version := wire.Purpose(c.conn.ConnectionState().NegotiatedProtocol)
		if version == wire.SyncChats || version == wire.SyncDeparture {
			departures := version == wire.SyncDeparture
			host, _, _ := net.SplitHostPort(c.conn.RemoteAddr().String())
			c.chat = make(chan *pb.ChatControl, 8)
			c.wg.Go(func() {
				m.cfg.Chats(c.ctx, m.id, c.peer, host, departures, c.chat, func(msg *pb.ChatControl) error {
					if !departures && msg.Step >= pb.ChatControl_LEAVE {
						return nil // retain for a later session after the peer upgrades
					}
					return s.Send(&pb.Packet{Body: &pb.Packet_Chat{Chat: msg}})
				})
			})
			version = wire.SyncClipboard
		}
		if version == wire.SyncClipboard {
			c.clipboard = m.cfg.Clipboard.Attach(c.ctx)
			defer c.clipboard.Close()
		}
		if version == wire.SyncRelay || version == wire.SyncClipboard {
			c.relay = m.cfg.Relay.Attach(c.ctx, c.peer, s.sendClipboard)
			defer c.relay.Close()
		}
		c.online = true
		m.changed()
		m.mu.Unlock()
	}
	in := make(chan input)
	finished := make(chan error, 1)
	c.startReader(func() { c.readLoop(in) })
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
		if x.writing == nil && len(x.control) > 0 {
			x.writeControl()
		}
		var ready <-chan struct{}
		var send chan request
		if x.stage == running && x.writing == nil {
			if len(x.reports) > 0 {
				x.write(request{packet: x.reports[0]})
				x.reports = x.reports[1:]
			} else if x.receipt != nil {
				x.write(request{packet: x.receipt})
				x.receipt = nil
			} else {
				send = s.send
				if c.clipboard != nil {
					ready = c.clipboard.Ready()
				}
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
			if next.pausedBytes != 0 {
				x.pausedPackets--
				x.pausedBytes -= next.pausedBytes
			}
			x.events[0] = Event{}
			x.events = x.events[1:]
		case <-ready:
			// Take only when the writer is free and membership is current.
			x.write(request{load: func() (*pb.Packet, error) {
				if clip := c.clipboard.Next(); clip != nil {
					return &pb.Packet{Body: &pb.Packet_Clipboard{Clipboard: clip}}, nil
				}
				return nil, nil
			}})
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
				delete(x.wait, human)
				in = nil
				continue
			}
			if v.err != nil {
				return v.err
			}
			if v.packet == nil {
				x.assembling = time.Now()
				continue
			}
			if err := x.receive(v.packet, v.size); err != nil {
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
			r.packet, err = r.load()
			if cause := context.Cause(x.ctx); cause != nil {
				err = cause
			}
		}
		if err == nil && r.packet != nil {
			// The peer can receive a reply and send its next request before
			// Write returns. Keep the slot reserved through the entire load.
			if x.purpose == wire.File && fileReply(r.packet) {
				x.fileOwed.Store(false)
			}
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

func (s *Session) DeliverChat(msg *pb.ChatControl) error {
	if s.c.chat == nil {
		return wire.Protocol
	}
	// A stalled disk must not starve normal sync. Invitations retry from
	// durable state, so losing a control packet is recoverable.
	select {
	case s.c.chat <- msg:
	default:
	}
	return nil
}
