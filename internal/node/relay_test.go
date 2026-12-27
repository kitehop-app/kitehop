package node_test

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/relay"
)

func TestRelayNodeLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	c := newChat(t)
	old := c.device.Bind(ctx)
	host, device := c.host.ID(), c.device.ID()
	other := newChat(t) // identical display names, independent identities
	if err := c.host.SendRelay(ctx, other.device.ID(), relay.Text, []byte("wrong room")); err != relay.ErrUnavailable {
		t.Fatal(err)
	}

	offer := func(text string) relay.Offer {
		t.Helper()
		check(t, c.host.SendRelay(ctx, c.device.ID(), relay.Text, []byte(text)))
		peers, pending, err := c.device.Relay(ctx)
		check(t, err)
		if len(peers) != 1 || peers[0] != host || len(pending) != 1 || pending[0].Peer != host || pending[0].Size != len(text) {
			t.Fatalf("unexpected relay state: %x %+v", peers, pending)
		}
		return pending[0]
	}
	first := offer("discard")
	var changed node.Event
	for changed.Kind != node.RelayChanged {
		select {
		case changed = <-c.device.Events():
		case <-ctx.Done():
			t.Fatal("missing relay notification")
		}
	}
	if changed.Message.Kind != 0 || changed.Retired == nil {
		t.Fatal("relay notification used message channel or missing generation")
	}
	check(t, c.device.DismissRelay(ctx, first.ID))
	if _, err := c.device.TakeRelay(ctx, first.ID); err != relay.ErrExpired {
		t.Fatal(err)
	}
	second := offer("pending")
	c.revoke(t)
	if _, err := c.device.TakeRelay(ctx, second.ID); err != relay.ErrExpired {
		t.Fatal("revoked receiver retained offer", err)
	}
	if err := c.host.SendRelay(ctx, device, relay.Text, []byte("removed")); err != relay.ErrUnavailable {
		t.Fatal(err)
	}
	check(t, c.device.Rejoin(ctx, c.host.Addr(), "Phone", c.window(t)))
	wait(t, "replacement connection", func() bool { return deviceOnline(c.host, c.device) })
	select {
	case <-changed.Retired:
	default:
		t.Fatal("queued event still active after rejoin")
	}
	if c.device.ID() == device {
		t.Fatal("rejoin did not replace identity")
	}
	third := offer("new identity")
	if _, _, err := c.device.Relay(old); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
	if _, err := c.device.TakeRelay(old, third.ID); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
	if err := c.device.DismissRelay(old, third.ID); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
	if err := c.device.SendRelay(old, host, relay.Text, []byte("old request")); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
	aborted, stop := context.WithCancel(ctx)
	stop()
	if _, err := c.device.TakeRelay(aborted, third.ID); err != context.Canceled {
		t.Fatal(err)
	}
	p, err := c.device.TakeRelay(ctx, third.ID)
	check(t, err)
	if string(p.Data) != "new identity" || p.Peer != host {
		t.Fatal("wrong payload")
	}
	if len(history(t, c.device)) != 0 || len(history(t, c.host)) != 0 || len(archived(t, c.device)) != 0 {
		t.Fatal("clipboard in history")
	}
	_, pending, err := other.device.Relay(ctx)
	check(t, err)
	if len(pending) != 0 {
		t.Fatal("crossed identities")
	}

	_ = offer("not persisted")
	check(t, c.device.Stop())
	if _, _, err = c.device.Relay(ctx); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
	reopened := start(t, c.deviceCfg)
	_, pending, err = reopened.Relay(ctx)
	check(t, err)
	if len(pending) != 0 {
		t.Fatal("clipboard persisted")
	}
}

func TestRelayNotAvailableBeforePairing(t *testing.T) {
	n := start(t, config(t))
	if _, _, err := n.Relay(t.Context()); !errors.Is(err, home.ErrState) {
		t.Fatal(err)
	}
	if err := n.SendRelay(t.Context(), node.ID{1}, relay.Text, []byte("offline")); !errors.Is(err, home.ErrState) {
		t.Fatal(err)
	}
}
