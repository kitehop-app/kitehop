package link

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

func TestAddProofRequiresLocalMember(t *testing.T) {
	a, b := peers(t)
	if err := a.ApplyDevices(t.Context(), remove(t, b.cfg.Key, a.cfg.Key, b.id)); err != nil {
		t.Fatal(err)
	}
	before := a.snapshot()
	peer := key(t)
	var batch deviceBatch
	if err := batch.add(a.Manager, additions, []*pb.Record{add(t, b.cfg.Key, peer)}); err != nil {
		t.Fatal(err)
	}
	c := &connection{manager: a.Manager, slot: slot{peer.ID(), wire.Sync}}
	if err := a.apply(t.Context(), c, batch, additions); err != wire.Membership {
		t.Fatal(err)
	}
	if a.snapshot() != before || a.AuthorKey(peer.ID()) != nil {
		t.Fatal("published proof after local removal")
	}
	if rows, err := a.cfg.Store.Devices(t.Context()); err != nil || len(rows) != len(before.rows) {
		t.Fatal(len(rows), err)
	}
}

func TestRevocationDropsPausedSends(t *testing.T) {
	root, parent, child := key(t), key(t), key(t)
	rows := []*pb.Record{add(t, root, root), add(t, root, parent), add(t, parent, child)}
	a, b := newNode(t, root, root, rows...), newNode(t, child, root, rows...)
	a.listen(t)
	e := rawClient(t, b, a, wire.Sync)
	e.authorize()
	s := await(t, a.entered)
	s.CheckDevices()
	if e.read().GetSignal() != pb.Signal_SIGNAL_CHECK_DEVICES || await(t, s.events).Kind != AlignStart {
		t.Fatal("not paused")
	}
	done := make(chan error, 4)
	for range cap(done) {
		go func() { done <- s.Send(signal(pb.Signal_SIGNAL_END)) }()
	}
	if err := a.ApplyDevices(t.Context(), remove(t, root, parent)); err != nil {
		t.Fatal(err)
	}
	for range cap(done) {
		if err := await(t, done); err != wire.Membership {
			t.Fatal(err)
		}
	}
	raw := e.conn.NetConn()
	raw.SetReadDeadline(time.Now().Add(time.Second))
	if n, err := raw.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatal(n, err)
	}
}

// net.Pipe has no send buffer. No byte can reach the reader until it reads.
type observedWrite struct {
	net.Conn
	started chan struct{}
}

func (w *observedWrite) Write(p []byte) (int, error) {
	select {
	case w.started <- struct{}{}:
	default:
	}
	return w.Conn.Write(p)
}

func TestRevocationStopsEveryByte(t *testing.T) {
	t.Run("local", func(t *testing.T) { blockedRevocation(t, false) })
	t.Run("alignment", func(t *testing.T) { blockedRevocation(t, true) })
}

func blockedRevocation(t *testing.T, fromPeer bool) {
	a, b := peers(t)
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	w := &observedWrite{Conn: left}
	client, server := tls.Client(w, a.tlsConfig(wire.Sync)), tls.Server(right, b.tlsConfig(""))
	handshake := make(chan error, 1)
	go func() { handshake <- server.HandshakeContext(t.Context()) }()
	if err := client.HandshakeContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := await(t, handshake); err != nil {
		t.Fatal(err)
	}
	// Model a cancellation callback that has not yet been scheduled.
	ctx, stop := context.WithCancelCause(t.Context())
	defer stop(nil)
	c := &connection{manager: a.Manager, slot: slot{b.id, wire.Sync}, member: true, client: true,
		ctx: ctx, stop: stop, conn: client, stream: wire.New(client, wire.Sync, time.Second)}
	if err := c.register(); err != nil {
		t.Fatal(err)
	}
	defer c.unregister()
	w.started = make(chan struct{}, 1)
	x := &exchange{connection: c}
	x.write(request{packet: signal(pb.Signal_SIGNAL_END)})
	await(t, w.started)
	queued := make(chan error, 1)
	go func() { queued <- c.writeDevices(a.snapshot().rows) }()
	removed := remove(t, a.cfg.Key, b.cfg.Key)
	if fromPeer {
		if err := b.ApplyDevices(t.Context(), removed); err != nil {
			t.Fatal(err)
		}
		x.stage = pages
		if err := x.devices(devicePages(b.snapshot().rows)[0].GetDevices()); err != wire.Membership {
			t.Fatal(err)
		}
	} else if err := a.ApplyDevices(t.Context(), removed); err != nil {
		t.Fatal(err)
	}
	// Inspect the transport, not a decoded packet: even a partial frame fails.
	right.SetReadDeadline(time.Now().Add(time.Second))
	var buf [1]byte
	if n, err := right.Read(buf[:]); n != 0 || !errors.Is(err, io.EOF) {
		t.Errorf("after removal: %d bytes, %v", n, err)
	}
	right.Close()
	if await(t, x.writing) == nil || await(t, queued) == nil || context.Cause(ctx) != wire.Membership {
		t.Fatal("revoked writer succeeded or session still live")
	}
	c.wg.Wait()
}
