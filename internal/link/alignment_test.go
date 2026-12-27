package link

import (
	"bufio"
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

type bufferedPeer struct {
	net.Conn
	writer *bufio.Writer
}

func (p bufferedPeer) Write(b []byte) (int, error) { return p.writer.Write(b) }

func TestAlignmentWithBlockedHandler(t *testing.T) {
	for _, overflow := range []bool{false, true} {
		a, b := peers(t)
		ready := make(chan *Session, 1)
		resume := make(chan struct{})
		got := make(chan Event, wire.MaxPausedPackets+2)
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
		n := wire.MaxPausedPackets
		if overflow {
			n++
		}
		// Keep all n frames, but avoid two TLS writes per tiny packet
		// while the server waits for the first device page.
		buf := bufio.NewWriter(e.conn)
		burst := *e
		burst.stream = wire.New(bufferedPeer{e.conn, buf}, wire.Sync, 3*time.Second)
		for range n {
			burst.write(signal(pb.Signal_SIGNAL_END))
		}
		if err := buf.Flush(); err != nil {
			t.Fatal(err)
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
		if err := x.receive(p, proto.Size(p)); err != nil {
			t.Fatal("while sending local pages:", err)
		}
	}
	x.control = nil // last local page handed to the writer
	for _, p := range devicePages(b.snapshot().rows) {
		if err := x.receive(p, proto.Size(p)); err != nil {
			t.Fatal(err)
		}
	}
	if len(x.control) != 1 || x.control[0].GetSignal() != pb.Signal_SIGNAL_DEVICES_OK {
		t.Fatal("expected a queued acknowledgment")
	}
	for _, p := range []*pb.Packet{probe, business, signal(pb.Signal_SIGNAL_DEVICES_OK)} {
		if err := x.receive(p, proto.Size(p)); err != wire.Protocol {
			t.Fatalf("before sending OK: %v: %v", p, err)
		}
	}
}

func TestMultiFramePausesWaits(t *testing.T) {
	for _, stage := range []phase{running, pages} {
		synctest.Test(t, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			c := &connection{ctx: t.Context(), slot: slot{purpose: wire.Sync}, client: true, stream: wire.New(a, wire.Sync, 0)}
			in := make(chan input)
			go c.readLoop(in)
			start := time.Now()
			due := start.Add(wire.ProgressTimeout)
			x := exchange{connection: c, stage: stage, checkDue: due, startedPause: start, wait: make(map[int]time.Time)}
			for _, k := range []int{response, logPage, devicePage, fileResponse, 1, 2, 3, 4} {
				x.wait[k] = due
			}
			// The packet type isn't visible until the final frame.
			data := protowire.AppendBytes(protowire.AppendTag(nil, 99, protowire.BytesType), make([]byte, 2*wire.MaxFragment))
			data, err := proto.MarshalOptions{}.MarshalAppend(data, signal(pb.Signal_SIGNAL_END))
			if err != nil {
				t.Fatal(err)
			}
			size := len(data)
			time.Sleep(20 * time.Second)
			for i := 0; len(data) > 0; i++ {
				n := min(len(data), wire.MaxFragment)
				h := uint32(n)
				if n < len(data) {
					h |= 1 << 31
				}
				if _, err := b.Write(binary.BigEndian.AppendUint32(nil, h)); err != nil {
					t.Fatal(err)
				}
				if i == 0 {
					if v := <-in; v != (input{}) {
						t.Fatal(v)
					}
					x.assembling = time.Now()
				}
				time.Sleep(20 * time.Second)
				if !x.deadline().IsZero() {
					t.Fatal("running response timer during assembly")
				}
				if _, err := b.Write(data[:n]); err != nil {
					t.Fatal(err)
				}
				data = data[n:]
			}
			v := <-in
			if v.err != nil || v.size != size || v.packet.GetSignal() != pb.Signal_SIGNAL_END {
				t.Fatal(v)
			}
			if err := x.receive(v.packet, v.size); err != nil {
				t.Fatal(err)
			}
			if left := time.Until(x.deadline()); left != 10*time.Second {
				t.Fatalf("remaining wait: %v", left)
			}
			if stage == running {
				due = due.Add(time.Minute)
			}
			for k, deadline := range x.wait {
				if deadline != due {
					t.Fatalf("timer %d: got %v, want %v", k, deadline, due)
				}
			}
		})
	}
}

func TestPausedConfirmationsShareLimits(t *testing.T) {
	a, b := peers(t)
	report := &pb.Packet{Body: &pb.Packet_Ids{Ids: &pb.IdPage{Purpose: pb.IdPurpose_IDS_REMOVALS_APPLIED.Enum(), More: proto.Bool(false)}}}
	business := signal(pb.Signal_SIGNAL_END)
	for _, byBytes := range []bool{false, true} {
		x := exchange{connection: &connection{manager: a.Manager, slot: slot{b.id, wire.Sync}}, wait: make(map[int]time.Time), reported: make(map[ID]bool)}
		x.begin(true)
		n, size := wire.MaxPausedPackets, proto.Size(report)
		if byBytes {
			n, size = 2, wire.MaxPacket
		}
		for range n {
			if err := x.receive(report, size); err != nil {
				t.Fatal(err)
			}
		}
		for _, p := range []*pb.Packet{business, report} {
			if err := x.receive(p, proto.Size(p)); err != wire.Limit {
				t.Fatalf("bytes=%v: %v after reports: %v", byBytes, p, err)
			}
		}
		if len(x.events) != 1 || x.events[0].Kind != AlignStart {
			t.Fatal("confirmation reached handler")
		}
		x.finish()
		x.begin(true)
		if err := x.receive(business, proto.Size(business)); err != nil {
			t.Fatal("confirmation budget leaked into next alignment:", err)
		}
	}
}

func TestPausedBytesExcludeAlignmentMarkers(t *testing.T) {
	x := exchange{connection: &connection{slot: slot{purpose: wire.File}}}
	p := &pb.Packet{Body: &pb.Packet_FileBlock{FileBlock: []byte{1}}}
	for range 2 {
		x.begin(false)
		if err := x.receive(p, wire.MaxPacket); err != nil {
			t.Fatal(err)
		}
		x.finish()
	}
	x.begin(false)
	if len(x.events) != 7 || x.pausedPackets != 2 || x.pausedBytes != 32<<20 || x.receive(p, 1) != wire.Limit {
		t.Fatal("wrong paused queue budget")
	}
}
