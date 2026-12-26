package link

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/keystore"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

type testKeys map[string][]byte

func (k testKeys) Get(name string) ([]byte, error) {
	if b, ok := k[name]; ok {
		return bytes.Clone(b), nil
	}
	return nil, keystore.ErrNotFound
}
func (k testKeys) Set(name string, b []byte) error { k[name] = bytes.Clone(b); return nil }
func (k testKeys) Delete(name string) error        { delete(k, name); return nil }
func (k testKeys) IsFallback() bool                { return false }

func key(t *testing.T) *record.Key {
	t.Helper()
	k, err := record.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

var group = [16]byte{4}

func add(t *testing.T, a, b *record.Key) *pb.Record {
	t.Helper()
	r, err := a.NewDeviceAdd(group, 1, b.SPKI(), "test")
	if err != nil {
		t.Fatal(err)
	}
	return r.Proto()
}

func remove(t *testing.T, a, b *record.Key, keep ...ID) *pb.Record {
	t.Helper()
	r, err := a.NewDeviceRemove(group, 2, b.ID(), keep)
	if err != nil {
		t.Fatal(err)
	}
	return r.Proto()
}

type observed struct {
	*Session
	events chan Event
	done   chan struct{}
}

type node struct {
	*Manager
	entered chan *observed
	errs    chan error
	address string
}

func newNode(t *testing.T, k, root *record.Key, rows ...*pb.Record) *node {
	t.Helper()
	n := &node{entered: make(chan *observed, 16), errs: make(chan error, 32)}
	h := func(ctx context.Context, s *Session) error {
		o := &observed{s, make(chan Event, 64), make(chan struct{})}
		defer close(o.done)
		select {
		case n.entered <- o:
		case <-ctx.Done():
			return ctx.Err()
		}
		for {
			select {
			case e, ok := <-s.Events:
				if !ok {
					return nil
				}
				select {
				case o.events <- e:
				case <-ctx.Done():
					return ctx.Err()
				}
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	cfg := Config{Key: k, Handlers: Handlers{Sync: h, File: h, Pair: h, Result: h}, Timeouts: Timeouts{Handshake: 2 * time.Second, Progress: 2 * time.Second},
		OnError: func(_ net.Addr, err error) {
			select {
			case n.errs <- err:
			default:
			}
		}}
	if root != nil {
		s, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "data"), make(testKeys))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		})
		cfg.Store, cfg.GroupID, cfg.RootID = s, group, root.ID()
	}
	m, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	n.Manager = m
	if len(rows) > 0 {
		if err = m.ApplyDevices(t.Context(), rows...); err != nil {
			t.Fatal(err)
		}
	}
	return n
}

func (n *node) listen(t *testing.T) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	n.address = l.Addr().String()
	done := make(chan error, 1)
	go func() { done <- n.Serve(t.Context(), l) }()
	t.Cleanup(func() {
		if err := await(t, done); !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})
}

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(4 * time.Second):
		t.Fatal("timed out")
		panic("unreachable")
	}
}

func eventually(t *testing.T, f func() bool) {
	t.Helper()
	end := time.Now().Add(3 * time.Second)
	for !f() {
		if time.Now().After(end) {
			t.Fatal("condition not met")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (n *node) dial(t *testing.T, b *node, p wire.Purpose) <-chan error {
	t.Helper()
	ch := make(chan error, 1)
	done := make(chan struct{})
	go func() { defer close(done); ch <- n.Dial(t.Context(), p, b.address, &b.id) }()
	t.Cleanup(func() { await(t, done) })
	return ch
}

func peers(t *testing.T) (*node, *node) {
	t.Helper()
	a, b := key(t), key(t)
	r, ab := add(t, a, a), add(t, a, b)
	return newNode(t, a, a, r, ab), newNode(t, b, a, r, ab)
}

func TestSameIdentity(t *testing.T) {
	a := newNode(t, key(t), nil)
	a.listen(t)
	for _, p := range []wire.Purpose{wire.Sync, wire.File, wire.Pair, wire.Result} {
		if err := await(t, a.dial(t, a, p)); !errors.Is(err, wire.SameDevice) {
			t.Fatal(p, err)
		}
		if err := await(t, a.errs); !errors.Is(err, wire.SameDevice) {
			t.Fatal(p, err)
		}
	}
}

func TestHandlers(t *testing.T) {
	a, b := peers(t)
	b.listen(t)
	n := newNode(t, key(t), nil)
	for _, p := range []wire.Purpose{wire.Pair, wire.Result, wire.Sync, wire.File} {
		c := a
		if !p.Grouped() {
			c = n
		}
		c.dial(t, b, p)
		out, in := await(t, c.entered), await(t, b.entered)
		if !out.Client || in.Client || in.Purpose != p || out.Purpose != p || in.Peer != c.id || out.Peer != b.id || !bytes.Equal(in.PeerSPKI, c.cfg.Key.SPKI()) {
			t.Fatal("wrong session")
		}
		if p == wire.Pair && (in.PairExporter == [32]byte{} || in.PairExporter != out.PairExporter) {
			t.Fatal("exporter")
		}
	}
}

func TestOtherGroup(t *testing.T) {
	a, b := peers(t)
	b.cfg.GroupID[1] = 1
	b.listen(t)
	if err := await(t, a.dial(t, b, wire.Sync)); !errors.Is(err, wire.Group) {
		t.Fatal(err)
	}
	if len(a.entered)+len(b.entered) != 0 {
		t.Fatal("handler before group check")
	}
}

func TestUnknownBothDirectionsAndMultiplePaths(t *testing.T) {
	r, a, b, c := key(t), key(t), key(t), key(t)
	rr := add(t, r, r)
	x := newNode(t, a, r, rr, add(t, r, a), add(t, r, c), add(t, c, a), add(t, a, c))
	y := newNode(t, b, r, rr, add(t, r, b), add(t, r, r))
	y.listen(t)
	x.dial(t, y, wire.Sync)
	await(t, x.entered)
	await(t, y.entered)
	for _, n := range []*node{x, y} {
		rows, err := n.cfg.Store.Devices(t.Context())
		if err != nil || len(rows) != 7 {
			t.Fatal(len(rows), err)
		}
		reloaded, err := New(t.Context(), n.cfg)
		if err != nil || len(reloaded.Members().Current) != 4 {
			t.Fatal(err)
		}
	}
	if err := y.ApplyDevices(t.Context(), remove(t, b, c)); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return x.Members().Removed[c.ID()] })
	if !x.Members().Current[a.ID()] {
		t.Fatal("lost alternate path")
	}
}

func TestStalePath(t *testing.T) {
	r, a, b := key(t), key(t), key(t)
	rr, ra, ab := add(t, r, r), add(t, r, a), add(t, a, b)
	x := newNode(t, r, r, rr, ra, remove(t, r, a))
	y := newNode(t, b, r, rr, ra, ab)
	x.listen(t)
	err := await(t, y.dial(t, x, wire.File))
	if !errors.Is(err, wire.RemoteError{Code: wire.Membership}) {
		t.Fatal(err)
	}
	if len(x.entered)+len(y.entered) != 0 || x.Members().Ever[b.ID()] || x.AuthorKey(b.ID()) != nil {
		t.Error("stale path published")
	}
	if rows, err := x.cfg.Store.Devices(t.Context()); err != nil || len(rows) != 3 {
		t.Fatalf("stale path persisted: %d rows, %v", len(rows), err)
	}
}

func TestFinalAlignmentRevokes(t *testing.T) {
	r, a, b, c := key(t), key(t), key(t), key(t)
	rr, ra, ab, cb := add(t, r, r), add(t, r, a), add(t, a, b), add(t, c, b)
	// Each endpoint still sees a path through a different parent.
	rc := add(t, r, c)
	x := newNode(t, r, r, rr, ra, rc, ab, cb, remove(t, r, a))
	y := newNode(t, b, r, rr, ra, rc, ab, cb, remove(t, r, c))
	x.listen(t)
	if err := await(t, y.dial(t, x, wire.Sync)); !errors.Is(err, wire.RemoteError{Code: wire.Membership}) {
		t.Fatal(err)
	}
	if x.Members().Current[b.ID()] || len(x.entered)+len(y.entered) != 0 {
		t.Fatal("authorization survived union")
	}
}

func TestRemovalNotice(t *testing.T) {
	a, b := peers(t)
	if err := a.ApplyDevices(t.Context(), remove(t, a.cfg.Key, b.cfg.Key)); err != nil {
		t.Fatal(err)
	}
	a.listen(t)
	if err := await(t, b.dial(t, a, wire.Sync)); err != nil {
		t.Fatal(err)
	}
	if !b.Members().Removed[b.id] || len(a.entered)+len(b.entered) != 0 {
		t.Fatal("notice not applied")
	}
}

func TestMutualRemoval(t *testing.T) {
	a, b := peers(t)
	keep := make([]ID, 6000)
	for i := range keep {
		binary.BigEndian.PutUint64(keep[i][24:], uint64(i))
	}
	for _, n := range []*node{a, b} {
		peer := a
		if n == a {
			peer = b
		}
		if err := n.ApplyDevices(t.Context(), remove(t, n.cfg.Key, peer.cfg.Key, keep...)); err != nil {
			t.Fatal(err)
		}
	}
	b.listen(t)
	if err := await(t, a.dial(t, b, wire.Sync)); err != nil {
		t.Fatal(err)
	}
	if a.Members().Removed[a.id] || b.Members().Removed[b.id] || len(a.entered)+len(b.entered) != 0 {
		t.Fatal("parsed discarded input")
	}
}

func TestReportsAndLiveRevocation(t *testing.T) {
	a, b := peers(t)
	r1 := remove(t, a.cfg.Key, key(t))
	if err := a.ApplyDevices(t.Context(), r1); err != nil {
		t.Fatal(err)
	}
	b.listen(t)
	a.dial(t, b, wire.Sync)
	s1, s2 := await(t, a.entered), await(t, b.entered)
	a.dial(t, b, wire.File)
	f1, f2 := await(t, a.entered), await(t, b.entered)
	eventually(t, func() bool { return len(a.Confirmations(b.id)) == 1 && len(b.Confirmations(a.id)) == 1 })
	r2 := remove(t, b.cfg.Key, key(t))
	if err := b.ApplyDevices(t.Context(), r2); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return len(a.Confirmations(b.id)) == 2 && len(b.Confirmations(a.id)) == 2 })
	if !slices.Contains(a.Confirmations(b.id), sha256.Sum256(r2.Header)) {
		t.Fatal("missing incremental report")
	}
	for _, s := range []*observed{s1, s2, f1, f2} {
		if await(t, s.events).Kind != AlignStart || await(t, s.events).Kind != AlignEnd {
			t.Fatal("alignment events")
		}
	}
	if err := a.ApplyDevices(t.Context(), remove(t, a.cfg.Key, b.cfg.Key)); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*observed{s1, s2, f1, f2} {
		await(t, s.done)
	}
}

func TestSimultaneousDial(t *testing.T) {
	a, b := peers(t)
	if bytes.Compare(a.id[:], b.id[:]) > 0 {
		a, b = b, a
	}
	a.listen(t)
	b.listen(t)
	a.dial(t, b, wire.Sync)
	b.dial(t, a, wire.Sync)
	for _, n := range []*node{a, b} {
		for {
			s := await(t, n.entered)
			if s.Client == (n == a) {
				break
			}
		}
		n.mu.Lock()
		for _, c := range n.active {
			if c.client != (n == a) {
				n.mu.Unlock()
				t.Fatal("wrong direction")
			}
		}
		n.mu.Unlock()
	}
}

func TestClosingConnectionDoesNotWinRedial(t *testing.T) {
	a, b := peers(t)
	if bytes.Compare(a.id[:], b.id[:]) > 0 {
		a, b = b, a
	}
	key := slot{a.id, wire.Sync}
	ctx, stop := context.WithCancelCause(t.Context())
	old := &connection{manager: b.Manager, slot: key, ctx: ctx, stop: stop}
	if err := old.register(); err != nil {
		t.Fatal(err)
	}
	stop(wire.Protocol) // still registered while draining
	release, _ := b.claimDial(key, true)
	if release == nil {
		t.Fatal("closing connection blocked redial")
	}
	defer release()
	next := &connection{manager: b.Manager, slot: key, ctx: t.Context(), client: true}
	if err := next.register(); err != nil {
		t.Fatal("closing connection won direction tie:", err)
	}
	defer next.unregister()
	old.unregister()
	if b.active[key] != next {
		t.Fatal("old connection unregistered its replacement")
	}
}

func TestReplaceWithoutClose(t *testing.T) {
	a, b := peers(t)
	b.listen(t)
	first := a.dial(t, b, wire.Sync)
	oldA, oldB := await(t, a.entered), await(t, b.entered)
	// A restarted process has no handle to its old TCP connection.
	restarted, err := New(t.Context(), a.cfg)
	if err != nil {
		t.Fatal(err)
	}
	newA := &node{Manager: restarted, entered: a.entered}
	newA.dial(t, b, wire.Sync)
	await(t, oldA.done)
	await(t, oldB.done)
	await(t, first)
	s := await(t, a.entered)
	other := await(t, b.entered)
	if err = s.Send(signal(pb.Signal_SIGNAL_END)); err != nil {
		t.Fatal(err)
	}
	if await(t, other.events).Packet.GetSignal() != pb.Signal_SIGNAL_END {
		t.Fatal("replacement not live")
	}
}

func TestDeviceBatchAtomic(t *testing.T) {
	a, b := peers(t)
	stranger := key(t)
	bad := add(t, stranger, stranger)
	for _, r := range []*pb.Record{bad, remove(t, stranger, b.cfg.Key)} {
		err := a.ApplyDevices(t.Context(), add(t, a.cfg.Key, key(t)), r)
		if !errors.Is(err, wire.Record) {
			t.Fatal(err)
		}
	}
	dup := a.snapshot().rows[sortedIDs(a.snapshot().rows)[0]].packetRecord()
	dup.Signature = bytes.Clone(dup.Signature)
	dup.Signature[len(dup.Signature)-1] ^= 1
	if err := a.ApplyDevices(t.Context(), dup); err != wire.Record {
		t.Fatal(err)
	}
	rows, err := a.cfg.Store.Devices(t.Context())
	if err != nil || len(rows) != 2 {
		t.Fatal(len(rows), err)
	}
}
