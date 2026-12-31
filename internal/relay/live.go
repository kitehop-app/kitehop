package relay

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"sync"
	"time"

	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

// Exchange spans an installation's authenticated routes, never its logs.
// One desktop stream owns the switch. Losing the stream withdraws every
// grant, including while the independent background service keeps running.
type Exchange struct {
	mu        sync.Mutex
	endpoints map[*Endpoint]struct{}
	active    *Lease
}

type Lease struct {
	ID                string
	x                 *Exchange
	ctx               context.Context
	ready             chan struct{}
	last, tie, serial uint64
	since             int64
	takenAt           int64
	takenSerial       uint64
	pending           *delivery
}

// Hold the ordering stamp provisionally until Take. If one of multiple
// paths disappears, another live path can still authorize the same event.
type delivery struct {
	value      Update
	stamp, tie uint64
	at         int64
	paths      map[*Endpoint]struct{}
}

func (l *Lease) current() *delivery {
	if p := l.pending; p != nil {
		for e := range p.paths {
			if e.ctx.Err() == nil {
				return p
			}
		}
		l.pending = nil
	}
	return nil
}

// Update is private to the native desktop connection. Serial also orders
// local changes against incoming writes already in the socket buffer.
type Update struct {
	Serial uint64
	Kind   Kind
	Data   []byte
}

type Endpoint struct {
	x                         *Exchange
	ctx                       context.Context
	ready                     chan struct{}
	local, advertised, remote uint64
	since                     int64
	out                       *pb.Clipboard
}

func nonce() uint64 {
	var b [8]byte
	rand.Read(b[:])
	return max(1, binary.BigEndian.Uint64(b[:]))
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (x *Exchange) Attach(ctx context.Context) *Endpoint {
	x.mu.Lock()
	defer x.mu.Unlock()
	e := &Endpoint{x: x, ctx: ctx, ready: make(chan struct{}, 1)}
	if x.endpoints == nil {
		x.endpoints = make(map[*Endpoint]struct{})
	}
	x.endpoints[e] = struct{}{}
	if x.active != nil && x.active.ctx.Err() == nil {
		e.local = nonce()
		signal(e.ready)
	}
	return e
}

func (e *Endpoint) Close() {
	x := e.x
	x.mu.Lock()
	defer x.mu.Unlock()
	delete(x.endpoints, e)
	e.forget()
}

func (e *Endpoint) forget() {
	e.out = nil
	if l := e.x.active; l != nil && l.pending != nil {
		delete(l.pending.paths, e)
		l.current()
	}
}

func (x *Exchange) Open(ctx context.Context) (*Lease, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.active != nil && x.active.ctx.Err() == nil {
		return nil, ErrBusy
	}
	l := &Lease{ID: rand.Text(), since: time.Now().UnixNano(), x: x, ctx: ctx, ready: make(chan struct{}, 1)}
	x.active = l
	for e := range x.endpoints {
		e.local = nonce()
		e.out = nil
		signal(e.ready)
	}
	return l, nil
}

func (x *Exchange) Lookup(id string) *Lease {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.active != nil && x.active.ID == id && x.active.ctx.Err() == nil {
		return x.active
	}
	return nil
}

func (l *Lease) Close() {
	x := l.x
	x.mu.Lock()
	defer x.mu.Unlock()
	l.pending = nil
	if x.active != l {
		return
	}
	x.active = nil
	for e := range x.endpoints {
		e.local = 0
		e.out = nil
		signal(e.ready)
	}
}

func (l *Lease) Ready() <-chan struct{} { return l.ready }

func (l *Lease) Take() *Update {
	l.x.mu.Lock()
	defer l.x.mu.Unlock()
	p := l.current()
	l.pending = nil
	if l.x.active != l || l.ctx.Err() != nil || p == nil {
		return nil
	}
	l.last, l.tie = p.stamp, p.tie
	l.takenAt, l.takenSerial = p.at, p.value.Serial
	for endpoint := range l.x.endpoints {
		endpoint.out = nil
	}
	return &p.value
}

// Copy replaces any unsent content. A local unsupported format also fences
// older in-flight writes, but is never put on the wire. The event time is
// sampled on this host before reading a possibly slow data provider.
// The returned serial acknowledges only updates through that point. A
// newer remote event must survive whether queued or already in the stream.
func (l *Lease) Copy(at int64, kind Kind, data []byte) (uint64, error) {
	// The stream establishes both the consent and ordering boundary.
	// Reject a prior sample before it can touch any pending data.
	if at <= 0 || at < l.since || at > time.Now().Add(time.Second).UnixNano() {
		return 0, ErrInvalid
	}
	if kind != "" || len(data) != 0 {
		if _, err := check(kind, data); err != nil {
			return 0, err
		}
	}
	x := l.x
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.active != l || l.ctx.Err() != nil {
		return 0, ErrUnavailable
	}
	if p := l.current(); p != nil {
		if at < p.at {
			return p.value.Serial - 1, nil
		}
		l.last = p.stamp
	} else if at < l.takenAt {
		return l.takenSerial - 1, nil
	}
	l.takenAt = 0
	l.pending = nil
	l.serial++
	l.last = max(l.last+1, uint64(at))
	l.tie = nonce()
	k := pb.Clipboard_COPY_TEXT
	if kind == PNG {
		k = pb.Clipboard_COPY_PNG
	}
	for e := range x.endpoints {
		e.out = nil
		if kind == "" || e.ctx.Err() != nil || e.remote == 0 || at < e.since {
			continue
		}
		e.out = &pb.Clipboard{Kind: k, Sequence: l.last, Event: l.tie, Target: e.remote, Data: data}
		signal(e.ready)
	}
	return l.serial, nil
}

func (e *Endpoint) Ready() <-chan struct{} { return e.ready }

// Next runs at a free frame boundary. Consume only the latest slot and
// serialize consent changes ahead of data, without a per-peer send queue.
func (e *Endpoint) Next() *pb.Clipboard {
	x := e.x
	x.mu.Lock()
	defer x.mu.Unlock()
	if _, ok := x.endpoints[e]; !ok || e.ctx.Err() != nil {
		return nil
	}
	if x.active == nil || x.active.ctx.Err() != nil {
		e.local = 0
		e.out = nil
	}
	if e.advertised != e.local {
		prev := e.advertised
		e.advertised = e.local
		if e.local == 0 {
			return &pb.Clipboard{Kind: pb.Clipboard_DISABLE, Sequence: prev}
		}
		if e.out != nil {
			signal(e.ready)
		}
		return &pb.Clipboard{Kind: pb.Clipboard_ENABLE, Sequence: e.local}
	}
	c := e.out
	e.out = nil
	return c
}

// Receive runs after wire validation. No network calls, notifications,
// native clipboard access, or writes to other routes on this path.
func (e *Endpoint) Receive(c *pb.Clipboard) {
	x := e.x
	x.mu.Lock()
	defer x.mu.Unlock()
	if _, ok := x.endpoints[e]; !ok || e.ctx.Err() != nil {
		return
	}
	switch c.Kind {
	case pb.Clipboard_ENABLE:
		e.forget()
		e.remote = c.Sequence
		e.since = time.Now().UnixNano()
		return
	case pb.Clipboard_DISABLE:
		e.forget()
		e.remote = 0
		return
	}
	l := x.active
	if l == nil || l.ctx.Err() != nil || e.remote == 0 || c.Target != e.local || e.local == 0 {
		return
	}
	// A hybrid timestamp advances on a local copy even if the source clock
	// is behind. Never let a bogus far-future packet pin the clipboard.
	now := time.Now()
	if c.Sequence > uint64(now.Add(time.Minute).UnixNano()) ||
		c.Sequence < l.last || c.Sequence == l.last && c.Event <= l.tie {
		return
	}
	p := l.current()
	if p != nil && (c.Sequence < p.stamp || c.Sequence == p.stamp && c.Event < p.tie) {
		return
	}
	kind := Text
	if c.Kind == pb.Clipboard_COPY_PNG {
		kind = PNG
	}
	if _, err := check(kind, c.Data); err != nil {
		return
	}
	if p != nil && c.Sequence == p.stamp && c.Event == p.tie {
		if p.value.Kind == kind && bytes.Equal(p.value.Data, c.Data) {
			p.paths[e] = struct{}{}
		}
		return
	}
	l.serial++
	// Compare against the copy time, not just network arrival. A peer
	// clock ahead of ours cannot fence a copy made after local receipt.
	l.pending = &delivery{
		value: Update{Serial: l.serial, Kind: kind, Data: c.Data},
		stamp: c.Sequence, tie: c.Event, at: min(int64(c.Sequence), now.UnixNano()),
		paths: map[*Endpoint]struct{}{e: {}},
	}
	signal(l.ready)
}
