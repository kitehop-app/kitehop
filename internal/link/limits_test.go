package link

import (
	"crypto/sha256"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/discovery"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

func TestBadDevicePageRejectedBeforeNextPage(t *testing.T) {
	a, b := peers(t)
	b.listen(t)
	foreign, err := a.cfg.Key.NewDeviceAdd([16]byte{9}, 1, a.cfg.Key.SPKI(), "other")
	if err != nil {
		t.Fatal(err)
	}
	bad := add(t, a.cfg.Key, key(t))
	bad.Payload[0] ^= 1
	for _, tc := range []struct {
		live bool
		r    *pb.Record
	}{{false, foreign.Proto()}, {true, bad}} {
		e := rawClient(t, a, b, wire.Sync)
		if tc.live {
			e.authorize()
		} else {
			e.groupProof()
			e.write(signal(pb.Signal_SIGNAL_MEMBER_OK))
			e.read()
		}
		e.write(&pb.Packet{Body: &pb.Packet_Devices{Devices: &pb.DevicePage{Records: []*pb.Record{tc.r}, More: proto.Bool(true)}}})
		e.wantError(wire.Record)
	}
	if rows, err := b.cfg.Store.Devices(t.Context()); err != nil || len(rows) != 2 {
		t.Fatal(len(rows), err)
	}
}

func TestPairDeviceGroupFromResult(t *testing.T) {
	for _, p := range []wire.Purpose{wire.Pair, wire.Result} {
		x := exchange{connection: &connection{slot: slot{purpose: p}, client: true}, wait: make(map[int]time.Time)}
		result := &pb.PairResult{Status: pb.PairStatus_PAIR_COMMITTED.Enum(), GroupId: make([]byte, 16)}
		if err := x.receive(&pb.Packet{Body: &pb.Packet_PairResult{PairResult: result}}, 1); err != nil {
			t.Fatal(err)
		}
		k := key(t)
		page := &pb.DevicePage{Records: []*pb.Record{add(t, k, k)}, More: proto.Bool(true)}
		if err := x.receive(&pb.Packet{Body: &pb.Packet_Devices{Devices: page}}, 1); err != wire.Record || len(x.events) != 1 {
			t.Fatal(p, err, len(x.events))
		}
	}
}

func TestDeviceBatchAndSnapshotLimits(t *testing.T) {
	a, _ := peers(t)
	r := add(t, a.cfg.Key, key(t))
	for _, batch := range []deviceBatch{{items: make([]pendingDevice, wire.MaxDeviceRecords)}, {bytes: wire.MaxDeviceBytes - proto.Size(r) + 1}} {
		if err := batch.add(a.Manager, full, []*pb.Record{r}); err != wire.Limit {
			t.Fatal(err)
		}
	}
	// Several individually small batches cannot grow the published table
	// beyond what a single full alignment can carry.
	before := a.snapshot()
	before.bytes = wire.MaxDeviceBytes
	if err := a.ApplyDevices(t.Context(), r); err != wire.Limit || a.snapshot() != before {
		t.Fatal(err)
	}
	if rows, err := a.cfg.Store.Devices(t.Context()); err != nil || len(rows) != 2 {
		t.Fatal(len(rows), err)
	}
}

func TestConfirmationLimitsAreAtomic(t *testing.T) {
	a, b := peers(t)
	x := exchange{connection: &connection{manager: a.Manager, slot: slot{b.id, wire.Sync}}}
	page := &pb.IdPage{}
	for range 2 {
		r := remove(t, a.cfg.Key, key(t))
		if err := a.ApplyDevices(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		id := sha256.Sum256(r.Header)
		page.RecordIds = append(page.RecordIds, id[:])
	}
	a.confirmationCount = wire.MaxConfirmations - 1
	if err := x.confirm(page); err != wire.Limit || len(a.Confirmations(b.id)) != 0 {
		t.Fatal("partial confirmation", err)
	}
	page.RecordIds = page.RecordIds[:1]
	for range 2 {
		if err := x.confirm(page); err != nil || a.confirmationCount != wire.MaxConfirmations {
			t.Fatal("duplicate consumed capacity", err)
		}
	}
	if _, err := a.RemoveDevice(t.Context(), b.id); err != nil || a.confirmationCount != wire.MaxConfirmations-1 || len(a.Confirmations(b.id)) != 0 {
		t.Fatal("removed peer retained capacity", err)
	}
	if err := x.confirm(page); err != wire.Membership {
		t.Fatal("removed peer reoccupied capacity", err)
	}
}

func TestPendingInboundLimit(t *testing.T) {
	a, b := peers(t)
	b.listen(t)
	established := rawClient(t, a, b, wire.Sync)
	established.groupProof()
	if established.read().GetSignal() != pb.Signal_SIGNAL_MEMBER_OK || len(b.pending) != 0 || cap(b.pending) != 32 {
		t.Fatal("known member still pending or wrong capacity")
	}
	established.write(signal(pb.Signal_SIGNAL_MEMBER_OK))
	established.align()
	await(t, b.entered)
	// A completed TLS handshake is not admission. Fill the remaining slots
	// with silent TCP clients before they send a ClientHello.
	pending := rawClient(t, a, b, wire.File)
	pending.read()
	dial := func() net.Conn {
		c, err := net.DialTimeout("tcp", b.address, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	var silent []net.Conn
	for range wire.MaxPending - 1 {
		silent = append(silent, dial())
	}
	eventually(t, func() bool { return len(b.pending) == wire.MaxPending })
	extra := dial()
	extra.SetReadDeadline(time.Now().Add(time.Second))
	if n, err := extra.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("excess connection: %d bytes, %v", n, err)
	}
	for _, c := range silent {
		c.Close()
	}
	pending.conn.NetConn().Close()
	eventually(t, func() bool { return len(b.pending) == 0 })
	if !b.connected(a.id) {
		t.Fatal("lost admitted peer")
	}
}

func TestRegisteredLimit(t *testing.T) {
	a := newNode(t, key(t), nil)
	for i := range wire.MaxConnections + 1 {
		c := &connection{manager: a.Manager, slot: slot{purpose: wire.Result}}
		err := c.register()
		if i < wire.MaxConnections && err != nil || i == wire.MaxConnections && err != wire.Limit {
			t.Fatal(i, err)
		}
	}
	if len(a.open) != wire.MaxConnections {
		t.Fatal(len(a.open))
	}
}

func TestCandidateLimitAndRecovery(t *testing.T) {
	services := make(candidates)
	e := discovery.Event{Kind: discovery.Found, Instance: "one"}
	for i := range 17 {
		a := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(i+1))
		e.Addresses = append(e.Addresses, a, a)
	}
	services.update(e)
	if got := services[service{"one", ""}]; len(got) != 16 || got[15] != "127.0.0.1:16" {
		t.Fatal(got)
	}
	services[service{}] = make([]string, wire.MaxCandidates-16)
	e.Instance = "two"
	services.update(e)
	if len(services) != 2 {
		t.Fatal("candidate budget exceeded")
	}
	services.update(discovery.Event{Kind: discovery.Lost, Instance: "one"})
	services.update(e)
	if len(services[service{"two", ""}]) != 16 {
		t.Fatal("candidate slots not reclaimed")
	}
}
