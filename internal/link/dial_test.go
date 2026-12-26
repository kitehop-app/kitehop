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
