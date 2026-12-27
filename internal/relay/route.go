package relay

import (
	"bytes"
	"context"
	"crypto/rand"
	"time"

	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

// Route exists only for the lifetime of one authorized 1.1 sync connection.
// All mutable state is guarded by hub.mu. No network operation holds it.
type Route struct {
	hub     *Hub
	peer    [32]byte
	ctx     context.Context
	stop    context.CancelFunc
	send    func(context.Context, *pb.Clipboard) error
	out, in uint64
	receipt chan error
}

// Attach is called by the link manager after authentication and both
// membership checks. The writer accepts a packet only at a safe boundary.
func (h *Hub) Attach(ctx context.Context, peer [32]byte, send func(context.Context, *pb.Clipboard) error) *Route {
	h.mu.Lock()
	defer h.mu.Unlock()
	ctx, stop := context.WithCancel(ctx)
	r := &Route{hub: h, peer: peer, ctx: ctx, stop: stop, send: send}
	if h.closed || ctx.Err() != nil {
		stop()
		return r
	}
	if old := h.routes[peer]; old != nil {
		old.stop()
		h.prune()
	}
	h.routes[peer] = r
	h.changed()
	return r
}

func (r *Route) Close() {
	h := r.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	r.stop()
	if h.routes[r.peer] == r {
		delete(h.routes, r.peer)
		h.prune()
		h.changed()
	}
}

// Send targets exactly one route. Success means the receiver accepted the
// bytes in memory, not that the user copied them. Never retry automatically:
// losing the connection after handoff leaves the result unknown.
func (h *Hub) Send(ctx context.Context, peer [32]byte, kind Kind, data []byte) error {
	k, err := check(kind, data)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	h.mu.Lock()
	r := h.routes[peer]
	if r == nil || r.ctx.Err() != nil {
		h.mu.Unlock()
		return ErrUnavailable
	}
	if r.receipt != nil || h.sending >= maxPending {
		h.mu.Unlock()
		return ErrBusy
	}
	h.sending++
	r.out++
	seq := r.out
	receipt := make(chan error, 1)
	r.receipt = receipt
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.sending--
		r.receipt = nil
		h.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	unhook := context.AfterFunc(r.ctx, cancel)
	defer unhook()
	// A writer may outlive this call if the user cancels in mid-frame.
	clip := &pb.Clipboard{Kind: k, Sequence: seq, Data: bytes.Clone(data)}
	if err := r.send(ctx, clip); err != nil {
		if r.ctx.Err() != nil {
			return ErrUnavailable
		}
		return err
	}
	select {
	case err := <-receipt:
		return err
	case <-ctx.Done():
		return ErrUnconfirmed
	}
}

// Receive consumes a wire-validated packet directly on the connection loop.
// It never calls the writer synchronously. Traffic from either direction can
// cross a simultaneous offer or a delayed receipt.
func (r *Route) Receive(c *pb.Clipboard) (*pb.Clipboard, error) {
	h := r.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.ctx.Err() != nil {
		return nil, nil
	}
	var kind Kind
	switch c.Kind {
	case pb.Clipboard_TEXT:
		kind = Text
	case pb.Clipboard_PNG:
		kind = PNG
	default:
		if c.Sequence > r.out {
			return nil, wire.Protocol
		}
		if c.Sequence == r.out && r.receipt != nil {
			var err error
			switch c.Kind {
			case pb.Clipboard_BUSY:
				err = ErrBusy
			case pb.Clipboard_INVALID:
				err = ErrInvalid
			}
			select {
			case r.receipt <- err:
			default:
			}
		}
		return nil, nil // late receipts cannot confirm a later send
	}
	if c.Sequence <= r.in {
		return nil, wire.Protocol
	}
	r.in = c.Sequence
	reply := &pb.Clipboard{Sequence: c.Sequence, Kind: pb.Clipboard_BUSY}
	h.prune()
	if len(h.items) >= maxPending {
		return reply, nil
	}
	if _, err := check(kind, c.Data); err != nil {
		reply.Kind = pb.Clipboard_INVALID
		return reply, nil
	}
	var id [16]byte
	rand.Read(id[:])
	offer := Offer{ID: id, Peer: r.peer, Kind: kind, Size: len(c.Data), Expires: time.Now().Add(lifetime)}
	item := &item{Payload: Payload{Offer: offer, Data: c.Data}, route: r}
	item.timer = time.AfterFunc(lifetime, func() { h.Dismiss(id) })
	h.items = append(h.items, item)
	h.changed()
	reply.Kind = pb.Clipboard_STORED
	return reply, nil
}
