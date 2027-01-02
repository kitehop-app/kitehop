package pair

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"slices"
	"time"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/members"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

var ErrDuplicate = errors.New("pair: already joined on this device")

var ErrRestoreUnavailable = errors.New("pair: inviter cannot process a restore request")

type restoreKey struct{}

// RequestRestore applies to this join attempt only. It cannot grant access
// or change membership on the inviting device.
func RequestRestore(ctx context.Context) context.Context {
	return context.WithValue(ctx, restoreKey{}, true)
}

type scopedKey struct{}

// ScopedEnrollment enables the newer pairing protocol only for a client
// that can also serve protected sync and files once enrollment succeeds.
func ScopedEnrollment(ctx context.Context, enabled bool) context.Context {
	return context.WithValue(ctx, scopedKey{}, enabled)
}

type trustedKey struct{}
type trustedGroup struct {
	binding [32]byte
	peers   members.Set
}

// FromGroup limits a fresh installation to an existing trusted group. Check
// both identities before revealing a challenge or making an admission.
func FromGroup(ctx context.Context, group home.Group, peers members.Set) context.Context {
	return context.WithValue(ctx, trustedKey{}, trustedGroup{record.PairContext(group.ID, group.RootID), peers})
}

type excludedKey struct{}

// Excluding prevents a new admission from duplicating an existing membership.
// Match the peer's binding before making a commitment or showing any digits.
func Excluding(ctx context.Context, bindings [][32]byte) context.Context {
	return context.WithValue(ctx, excludedKey{}, slices.Clone(bindings))
}

// Join makes one attempt. A failure with a pending result requires Query or
// explicit abandonment, never a fresh automatic handshake.
func Join(ctx context.Context, h *home.Home, address, name string, ui NewUI) error {
	bindings, _ := ctx.Value(excludedKey{}).([][32]byte)
	err := join(ctx, h, address, name, ui, func(peer link.ID, binding [32]byte) bool {
		if trusted, ok := ctx.Value(trustedKey{}).(trustedGroup); ok && (!trusted.peers[peer] || binding != trusted.binding) {
			return false
		}
		return !slices.Contains(bindings, binding)
	})
	if errors.Is(err, ErrDestination) {
		return ErrDuplicate
	}
	return err
}

var ErrDestination = errors.New("pair: wrong destination")

// Rejoin checks the authenticated peer and the original pairing context
// before sending a commitment or asking the user to compare digits.
func Rejoin(ctx context.Context, h *home.Home, address, name string, ui NewUI, group home.Group, peers members.Set) error {
	expected := record.PairContext(group.ID, group.RootID)
	return join(ctx, h, address, name, ui, func(id link.ID, binding [32]byte) bool {
		return peers[id] && binding == expected
	})
}

func join(ctx context.Context, h *home.Home, address, name string, ui NewUI, accept func(link.ID, [32]byte) bool) error {
	if err := record.CheckDeviceName(name); err != nil {
		return err
	}
	addr, err := link.Address(address)
	if err != nil {
		return err
	}
	return (&client{h: h, ui: ui, address: addr, name: name, destination: accept}).run(ctx, false)
}

// Query pins the original peer and reuses the saved commitment, not a new
// exporter. A negative terminal response is an outcome, not a transport error.
func Query(ctx context.Context, h *home.Home, ui NewUI) error {
	return (&client{h: h, ui: ui}).run(ctx, true)
}

type client struct {
	restore       bool
	destination   func(link.ID, [32]byte) bool
	h             *home.Home
	ui            NewUI
	address, name string
	key           *record.Key
	pending       home.Pending
	outcome       Outcome
}

func (n *client) run(ctx context.Context, query bool) error {
	if n.ui == nil {
		return home.ErrState
	}
	return n.h.WithEnrollment(query, func(key *record.Key, p home.Pending) error {
		n.key = key
		n.restore, _ = ctx.Value(restoreKey{}).(bool)
		scoped, _ := ctx.Value(scopedKey{}).(bool)
		cfg := link.Config{Key: key, EnrollScoped: scoped}
		purpose := wire.Pair
		var expected *link.ID
		if query {
			n.pending, n.address = p, p.Address
			expected, purpose = &p.OldID, wire.Result
			cfg.Handlers.Result = n.query
		} else {
			cfg.Handlers.Pair = n.pair
		}
		m, err := link.New(ctx, cfg)
		if err == nil {
			err = m.Dial(ctx, purpose, n.address, expected)
		}
		if n.outcome.Status == 0 {
			n.outcome.Status = Interrupted
			if _, ok := n.h.Pending(); ok {
				n.outcome.Status = Waiting
			}
		}
		n.ui.Result(n.outcome)
		return err
	})
}

func (n *client) pair(ctx context.Context, s *link.Session) error {
	p, err := receive(ctx, s)
	if err != nil {
		return err
	}
	if p.GetPairCtx() == nil {
		return wire.Protocol
	}
	binding := [32]byte(p.GetPairCtx())
	if n.destination != nil && !n.destination(s.Peer, binding) {
		return ErrDestination
	}
	t, err := record.NewPairing(s.PeerSPKI, n.key.SPKI(), binding, s.PairExporter)
	if err != nil {
		return wire.PairFailed
	}
	var newNonce [32]byte
	rand.Read(newNonce[:])
	c := t.Commitment(newNonce)
	if err := s.Send(&pb.Packet{Body: &pb.Packet_PairCommit{PairCommit: c[:]}}); err != nil {
		return err
	}
	p, err = receive(ctx, s)
	if err != nil {
		return err
	}
	if p.GetPairNonce() == nil {
		return wire.Protocol
	}
	if err := s.Send(nonce(newNonce)); err != nil {
		return err
	}
	n.ui.ShowCode(t.Code(newNonce, [32]byte(p.GetPairNonce())))
	p, err = receive(ctx, s)
	if err != nil {
		return err
	}
	if p.GetPairMatched() == nil {
		return wire.Protocol
	}
	if n.restore && !p.GetPairMatched().GetCanRestore() {
		return ErrRestoreUnavailable
	}
	if !time.Now().Before(s.Started.Add(window)) {
		return wire.Timeout
	}
	ok, err := prompt(ctx, s, n.ui.Confirm)
	if err != nil {
		return err
	}
	if !ok {
		return wire.PairFailed
	}
	n.pending = home.Pending{Address: n.address, Context: binding, Restore: n.restore,
		Attempt: home.Attempt{OldID: s.Peer, NewID: n.key.ID(), Commitment: c}}
	if err := n.h.Wait(ctx, n.pending); err != nil {
		return failure(err)
	}
	if err := s.Send(&pb.Packet{Body: &pb.Packet_PairConfirm{PairConfirm: n.name}, RequestRestore: n.restore}); err != nil {
		return err
	}
	return n.result(ctx, s)
}

func (n *client) query(ctx context.Context, s *link.Session) error {
	if s.Peer != n.pending.OldID || n.pending.NewID != n.key.ID() {
		return wire.PairFailed
	}
	if err := s.Send(&pb.Packet{Body: &pb.Packet_PairQuery{PairQuery: n.pending.Commitment[:]}}); err != nil {
		return err
	}
	return n.result(ctx, s)
}

func (n *client) result(ctx context.Context, s *link.Session) error {
	p, err := receive(ctx, s)
	if err != nil {
		return err
	}
	r := p.GetPairResult()
	if r == nil {
		return wire.Protocol
	}
	if r.GetStatus() != pb.PairStatus_PAIR_COMMITTED {
		// Neither negative answer may carry any device pages.
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case _, open := <-s.Events:
			if open {
				return wire.Protocol
			}
		}
		switch r.GetStatus() {
		case pb.PairStatus_PAIR_NOT_COMMITTED:
			if err := n.h.NotCommitted(ctx, n.pending.Attempt); err != nil {
				return failure(err)
			}
			n.outcome.Status = NotCommitted
			return nil
		case pb.PairStatus_PAIR_INVALID:
			err := n.h.Invalid(ctx, n.pending.Attempt)
			// The wait ends durably before credential rotation can fail.
			if _, waiting := n.h.Pending(); !waiting {
				n.outcome.Status = Invalid
			}
			return err
		default:
			return wire.Protocol
		}
	}
	var rows []*pb.Record
	for {
		p, err = receive(ctx, s)
		if err != nil {
			return err
		}
		page := p.GetDevices()
		if page == nil {
			return wire.Protocol
		}
		rows = append(rows, page.Records...)
		if !page.GetMore() {
			break
		}
	}
	return n.accept(ctx, [16]byte(r.GroupId), rows)
}

func (n *client) accept(ctx context.Context, id [16]byte, rows []*pb.Record) error {
	g := home.Group{ID: id}
	var root, added bool
	var adder string
	for _, raw := range rows {
		r, err := record.FromProto(raw, id)
		if errors.Is(err, record.ErrLimit) {
			return wire.Limit
		}
		if err != nil {
			return wire.Record
		}
		add := r.Payload().GetDeviceAdd()
		if add == nil {
			continue
		}
		target, err := record.DeviceID(add.Spki)
		if err != nil {
			return wire.Record
		}
		author := [32]byte(r.Header().DeviceId)
		if author == target {
			binding := record.PairContext(id, target)
			if subtle.ConstantTimeCompare(binding[:], n.pending.Context[:]) == 1 {
				if root && g.RootID != target {
					return wire.PairFailed
				}
				root, g.RootID = true, target
			}
		}
		if author == n.pending.OldID && bytes.Equal(add.Spki, n.key.SPKI()) {
			added = true
		}
		if target == n.pending.OldID && adder == "" {
			adder = record.DeviceName(add)
		}
	}
	if !root {
		return wire.PairFailed
	}
	d, err := link.VerifyDevices(id, g.RootID, rows)
	if err != nil {
		return err
	}
	if !added || !d.Members.Current[n.pending.OldID] || !d.Members.Current[n.pending.NewID] {
		return wire.PairFailed
	}
	if err := n.h.Join(ctx, n.pending.Attempt, g, d); err != nil {
		return failure(err)
	}
	n.outcome = Outcome{Status: Joined, Name: adder, Members: len(d.Members.Current), Restore: n.pending.Restore}
	return nil
}
