package link

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

func TestHumanDeadlineAndResponse(t *testing.T) {
	a, b := peers(t)
	for _, n := range []*node{a, b} {
		n.cfg.Timeouts.Progress = 120 * time.Millisecond
		n.cfg.Timeouts.Human = time.Second
	}
	b.listen(t)
	done := a.dial(t, b, wire.Pair)
	x, y := await(t, a.entered), await(t, b.entered)
	if err := x.Send(&pb.Packet{Body: &pb.Packet_PairNonce{PairNonce: make([]byte, 32)}}); err != nil {
		t.Fatal(err)
	}
	await(t, y.events)
	time.Sleep(180 * time.Millisecond)
	if err := y.Send(&pb.Packet{Body: &pb.Packet_PairMatched{PairMatched: &pb.PairMatched{}}}); err != nil {
		t.Fatal(err)
	}
	await(t, x.events)
	if err := x.Send(&pb.Packet{Body: &pb.Packet_PairConfirm{PairConfirm: "test"}}); err != nil {
		t.Fatal(err)
	}
	await(t, y.events)
	err := await(t, done)
	if !errors.Is(err, wire.Timeout) && !errors.Is(err, wire.RemoteError{Code: wire.Timeout}) {
		t.Fatal(err)
	}
}

func TestServerStopsWaitingBeforePairReply(t *testing.T) {
	for _, purpose := range []wire.Purpose{wire.Pair, wire.Result} {
		x := exchange{connection: &connection{slot: slot{purpose: purpose}, started: time.Now()}, wait: make(map[int]time.Time)}
		x.limits.defaults()
		x.pairWait(purpose == wire.Pair)
		request := &pb.Packet{Body: &pb.Packet_PairQuery{PairQuery: make([]byte, 32)}}
		if purpose == wire.Pair {
			request = &pb.Packet{Body: &pb.Packet_PairConfirm{PairConfirm: "test"}}
		}
		if err := x.receive(request, proto.Size(request)); err != nil || !x.deadline().IsZero() {
			t.Fatalf("%s: wait after last request: %v, %v", purpose, x.deadline(), err)
		}
		result := &pb.PairResult{Status: pb.PairStatus_PAIR_COMMITTED.Enum(), GroupId: group[:]}
		for _, p := range []*pb.Packet{
			{Body: &pb.Packet_PairResult{PairResult: result}},
			{Body: &pb.Packet_Devices{Devices: &pb.DevicePage{More: proto.Bool(true)}}},
			{Body: &pb.Packet_Devices{Devices: &pb.DevicePage{More: proto.Bool(false)}}},
		} {
			x.sent(p)
			if !x.deadline().IsZero() {
				t.Fatalf("%s: reply armed response timeout: %v", purpose, x.deadline())
			}
		}
	}
}

func TestFileWaitPausesForDeviceCheck(t *testing.T) {
	a, b := peers(t)
	b.cfg.Timeouts.Progress = 220 * time.Millisecond
	b.listen(t)
	e := rawClient(t, a, b, wire.File)
	e.authorize()
	s := await(t, b.entered)
	if err := s.Send(&pb.Packet{Body: &pb.Packet_FileRequest{FileRequest: &pb.FileRequest{RecordId: make([]byte, 32)}}}); err != nil {
		t.Fatal(err)
	}
	e.read()
	time.Sleep(110 * time.Millisecond)
	s.CheckDevices()
	if e.read().GetSignal() != pb.Signal_SIGNAL_CHECK_DEVICES {
		t.Fatal("no check")
	}
	time.Sleep(140 * time.Millisecond)
	e.align()
	e.write(signal(pb.Signal_SIGNAL_UNAVAILABLE))
	for range 2 {
		await(t, s.events)
	}
	if await(t, s.events).Packet.GetSignal() != pb.Signal_SIGNAL_UNAVAILABLE {
		t.Fatal("lost reply")
	}
}

func TestDirectConfirmations(t *testing.T) {
	a, b := peers(t)
	r := remove(t, b.cfg.Key, key(t))
	if err := b.ApplyDevices(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	id := sha256.Sum256(r.Header)
	b.listen(t)
	e := rawClient(t, a, b, wire.Sync)
	e.authorize()
	e.read() // local report
	s := await(t, b.entered)
	page := func(more bool, ids ...[]byte) {
		e.write(&pb.Packet{Body: &pb.Packet_Ids{Ids: &pb.IdPage{Purpose: pb.IdPurpose_IDS_REMOVALS_APPLIED.Enum(), More: proto.Bool(more), RecordIds: ids}}})
		e.write(signal(pb.Signal_SIGNAL_END))
		if await(t, s.events).Packet.GetSignal() != pb.Signal_SIGNAL_END {
			t.Fatal("internal report escaped")
		}
	}
	page(true, id[:])
	if len(b.Confirmations(a.id)) != 0 {
		t.Fatal("partial page applied")
	}
	var unknown ID
	for i := range unknown {
		unknown[i] = 0xff
	}
	page(false, unknown[:])
	addition := sortedIDs(a.snapshot().rows)[0]
	page(false, addition[:])
	page(false)
	if ids := b.Confirmations(a.id); len(ids) != 1 || ids[0] != id || len(b.Members().Removed) != 1 || len(a.Confirmations(b.id)) != 0 {
		t.Fatal("invalid confirmation scope")
	}
}

func TestResponseTimerIgnoresPush(t *testing.T) {
	a, b := peers(t)
	b.listen(t)
	e := rawClient(t, a, b, wire.Sync)
	e.authorize()
	await(t, b.entered).Expect(150 * time.Millisecond)
	for range 3 {
		time.Sleep(25 * time.Millisecond)
		e.write(signal(pb.Signal_SIGNAL_END))
	}
	e.wantError(wire.Timeout)
}

func TestReconnectReportsAll(t *testing.T) {
	a, b := peers(t)
	if err := b.ApplyDevices(t.Context(), remove(t, b.cfg.Key, key(t))); err != nil {
		t.Fatal(err)
	}
	b.listen(t)
	for range 2 {
		e := rawClient(t, a, b, wire.Sync)
		e.authorize()
		p := e.read().GetIds()
		if p.GetPurpose() != pb.IdPurpose_IDS_REMOVALS_APPLIED || p.GetMore() || len(p.RecordIds) != 1 {
			t.Fatal(p)
		}
		// The link sends its report independently of the sync handler.
		// Closing first can cancel the handler before it announces entry.
		handler := await(t, b.entered)
		e.conn.Close()
		await(t, handler.done)
	}
}

func TestPairRoleRevoked(t *testing.T) {
	a, b := peers(t)
	b.listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Dial(ctx, wire.Pair, b.address, nil) }()
	s := await(t, b.entered)
	if err := b.ApplyDevices(t.Context(), remove(t, a.cfg.Key, b.cfg.Key)); err != nil {
		t.Fatal(err)
	}
	await(t, s.done)
	await(t, done)
}
