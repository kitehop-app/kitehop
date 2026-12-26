package link

import (
	"context"
	"encoding/binary"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestAlignmentWithBlockedHandler(t *testing.T) {
	for _, overflow := range []bool{false, true} {
		a, b := peers(t)
		ready := make(chan *Session, 1)
		resume := make(chan struct{})
		got := make(chan Event, maxPausedEvents)
		b.cfg.Handlers.Sync = func(ctx context.Context, s *Session) error {
			ready <- s
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-resume:
			}
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case e := <-s.Events:
					got <- e
				}
			}
		}
		b.listen(t)
		e := rawClient(t, a, b, wire.Sync)
		e.authorize()
		s := await(t, ready)
		s.CheckDevices()
		if e.read().GetSignal() != pb.Signal_SIGNAL_CHECK_DEVICES {
			t.Fatal("missing probe")
		}
		n := wire.MaxQueuedEvents + 1
		if overflow {
			n = maxPausedEvents
		}
		for range n {
			e.write(signal(pb.Signal_SIGNAL_END))
		}
		if overflow {
			e.wantError(wire.Limit)
			continue
		}
		e.align() // neither the device pages nor the OK can wait for resume
		close(resume)
		if await(t, got).Kind != AlignStart {
			t.Fatal("missing alignment start")
		}
		for range n {
			if await(t, got).Packet.GetSignal() != pb.Signal_SIGNAL_END {
				t.Fatal("in-flight packet lost or reordered")
			}
		}
		if await(t, got).Kind != AlignEnd {
			t.Fatal("missing alignment end")
		}
	}
}

func TestClientBeforeAndAfterPeerPages(t *testing.T) {
	a, b := peers(t)
	c := &connection{manager: a.Manager, ctx: t.Context(), client: true, slot: slot{b.id, wire.Sync}}
	x := exchange{connection: c}
	x.begin(true)
	probe, business := signal(pb.Signal_SIGNAL_CHECK_DEVICES), signal(pb.Signal_SIGNAL_END)
	for _, p := range []*pb.Packet{probe, business} {
		if err := x.receive(p); err != nil {
			t.Fatal("while sending local pages:", err)
		}
	}
	x.control = nil // last local page handed to the writer
	for _, p := range devicePages(b.snapshot().rows) {
		if err := x.receive(p); err != nil {
			t.Fatal(err)
		}
	}
	if len(x.control) != 1 || x.control[0].GetSignal() != pb.Signal_SIGNAL_DEVICES_OK {
		t.Fatal("expected a queued acknowledgment")
	}
	for _, p := range []*pb.Packet{probe, business, signal(pb.Signal_SIGNAL_DEVICES_OK)} {
		if err := x.receive(p); err != wire.Protocol {
			t.Fatalf("before sending OK: %v: %v", p, err)
		}
	}
}

func TestFragmentProgressPerList(t *testing.T) {
	for _, tc := range []struct {
		purpose wire.Purpose
		packet  *pb.Packet
		key     int
	}{
		{wire.Sync, &pb.Packet{Body: &pb.Packet_Devices{Devices: &pb.DevicePage{More: proto.Bool(false)}}}, devicePage},
		{wire.Result, &pb.Packet{Body: &pb.Packet_Devices{Devices: &pb.DevicePage{More: proto.Bool(false)}}}, devicePage},
		{wire.Sync, &pb.Packet{Body: &pb.Packet_Logs{Logs: &pb.LogPage{More: proto.Bool(false)}}}, logPage},
		{wire.Sync, &pb.Packet{Body: &pb.Packet_Ids{Ids: &pb.IdPage{Purpose: pb.IdPurpose_IDS_FILES.Enum(), More: proto.Bool(false)}}}, int(pb.IdPurpose_IDS_FILES)},
		{wire.Sync, &pb.Packet{Body: &pb.Packet_InventoryHash{InventoryHash: make([]byte, 32)}}, 0},
	} {
		synctest.Test(t, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			c := &connection{ctx: t.Context(), slot: slot{purpose: tc.purpose}, client: true, stream: wire.New(a, tc.purpose, 0)}
			in := make(chan input)
			go c.readLoop(in)
			start := time.Now()
			x := exchange{connection: c, limits: Timeouts{Progress: wire.ProgressTimeout}, wait: make(map[int]time.Time)}
			for _, k := range []int{response, logPage, devicePage, 1, 2, 3, 4} {
				x.wait[k] = start
			}
			if tc.purpose == wire.Result {
				x.expectDevices = true
			} else if tc.key == devicePage {
				x.stage, x.checkDue = pages, start // an unrelated packet already finished
			}
			// A large unknown field forces three frames without changing the page.
			data, err := proto.Marshal(tc.packet)
			if err != nil {
				t.Fatal(err)
			}
			data = protowire.AppendBytes(protowire.AppendTag(data, 99, protowire.BytesType), make([]byte, 2*wire.MaxFragment))
			for len(data) > 0 {
				time.Sleep(wire.ProgressTimeout / 2)
				n := min(len(data), wire.MaxFragment)
				h := uint32(n)
				if n < len(data) {
					h |= 1 << 31
				}
				if _, err := b.Write(append(binary.BigEndian.AppendUint32(nil, h), data[:n]...)); err != nil {
					t.Fatal(err)
				}
				data = data[n:]
				v := <-in
				if v.err != nil || v.key != tc.key {
					t.Fatalf("fragment of %v: %+v", tc.packet, v)
				}
				x.fragment(v.key)
				until := time.Now().Add(wire.ProgressTimeout)
				if x.stage == pages && x.checkDue != until {
					t.Fatal("device check did not advance")
				}
				for k, deadline := range x.wait {
					want := start
					if x.stage == running && (k == tc.key || x.expectDevices && k == response) {
						want = until
					}
					if deadline != want {
						t.Fatalf("fragment %d: timer %d: got %v, want %v", tc.key, k, deadline, want)
					}
				}
			}
			if v := <-in; v.err != nil || !proto.Equal(v.packet, tc.packet) {
				t.Fatal(v)
			}
		})
	}
}
