package syncer

import (
	"bytes"
	"image"
	"image/png"
	"path/filepath"
	"testing"

	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/relay"
	"github.com/kitehop-app/kitehop/internal/store"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

// Real stores and TCP sync sessions. A nil Hub represents an unextended peer.
func relayNodes(t *testing.T, hubs ...*relay.Hub) []*node {
	t.Helper()
	nodes := make([]*node, len(hubs))
	var adds []*pb.Record
	for i, h := range hubs {
		n := &node{key: newKey(t), errs: make(chan error, 1)}
		nodes[i] = n
		db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "data"), make(keys))
		check(t, err)
		n.Syncer, err = New(t.Context(), link.Config{Key: n.key, Store: db, GroupID: group, RootID: nodes[0].key.ID(), Relay: h})
		check(t, err)
		t.Cleanup(func() {
			if h != nil {
				h.Close()
			}
			n.Close()
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		})
		adds = append(adds, add(t, nodes[0].key, n.key))
	}
	for _, n := range nodes {
		check(t, n.Links.ApplyDevices(t.Context(), adds...))
	}
	return nodes
}

func TestRelaySingleConnectionBothDirections(t *testing.T) {
	a, b, c := relay.New(), relay.New(), relay.New()
	ns := relayNodes(t, a, b, c)
	aid, bid, cid := ns[0].key.ID(), ns[1].key.ID(), ns[2].key.ID()
	// Neither B nor C can dial A. B and C have no direct connection.
	disconnect := connect(t, ns[0], ns[1])
	connect(t, ns[0], ns[2])
	wait(t, func() bool { return len(a.Peers()) == 2 && len(b.Peers()) == 1 && len(c.Peers()) == 1 }, ns...)
	if err := b.Send(t.Context(), cid, relay.Text, []byte("via A?")); err != relay.ErrUnavailable {
		t.Fatal("common device should not grant a route", err)
	}
	text := bytes.Repeat([]byte("a"), relay.MaxText)
	var img bytes.Buffer
	check(t, png.Encode(&img, image.NewGray(image.Rect(0, 0, 16, 16))))
	done := launch(func() error { return b.Send(t.Context(), aid, relay.PNG, img.Bytes()) })
	check(t, a.Send(t.Context(), bid, relay.Text, text))
	check(t, <-done)
	take := func(h *relay.Hub, peer ID, kind relay.Kind, want []byte) {
		t.Helper()
		items := h.Pending()
		if len(items) != 1 || items[0].Peer != peer || items[0].Kind != kind || items[0].Size != len(want) {
			t.Fatalf("wrong offer %+v", items)
		}
		p, err := h.Take(items[0].ID)
		check(t, err)
		if !bytes.Equal(p.Data, want) {
			t.Fatal("payload mismatch")
		}
		if _, err = h.Take(items[0].ID); err != relay.ErrExpired {
			t.Fatal("offer reused", err)
		}
	}
	take(a, bid, relay.PNG, img.Bytes())
	take(b, aid, relay.Text, text)
	for _, n := range ns {
		inv, err := n.db.Inventory(t.Context())
		check(t, err)
		if len(inv.Summaries()) != 0 {
			t.Fatal("clipboard appeared in sync log")
		}
	}
	check(t, b.Send(t.Context(), aid, relay.Text, []byte("discard on disconnect")))
	id := a.Pending()[0].ID
	disconnect()
	if _, err := a.Take(id); err != relay.ErrExpired {
		t.Fatal("offer survived disconnect", err)
	}
	if err := a.Send(t.Context(), bid, relay.Text, []byte("offline")); err != relay.ErrUnavailable {
		t.Fatal(err)
	}
	connect(t, ns[1], ns[0])
	wait(t, func() bool { return len(a.Peers()) == 2 && len(b.Peers()) == 1 }, ns...)
	marker := ns[1].send(t, "ordinary chat")
	wait(t, func() bool { return ns[2].has(t, marker, store.Present) }, ns...)
	for i, n := range ns {
		history, err := n.History(t.Context(), nil, 5)
		check(t, err)
		if len(history) != 1 || history[0].ID != marker || len([]*relay.Hub{a, b, c}[i].Pending()) != 0 {
			t.Fatal("clipboard replayed, forwarded or stored as chat")
		}
	}
	check(t, b.Send(t.Context(), aid, relay.Text, []byte("discard on removal")))
	id = a.Pending()[0].ID
	_, err := ns[0].Links.RemoveDevice(t.Context(), bid)
	check(t, err)
	if _, err := a.Take(id); err != relay.ErrExpired {
		t.Fatal("offer survived revocation", err)
	}
	if err := a.Send(t.Context(), bid, relay.Text, []byte("revoked")); err != relay.ErrUnavailable {
		t.Fatal(err)
	}
}

func TestRelayLegacySyncNoFallback(t *testing.T) {
	for _, i := range []int{0, 1} {
		h := relay.New()
		ns := relayNodes(t, h, nil)
		connect(t, ns[i], ns[1-i])
		before := ns[0].send(t, "before")
		wait(t, func() bool { return ns[1].has(t, before, store.Present) }, ns...)
		if len(h.Peers()) != 0 {
			t.Fatal("legacy peer visible to relay")
		}
		if err := h.Send(t.Context(), ns[1].key.ID(), relay.Text, []byte("private")); err != relay.ErrUnavailable {
			t.Fatal(err)
		}
		after := ns[1].send(t, "after")
		wait(t, func() bool { return ns[0].has(t, after, store.Present) }, ns...)
		for _, n := range ns {
			rows, err := n.History(t.Context(), nil, 5)
			check(t, err)
			if len(rows) != 2 {
				t.Fatal("relay fell back to chat")
			}
		}
	}
}
