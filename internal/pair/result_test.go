package pair

import (
	"context"
	"crypto/rand"
	"errors"
	"sync"
	"testing"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

func queryOnce(ctx context.Context, k *record.Key, l *listener, a home.Attempt) (pb.PairStatus, error) {
	var status pb.PairStatus
	err := dial(ctx, k, l, wire.Result, &a.OldID, func(ctx context.Context, s *link.Session) error {
		if err := s.Send(&pb.Packet{Body: &pb.Packet_PairQuery{PairQuery: a.Commitment[:]}}); err != nil {
			return err
		}
		p, err := receive(ctx, s)
		if err != nil {
			return err
		}
		status = p.GetPairResult().GetStatus()
		if status == pb.PairStatus_PAIR_COMMITTED {
			group := [16]byte(p.GetPairResult().GroupId)
			for {
				p, err = receive(ctx, s)
				if err != nil {
					return err
				}
				if p.GetDevices() == nil {
					return wire.Protocol
				}
				for _, row := range p.GetDevices().Records {
					if _, err := record.FromProto(row, group); err != nil {
						return err
					}
				}
				if !p.GetDevices().GetMore() {
					break
				}
			}
		}
		return nil
	})
	return status, err
}

func TestWaitBeforeSendAndQueryExclusion(t *testing.T) {
	d, n := fresh(t, "old"), fresh(t, "")
	u := user()
	_, l := start(t, d, u)
	key := n.Key()
	err := n.WithEnrollment(false, func(k *record.Key, _ home.Pending) error {
		return dial(t.Context(), k, l, wire.Pair, nil, func(ctx context.Context, s *link.Session) error {
			p, err := receive(ctx, s)
			if err != nil {
				return err
			}
			binding := [32]byte(p.GetPairCtx())
			tr, err := record.NewPairing(s.PeerSPKI, k.SPKI(), binding, s.PairExporter)
			if err != nil {
				return err
			}
			var rn [32]byte
			rand.Read(rn[:])
			a := home.Attempt{OldID: s.Peer, NewID: k.ID(), Commitment: tr.Commitment(rn)}
			ro, err := sendCommit(ctx, s, a.Commitment)
			if err != nil {
				return err
			}
			if err := s.Send(nonce(rn)); err != nil {
				return err
			}
			u.codes <- tr.Code(rn, ro)
			p, err = receive(ctx, s)
			if err != nil {
				return err
			}
			if p.GetPairMatched() == nil {
				return wire.Protocol
			}
			if err := n.Wait(ctx, home.Pending{Attempt: a, Address: l.addr, Context: binding}); err != nil {
				return err
			}
			_, err = queryOnce(ctx, k, l, a)
			if !errors.Is(err, wire.RemoteError{Code: wire.Busy}) {
				return errors.New("pending query not busy")
			}
			// Disconnect before sending the confirmation.
			return nil
		})
	})
	must(t, err)
	await(t, u.old)
	l.stop()
	d.reopen(t)
	n.reopen(t)
	n.check(t, false, true, 0)
	listen(t, handlers(d, NewServer(d.Home, u)), l.addr)
	must(t, Query(t.Context(), n.Home, u))
	if await(t, u.new).Status != NotCommitted || n.Key().ID() != key.ID() {
		t.Fatal("wrong negative result")
	}
	n.check(t, false, false, 0)
	d.check(t, true, false, 1)
}

// Run both real handlers and cut the response before the client accepts it.
func pendingCommit(t *testing.T, d, n *device, u *interaction) home.Pending {
	t.Helper()
	return interruptedCommit(t, d, n, u, false)
}

func interruptedCommit(t *testing.T, d, n *device, u *interaction, restore bool) home.Pending {
	t.Helper()
	var inviter OldUI = u
	if restore {
		inviter = restoringInviter{u}
	}
	server := NewServer(d.Home, inviter)
	must(t, server.OpenWindow(t.Context()))
	l := listen(t, handlers(d, server), "")
	err := n.WithEnrollment(false, func(k *record.Key, _ home.Pending) error {
		c := &client{key: k, h: n.Home, ui: u, address: l.addr, name: "new", restore: restore}
		return dial(t.Context(), k, l, wire.Pair, nil, intercept(c.pair, func(p *pb.Packet) error {
			if p.GetPairResult() != nil {
				return wire.PairFailed
			}
			return nil
		}))
	})
	if err == nil || await(t, u.old).Status != Added {
		t.Fatal("did not stop after commit")
	}
	l.stop()
	p, ok := n.Pending()
	if !ok {
		t.Fatal("missing pending query")
	}
	return p
}

func TestQueryBindingAndGlobalLimit(t *testing.T) {
	d, n := fresh(t, "old"), fresh(t, "")
	u := user()
	p := pendingCommit(t, d, n, u)
	wrong, err := record.GenerateKey()
	must(t, err)
	impostor := listen(t, link.Config{Key: wrong, Handlers: link.Handlers{Result: waitPacket}}, p.Address)
	if err := Query(t.Context(), n.Home, u); !errors.Is(err, link.ErrPeer) || await(t, u.new).Status != Waiting {
		t.Fatal("accepted wrong responder")
	}
	impostor.stop()
	l := listen(t, handlers(d, NewServer(d.Home, u)), p.Address)
	changed := p.Attempt
	changed.Commitment[0] ^= 1
	previous, _ := d.Group()
	previous.ID[0] ^= 1
	stale := changed
	stale.NewID = wrong.ID()
	must(t, d.Remember(t.Context(), previous, stale))
	for _, tc := range []struct {
		k *record.Key
		a home.Attempt
	}{{wrong, p.Attempt}, {n.Key(), changed}, {wrong, stale}} {
		status, err := queryOnce(t.Context(), tc.k, l, tc.a)
		must(t, err)
		if status != pb.PairStatus_PAIR_INVALID {
			t.Fatal("inferred unrelated result")
		}
	}
	var wg sync.WaitGroup
	for range queriesPerMinute - 3 {
		wg.Go(func() {
			status, err := queryOnce(t.Context(), n.Key(), l, p.Attempt)
			if err != nil || status != pb.PairStatus_PAIR_COMMITTED {
				t.Error("repeated query failed")
			}
		})
	}
	wg.Wait()
	wantCode(t, Query(t.Context(), n.Home, u), wire.Busy)
	if await(t, u.new).Status != Waiting {
		t.Fatal("busy ended wait")
	}
	n.check(t, false, true, 0)
	rows, err := d.Config().Store.Devices(t.Context())
	must(t, err)
	if len(rows) != 2 {
		t.Fatal("query wrote another addition")
	}
}

func TestDestroyOriginalIdentity(t *testing.T) {
	for _, mode := range []string{"abandon", "interrupted deletion", "invalid old", "invalid new", "invalid delete failure", "invalid write failure"} {
		t.Run(mode, func(t *testing.T) {
			d, n := fresh(t, "old"), fresh(t, "")
			u := user()
			p := pendingCommit(t, d, n, u)
			key := n.Key()
			if !n.keys.contains(t, key) {
				t.Fatal("missing original credential")
			}
			switch mode {
			case "abandon":
				must(t, n.Abandon(t.Context()))
			case "interrupted deletion":
				n.keys.failDelete = true
				if !errors.Is(n.Abandon(t.Context()), home.ErrKey) || n.Key() != nil {
					t.Fatal("failed reset allowed identity reuse")
				}
				n.keys.failDelete = false
			default:
				g, _ := d.Group()
				target := key.ID()
				if mode == "invalid old" {
					target = d.Key().ID()
				}
				r, err := d.Key().NewDeviceRemove(g.ID, 1, target, nil)
				must(t, err)
				l := listen(t, handlers(d, NewServer(d.Home, u)), p.Address)
				must(t, l.ApplyDevices(t.Context(), r.Proto()))
				n.keys.failDelete = mode == "invalid delete failure"
				n.keys.failSet = mode == "invalid write failure"
				err = Query(t.Context(), n.Home, u)
				if n.keys.failDelete || n.keys.failSet {
					if !errors.Is(err, home.ErrKey) || n.Key() != nil {
						t.Errorf("got %v, want credential error with no usable key", err)
					}
					n.keys.failDelete, n.keys.failSet = false, false
				} else {
					must(t, err)
				}
				if got := await(t, u.new).Status; got != Invalid {
					t.Errorf("got status %v, want Invalid", got)
				}
				n.check(t, false, false, 0)
			}
			n.reopen(t)
			n.check(t, false, false, 0)
			if n.Key().ID() == key.ID() || n.keys.contains(t, key) {
				t.Fatal("original credential retained")
			}
			if mode == "abandon" {
				d.check(t, true, false, 2)
			}
		})
	}
}

func TestRejectIncompleteOrUnboundResult(t *testing.T) {
	d, n := fresh(t, "old"), fresh(t, "")
	u := user()
	p := pendingCommit(t, d, n, u)
	g, _ := d.Group()
	_, set, err := d.Lookup(t.Context(), p.Attempt)
	must(t, err)
	for _, kind := range []string{"partial page", "different root", "different member", "different adder", "removed", "bad signature", "negative with devices"} {
		t.Run(kind, func(t *testing.T) {
			cfg := d.Config()
			rows := set.Pages()[0].GetDevices().Records
			page := proto.CloneOf(set.Pages()[0])
			status := pb.PairStatus_PAIR_COMMITTED
			r := &pb.PairResult{Status: &status, GroupId: g.ID[:]}
			want := wire.PairFailed
			switch kind {
			case "partial page":
				page.GetDevices().More = proto.Bool(true)
			case "bad signature":
				page.GetDevices().Records[0].Signature[0] ^= 1
				want = wire.Record
			case "negative with devices":
				status = pb.PairStatus_PAIR_INVALID
				r.GroupId = nil
				want = wire.Protocol
			case "different root":
				k, err := record.GenerateKey()
				must(t, err)
				self, err := k.NewDeviceAdd(g.ID, 1, k.SPKI(), "foreign")
				must(t, err)
				page.GetDevices().Records = []*pb.Record{self.Proto()}
			case "different member":
				self, err := d.Key().NewDeviceAdd(g.ID, 1, d.Key().SPKI(), "old")
				must(t, err)
				page.GetDevices().Records = []*pb.Record{self.Proto()}
			case "different adder":
				k, err := record.GenerateKey()
				must(t, err)
				self, err := d.Key().NewDeviceAdd(g.ID, 1, d.Key().SPKI(), "old")
				must(t, err)
				first, err := d.Key().NewDeviceAdd(g.ID, 2, k.SPKI(), "other")
				must(t, err)
				second, err := k.NewDeviceAdd(g.ID, 3, n.Key().SPKI(), "new")
				must(t, err)
				other, err := link.VerifyDevices(g.ID, g.RootID, []*pb.Record{self.Proto(), first.Proto(), second.Proto()})
				must(t, err)
				page = other.Pages()[0]
			case "removed":
				remove, err := d.Key().NewDeviceRemove(g.ID, 2, n.Key().ID(), nil)
				must(t, err)
				invalid, err := link.VerifyDevices(g.ID, g.RootID, append(rows, remove.Proto()))
				must(t, err)
				page = invalid.Pages()[0]
			}
			cfg.Handlers.Result = func(ctx context.Context, s *link.Session) error {
				if _, err := receive(ctx, s); err != nil {
					return err
				}
				if err := s.Send(&pb.Packet{Body: &pb.Packet_PairResult{PairResult: r}}); err != nil {
					return err
				}
				return s.Send(page)
			}
			l := listen(t, cfg, p.Address)
			err := Query(t.Context(), n.Home, u)
			if err == nil || await(t, u.new).Status != Waiting {
				t.Fatal("accepted invalid result")
			}
			if kind != "partial page" {
				wantCode(t, err, want)
			}
			l.stop()
			n.reopen(t)
			n.check(t, false, true, 0)
		})
	}
	listen(t, handlers(d, NewServer(d.Home, u)), p.Address)
	must(t, Query(t.Context(), n.Home, u))
	n.check(t, true, false, 2)
}

func TestRestoreChoiceSurvivesInterruptedResponse(t *testing.T) {
	for _, restore := range []bool{true, false} {
		d, n := fresh(t, "Host"), fresh(t, "")
		u := user()
		p := interruptedCommit(t, d, n, u, restore)
		n.reopen(t)
		l := listen(t, handlers(d, NewServer(d.Home, u)), p.Address)
		must(t, Query(t.Context(), n.Home, u))
		if out := await(t, u.new); out.Status != Joined || out.Restore != restore {
			t.Fatal("query lost the original choice")
		}
		l.stop()
	}
}
