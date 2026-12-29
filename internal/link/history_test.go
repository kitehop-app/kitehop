package link

import (
	"context"
	"crypto/tls"
	"net"
	"slices"
	"testing"

	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/relay"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

func TestHistoryFollowsSurvivingPaths(t *testing.T) {
	root, b, c, d := key(t), key(t), key(t), key(t)
	future := func(a, b *record.Key) *record.Record {
		r, err := a.NewFutureDevice(group, 3, b.SPKI(), "restricted")
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	first, second := future(root, c), future(b, c)
	n := newNode(t, root, root, add(t, root, root), add(t, root, b), first.Proto(), second.Proto(), add(t, c, d), future(c, root).Proto(), future(c, b).Proto())
	if n.HistoryFilter(root.ID()) != nil || n.HistoryFilter(b.ID()) != nil {
		t.Fatal("redundant grant narrowed an existing full path")
	}
	allowed := func(k *record.Key, grants ...*record.Record) bool {
		h := &pb.Header{Kind: pb.Kind_KIND_ITEM.Enum()}
		for _, g := range grants {
			id := g.ID()
			h.Admissions = append(h.Admissions, id[:])
		}
		raw, err := proto.Marshal(h)
		if err != nil {
			t.Fatal(err)
		}
		filter := n.HistoryFilter(k.ID())
		return filter == nil || filter(raw)
	}
	for _, k := range []*record.Key{c, d} {
		if allowed(k) || !allowed(k, first) || !allowed(k, second) {
			t.Fatal("lost or widened a historical grant")
		}
	}
	if err := n.ApplyDevices(t.Context(), remove(t, root, b)); err != nil {
		t.Fatal(err)
	}
	for _, id := range n.Admissions() {
		if ID(id) == second.ID() {
			t.Fatal("still includes a revoked path")
		}
	}
	if allowed(c, second) || allowed(d, second) || !allowed(d, first) {
		t.Fatal("revoked path still granted access")
	}
	if err := n.ApplyDevices(t.Context(), remove(t, root, c, d.ID())); err != nil {
		t.Fatal(err)
	}
	kept := false
	for _, id := range n.Admissions() {
		if ID(id) == first.ID() {
			kept = true
		}
	}
	if !kept {
		t.Fatal("removed a necessary path to a kept child")
	}
	if !n.Members().Current[d.ID()] || allowed(d) || !allowed(d, first) {
		t.Fatal("keeping a child widened or erased its history")
	}
}

func TestHistoryRequiresAllPurposes(t *testing.T) {
	n := newNode(t, key(t), nil)
	v2 := []wire.Purpose{wire.SyncDeparture, wire.SyncChats, wire.FileHistory, wire.PairHistory, wire.ResultHistory}
	complete := func(want bool) {
		t.Helper()
		for _, v := range v2 {
			for _, p := range []wire.Purpose{"", v.Base()} {
				if slices.Contains(n.protocols(p), string(v)) != want {
					t.Fatalf("unexpected negotiation for %v: %v", p, n.protocols(p))
				}
			}
		}
	}
	complete(false)
	n.cfg.Chats = func(context.Context, ID, ID, string, bool, <-chan *pb.ChatControl, func(*pb.ChatControl) error) {}
	complete(false)
	n.cfg.Clipboard = &relay.Exchange{}
	complete(false)
	n.cfg.Relay = relay.New()
	defer n.cfg.Relay.Close()
	complete(true)
	peer := newNode(t, key(t), nil)
	for _, want := range []wire.Purpose{wire.SyncChats, wire.SyncDeparture} {
		clientCfg := peer.tlsConfig(wire.Sync)
		clientCfg.NextProtos = []string{string(wire.SyncChats)}
		if want == wire.SyncDeparture {
			clientCfg.NextProtos = append(clientCfg.NextProtos, string(want))
		}
		x, y := net.Pipe()
		client, server := tls.Client(x, clientCfg), tls.Server(y, n.tlsConfig(""))
		done := make(chan error, 1)
		go func() { done <- server.HandshakeContext(t.Context()) }()
		err := client.HandshakeContext(t.Context())
		x.Close()
		serverErr := <-done
		y.Close()
		if err != nil || serverErr != nil || client.ConnectionState().NegotiatedProtocol != string(want) {
			t.Fatalf("TLS negotiation for %v: %v %v %s", want, err, serverErr, client.ConnectionState().NegotiatedProtocol)
		}
	}
}

func TestRemovedLeafDoesNotGrowNewHeaders(t *testing.T) {
	a, c := key(t), key(t)
	f, err := a.NewFutureDevice(group, 1, c.SPKI(), "C")
	if err != nil {
		t.Fatal(err)
	}
	n := newNode(t, a, a, add(t, a, a), f.Proto(), remove(t, a, c))
	if len(n.Admissions()) != 0 {
		t.Fatal("retained dead grant")
	}
}
