package link

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/discovery"
	"github.com/kitehop-app/kitehop/internal/wire"
)

func TestAddress(t *testing.T) {
	for input, want := range map[string]string{
		"example.test": "example.test:45873", "127.0.0.1": "127.0.0.1:45873", "example.test:12": "example.test:12",
		"fe80::1%en0": "[fe80::1%en0]:45873", "[::1]:555": "[::1]:555",
	} {
		if addr, err := Address(input); err != nil || addr != want {
			t.Fatal(input, addr, err)
		}
	}
	for _, addr := range []string{"", ":12", "localhost:0", "127.0.0.1:99999"} {
		if _, err := Address(addr); err == nil {
			t.Fatal(addr)
		}
	}
}

func TestDiscoveryReconnect(t *testing.T) {
	a, b := peers(t)
	b.listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := Dialer{Manager: a.Manager, MinBackoff: 30 * time.Millisecond, MaxBackoff: 200 * time.Millisecond}
	events := make(chan discovery.Event, 2)
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx, events) }()
	event := discovery.Event{Kind: discovery.Found, Instance: "device", Host: "host", Addresses: []netip.AddrPort{netip.MustParseAddrPort(b.address)}}
	events <- event
	await(t, a.entered)
	first := await(t, b.entered)
	first.c.conn.NetConn().Close()
	await(t, first.done)
	await(t, a.entered)
	second := await(t, b.entered)
	event.Kind = discovery.Lost
	events <- event
	second.c.conn.NetConn().Close()
	await(t, second.done)
	select {
	case <-a.entered:
		t.Fatal("reconnected after loss")
	case <-time.After(150 * time.Millisecond):
	}
	cancel()
	if !errors.Is(await(t, done), context.Canceled) {
		t.Fatal("dialer did not stop")
	}
}

func TestUnknownAddressesDialSerially(t *testing.T) {
	a := newNode(t, key(t), nil)
	d := Dialer{Manager: a.Manager, MinBackoff: time.Second}
	accepted := make(chan net.Conn, 2)
	for range 2 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		d.Manual = append(d.Manual, l.Addr().String())
		go func() {
			if c, err := l.Accept(); err == nil {
				accepted <- c
			}
		}()
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx, nil) }()
	first := await(t, accepted)
	select {
	case c := <-accepted:
		c.Close()
		first.Close()
		t.Fatal("parallel unknown dials")
	case <-time.After(70 * time.Millisecond):
	}
	first.Close()
	second := await(t, accepted)
	second.Close()
	cancel()
	await(t, done)
}

func TestDialIsolation(t *testing.T) {
	a, b := peers(t)
	b.listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Hold the first attempt in TLS. A second address in that slot must
	// wait, but other peers, purposes and the unknown lane can proceed.
	stall := func(p wire.Purpose, peer *ID) net.Conn {
		t.Helper()
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		done := make(chan error, 1)
		go func() { done <- a.Dial(ctx, p, l.Addr().String(), peer) }()
		t.Cleanup(func() { await(t, done) })
		l.(*net.TCPListener).SetDeadline(time.Now().Add(time.Second))
		c, err := l.Accept()
		if err != nil {
			t.Fatal(p, err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	first := stall(wire.Sync, &b.id)
	a.dial(t, b, wire.Sync)
	other := key(t).ID()
	stall(wire.Sync, &other)
	stall(wire.File, &b.id)
	stall(wire.Result, &b.id)
	stall(wire.Sync, nil)
	select {
	case <-b.entered:
		t.Fatal("concurrent dial to the same peer and purpose")
	case <-time.After(75 * time.Millisecond):
	}
	first.Close()
	await(t, a.entered)
	await(t, b.entered)
}

func TestDialerKeepsFirstAddress(t *testing.T) {
	a, b := peers(t)
	b.listen(t)
	addr := b.address
	b.listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := Dialer{Manager: a.Manager, Manual: []string{addr, b.address}, MinBackoff: 10 * time.Millisecond}
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx, nil) }()
	first, remote := await(t, a.entered), await(t, b.entered)
	select {
	case <-first.done:
		t.Fatal("second address replaced the local connection")
	case <-remote.done:
		t.Fatal("second address replaced the remote connection")
	case <-time.After(150 * time.Millisecond):
	}
	if len(a.entered)+len(b.entered) != 0 {
		t.Fatal("duplicate session")
	}
	cancel()
	await(t, done)
}

func TestDiscoverySuppressesSelfUntilAddressChanges(t *testing.T) {
	a, b := peers(t)
	a.listen(t)
	b.listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	errs := make(chan error, 8)
	d := Dialer{Manager: a.Manager, MinBackoff: 10 * time.Millisecond, MaxBackoff: 20 * time.Millisecond,
		OnError: func(_ string, err error) {
			select {
			case errs <- err:
			case <-ctx.Done():
			}
		}}
	events := make(chan discovery.Event, 1)
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx, events) }()
	event := discovery.Event{Kind: discovery.Found, Instance: "device", Addresses: []netip.AddrPort{netip.MustParseAddrPort(a.address)}}
	events <- event
	if err := await(t, errs); err != wire.SameDevice {
		t.Fatal(err)
	}
	event.Kind = discovery.Updated
	events <- event
	select {
	case err := <-errs:
		t.Fatal("redialed self", err)
	case <-time.After(100 * time.Millisecond):
	}
	event.Addresses = []netip.AddrPort{netip.MustParseAddrPort(b.address)}
	events <- event
	if s := await(t, a.entered); s.Peer != b.id {
		t.Fatal("new address not used")
	}
	cancel()
	await(t, done)
}

func TestResultPinsPeer(t *testing.T) {
	a, b := peers(t)
	b.listen(t)
	wrong := key(t).ID()
	if err := a.Dial(t.Context(), wire.Result, b.address, &wrong); !errors.Is(err, ErrPeer) {
		t.Fatal(err)
	}
	if len(a.entered) > 0 {
		t.Fatal("query dispatched to wrong identity")
	}
}
