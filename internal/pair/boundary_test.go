package pair

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

// Stop at an event boundary on an otherwise normal TLS connection. The packet
// has crossed the wire but has not been delivered to the receiving handler.
func intercept(h link.Handler, before func(*pb.Packet) error) link.Handler {
	return func(ctx context.Context, s *link.Session) error {
		ctx, cancel := context.WithCancelCause(ctx)
		view := *s
		events := make(chan link.Event)
		view.Events = events
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-ctx.Done():
					return
				case e := <-s.Events:
					if err := before(e.Packet); err != nil {
						cancel(err)
						return
					}
					select {
					case events <- e:
					case <-ctx.Done():
						return
					}
				}
			}
		}()
		defer func() { cancel(nil); <-done }()
		return h(ctx, &view)
	}
}

func TestInterruptedExchange(t *testing.T) {
	for _, tc := range []struct {
		at                 string
		waiting, committed bool
	}{
		{"context", false, false}, {"commitment", false, false}, {"old nonce", false, false},
		{"new nonce", false, false}, {"display", false, false}, {"matched", false, false},
		{"user confirmation", false, false}, {"confirmation packet", true, false},
		{"result", true, true}, {"devices", true, true},
	} {
		t.Run(tc.at, func(t *testing.T) {
			d, n := fresh(t, "old"), fresh(t, "")
			key := n.Key().ID()
			u := user()
			o := NewServer(d.Home, u)
			must(t, o.OpenWindow(t.Context()))
			connection, disconnect := context.WithCancel(t.Context())
			defer disconnect()
			var hit atomic.Bool
			cut := func(name string) error {
				if name == tc.at {
					hit.Store(true)
					disconnect()
					return context.Canceled
				}
				return nil
			}
			u.input = func(ctx context.Context) (string, error) {
				select {
				case code := <-u.codes:
					return code, cut("display")
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}
			u.confirm = func(context.Context) (bool, error) { return true, cut("user confirmation") }
			cfg := handlers(d, o)
			cfg.Handlers.Pair = intercept(o.Pair, func(p *pb.Packet) error {
				switch {
				case p.GetPairCommit() != nil:
					return cut("commitment")
				case p.GetPairNonce() != nil:
					return cut("new nonce")
				case p.GetPairConfirm() != "":
					if _, ok := n.Pending(); !ok {
						t.Error("confirmation before durable wait")
					}
					return cut("confirmation packet")
				}
				return nil
			})
			l := listen(t, cfg, "")
			err := n.WithEnrollment(false, func(k *record.Key, _ home.Pending) error {
				c := &client{key: k, h: n.Home, ui: u, address: l.addr, name: "new"}
				return dial(connection, k, l, wire.Pair, nil, intercept(c.pair, func(p *pb.Packet) error {
					switch {
					case p.GetPairCtx() != nil:
						return cut("context")
					case p.GetPairNonce() != nil:
						return cut("old nonce")
					case p.GetPairMatched() != nil:
						return cut("matched")
					case p.GetPairResult() != nil:
						return cut("result")
					case p.GetDevices() != nil:
						return cut("devices")
					}
					return nil
				}))
			})
			if !hit.Load() || err == nil {
				t.Fatal("did not interrupt exchange")
			}
			l.stop()
			if tc.at == "context" || tc.at == "commitment" {
				if len(u.old) != 0 {
					t.Fatal("warned before sending a nonce")
				}
			} else if !tc.committed && (len(u.old) != 1 || (<-u.old).Status != DoNotConfirm) {
				t.Fatal("missing warning after sending a nonce")
			}
			n.reopen(t)
			d.reopen(t)
			n.check(t, false, tc.waiting, 0)
			if n.Key().ID() != key {
				t.Fatal("identity changed on failure")
			}
			if tc.committed {
				d.check(t, true, false, 2)
			} else {
				d.check(t, true, false, 1)
			}
			if !tc.waiting {
				return
			}
			if err := Join(t.Context(), n.Home, l.addr, "new", u); !errors.Is(err, home.ErrState) {
				t.Fatal("new attempt while pending")
			}
			if _, err := n.CreateGroup(t.Context(), "new"); !errors.Is(err, home.ErrState) {
				t.Fatal("created group while pending")
			}
			if err := Query(t.Context(), n.Home, u); err == nil || await(t, u.new).Status != Waiting {
				t.Fatal("unreachable peer cleared wait")
			}
			listen(t, handlers(d, NewServer(d.Home, u)), l.addr)
			must(t, Query(t.Context(), n.Home, u))
			got := await(t, u.new)
			if tc.committed && got.Status != Joined || !tc.committed && got.Status != NotCommitted {
				t.Fatal("wrong recovery outcome")
			}
			n.check(t, tc.committed, false, 2)
			if n.Key().ID() != key {
				t.Fatal("changed key on recovery")
			}
		})
	}
}

func TestTranscriptAndEarlyConfirmation(t *testing.T) {
	for _, change := range []string{"old key", "new key", "context", "exporter", "old nonce", "new nonce", "early confirm"} {
		t.Run(change, func(t *testing.T) {
			d, n := fresh(t, "old"), fresh(t, "")
			u := user()
			_, l := start(t, d, u)
			other, err := record.GenerateKey()
			must(t, err)
			err = dial(t.Context(), n.Key(), l, wire.Pair, nil, func(ctx context.Context, s *link.Session) error {
				p, err := receive(ctx, s)
				if err != nil {
					return err
				}
				old, next, binding, ep := s.PeerSPKI, n.Key().SPKI(), [32]byte(p.GetPairCtx()), s.PairExporter
				switch change {
				case "old key":
					old = other.SPKI()
				case "new key":
					next = other.SPKI()
				case "context":
					binding[0] ^= 1
				case "exporter":
					ep[0] ^= 1
				}
				tr, err := record.NewPairing(old, next, binding, ep)
				if err != nil {
					return err
				}
				var rn [32]byte
				rand.Read(rn[:])
				ro, err := sendCommit(ctx, s, tr.Commitment(rn))
				if err != nil {
					return err
				}
				if change == "new nonce" {
					rn[0] ^= 1
				}
				if err := s.Send(nonce(rn)); err != nil {
					return err
				}
				switch change {
				case "old nonce":
					altered := ro
					for subtle.ConstantTimeCompare([]byte(tr.Code(rn, altered)), []byte(tr.Code(rn, ro))) == 1 {
						rand.Read(altered[:])
					}
					u.codes <- tr.Code(rn, altered)
				case "early confirm":
					<-u.entered
					if err := s.Send(&pb.Packet{Body: &pb.Packet_PairConfirm{PairConfirm: "new"}}); err != nil {
						return err
					}
				}
				return waitPacket(ctx, s)
			})
			want := wire.PairFailed
			if change == "early confirm" {
				want = wire.Protocol
			}
			wantCode(t, err, want)
			if await(t, u.old).Status != DoNotConfirm || u.matched.Load() {
				t.Fatal("accepted invalid attempt")
			}
			d.check(t, true, false, 1)
		})
	}
}

func TestPromptKeepsTimeoutCause(t *testing.T) {
	ctx, cancel := context.WithDeadlineCause(t.Context(), time.Time{}, wire.Timeout)
	defer cancel()
	// An immediate return can make both the input and cancellation ready.
	ask := func(ctx context.Context) (string, error) { return "", ctx.Err() }
	for range 1000 {
		if _, err := prompt(ctx, &link.Session{}, ask); !errors.Is(err, wire.Timeout) {
			t.Fatalf("got %v, want %v", err, wire.Timeout)
		}
	}
}

func TestWindowDeadlineStopsInput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := user()
		o := &Server{ui: u, until: time.Now().Add(300 * time.Millisecond)}
		ctx, a, err := o.begin(t.Context())
		must(t, err)
		done := make(chan error, 1)
		go func() {
			_, err := prompt(ctx, &link.Session{}, u.Input)
			done <- err
		}()
		await(t, u.entered)
		time.Sleep(299 * time.Millisecond)
		synctest.Wait()
		if ctx.Err() != nil || len(u.cleared) != 0 {
			t.Fatal("input stopped before the window expired")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) || len(u.cleared) != 1 {
			t.Fatal("window deadline did not stop input")
		}
		wantCode(t, await(t, done), wire.Timeout)
		o.finish(a)
		_, _, err = o.begin(t.Context())
		wantCode(t, err, wire.Busy)
	})
}

func TestWindowExpiresAtPrompt(t *testing.T) {
	d, n := fresh(t, "old"), fresh(t, "")
	u := user()
	u.show = func(string) {}
	o, l := start(t, d, u)
	// Deliver the timeout only once input is actually pending. TLS and the
	// durable write before Input must not consume the prompt's time budget.
	done := make(chan error, 1)
	go func() { done <- Join(t.Context(), n.Home, l.addr, "new", u) }()
	await(t, u.entered)
	o.mu.Lock()
	if o.active == nil {
		o.mu.Unlock()
		t.Fatal("no active attempt at input")
	}
	o.until = time.Now()
	o.active.cancel(wire.Timeout)
	o.mu.Unlock()
	wantCode(t, await(t, done), wire.Timeout)
	await(t, u.cleared)
	if await(t, u.old).Status != DoNotConfirm || u.matched.Load() {
		t.Fatal("expired input was accepted")
	}
	wantCode(t, dial(t.Context(), n.Key(), l, wire.Pair, nil, waitPacket), wire.Busy)
	n.check(t, false, false, 0)
}

func TestDeadlineWhileWaitingForWriter(t *testing.T) {
	d, n := fresh(t, "old"), fresh(t, "")
	u := user()
	db := d.Config().Store
	locked, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	u.confirm = func(context.Context) (bool, error) {
		go func() {
			done <- db.UpdateLocal(t.Context(), func(*store.LocalTx) error {
				close(locked)
				select {
				case <-release:
				case <-t.Context().Done():
				}
				return nil
			})
		}()
		<-locked
		return true, nil
	}
	o, l := start(t, d, u)
	o.mu.Lock()
	o.until = time.Now().Add(500 * time.Millisecond)
	o.mu.Unlock()
	err := Join(t.Context(), n.Home, l.addr, "new", u)
	close(release)
	wantCode(t, err, wire.Timeout)
	must(t, await(t, done))
	if await(t, u.new).Status != Waiting {
		t.Fatal("lost wait after writer timeout")
	}
	must(t, Query(t.Context(), n.Home, u))
	if await(t, u.new).Status != NotCommitted {
		t.Fatal("expired admission committed")
	}
	d.check(t, true, false, 1)
}

func TestMembershipAtCommit(t *testing.T) {
	for _, kind := range []string{"already current", "new removed", "old removed", "old removed by live manager", "lost path"} {
		t.Run(kind, func(t *testing.T) {
			d, n := fresh(t, "old"), fresh(t, "")
			g, _ := d.Group()
			u := user()
			cfg := d.Config()
			root, err := cfg.Store.Devices(t.Context())
			must(t, err)
			var changes []*pb.Record
			switch kind {
			case "already current":
				add, err := d.Key().NewDeviceAdd(g.ID, 1, n.Key().SPKI(), "existing")
				must(t, err)
				changes = append(changes, add.Proto())
			case "lost path":
				parent, err := record.GenerateKey()
				must(t, err)
				first, err := d.Key().NewDeviceAdd(g.ID, 1, parent.SPKI(), "parent")
				must(t, err)
				second, err := parent.NewDeviceAdd(g.ID, 2, n.Key().SPKI(), "previous")
				must(t, err)
				remove, err := d.Key().NewDeviceRemove(g.ID, 3, parent.ID(), nil)
				must(t, err)
				changes = append(changes, first.Proto(), second.Proto(), remove.Proto())
			default:
				id := d.Key().ID()
				if kind == "new removed" {
					id = n.Key().ID()
				}
				remove, err := d.Key().NewDeviceRemove(g.ID, 1, id, nil)
				must(t, err)
				changes = append(changes, remove.Proto())
			}
			all := append([]*pb.Record{{Header: root[0].Header, Signature: root[0].Signature, Payload: root[0].Payload}}, changes...)
			set, err := link.VerifyDevices(g.ID, g.RootID, all)
			must(t, err)
			_, l := start(t, d, u)
			u.confirm = func(ctx context.Context) (bool, error) {
				// A second writer can change the graph without updating this manager's cache.
				if kind == "old removed by live manager" {
					return true, l.ApplyDevices(ctx, changes...)
				}
				return true, cfg.Store.Save(ctx, set.Rows...)
			}
			err = Join(t.Context(), n.Home, l.addr, "new", u)
			want := len(all)
			if kind == "lost path" {
				must(t, err)
				want++
				n.check(t, true, false, 2)
			} else if kind == "old removed by live manager" {
				if err == nil {
					t.Fatal("committed after removal")
				}
				wantCode(t, await(t, l.errs), wire.Membership)
			} else {
				wantCode(t, err, wire.Membership)
			}
			rows, err := cfg.Store.Devices(t.Context())
			must(t, err)
			if len(rows) != want {
				t.Fatal("unexpected device addition")
			}
		})
	}
}
