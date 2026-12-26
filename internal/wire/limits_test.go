package wire

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"

	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

func TestFrameDeadline(t *testing.T) {
	for _, idle := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			done := make(chan error, 1)
			go func() {
				_, err := New(a, Sync, 0).Read(idle)
				done <- err
			}()
			synctest.Wait()
			if idle {
				time.Sleep(2 * ProgressTimeout)
			}
			start := time.Now()
			for _, part := range [][]byte{{0}, {0, 0, 2}, {16}} {
				if _, err := b.Write(part); err != nil {
					t.Fatal(err)
				}
				time.Sleep(ProgressTimeout / 4)
			}
			if err := <-done; err != Timeout || time.Since(start) != ProgressTimeout {
				t.Fatalf("idle %v: %v after %v", idle, err, time.Since(start))
			}
		})
	}
}

func TestContinuationGetsNewDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		done := make(chan error, 1)
		go func() {
			_, err := New(a, File, 0).Read(false)
			done <- err
		}()
		synctest.Wait()
		time.Sleep(ProgressTimeout / 2)
		if _, err := b.Write(append(binary.BigEndian.AppendUint32(nil, more|MaxFragment), make([]byte, MaxFragment)...)); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		if err := <-done; err != Timeout || time.Since(start) != ProgressTimeout {
			t.Fatalf("continuation: %v after %v", err, time.Since(start))
		}
	})
}

func TestErrorIsLastPacket(t *testing.T) {
	for _, report := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			s := New(a, Sync, 0)
			first := make(chan error, 1)
			go func() {
				if report {
					s.Report(Protocol)
					first <- nil
				} else {
					first <- s.Write(&pb.Packet{Body: &pb.Packet_Error{Error: pb.ErrorCode_ERROR_PROTOCOL}})
				}
			}()
			var head [4]byte
			if _, err := io.ReadFull(b, head[:]); err != nil {
				t.Fatal(err)
			}
			queued := make(chan error, 1)
			go func() { queued <- s.Write(&pb.Packet{Body: &pb.Packet_Signal{Signal: pb.Signal_SIGNAL_END}}) }()
			body := make([]byte, binary.BigEndian.Uint32(head[:]))
			if _, err := io.ReadFull(b, body); err != nil {
				t.Fatal(err)
			}
			if p, err := Parse(Sync, body); err != nil || p.GetError() != pb.ErrorCode_ERROR_PROTOCOL {
				t.Fatal(p, err)
			}
			if err := <-first; err != nil {
				t.Fatal(err)
			}
			if err := <-queued; !errors.Is(err, net.ErrClosed) {
				t.Fatal(err)
			}
			s.Report(Timeout)
			a.Close()
			if n, err := b.Read(head[:]); n != 0 || err != io.EOF {
				t.Fatal(n, err)
			}
		})
	}
}

func TestReportStalledPeer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		start := time.Now()
		New(a, Sync, 0).Report(Protocol)
		if time.Since(start) != CloseTimeout {
			t.Fatal(time.Since(start))
		}
	})
}

func TestDeviceCursorLimits(t *testing.T) {
	page := &pb.DevicePage{More: proto.Bool(false), Records: []*pb.Record{{Header: []byte{24, 1}, Signature: []byte{1}, Payload: []byte{}}}}
	p := &pb.Packet{Body: &pb.Packet_Devices{Devices: page}}
	for _, c := range []*cursor{{count: MaxDeviceRecords}, {wireBytes: maxDeviceWireBytes - proto.Size(p) + 1}} {
		l := lists{devices: c}
		if err := l.accept(p); err != Limit {
			t.Fatal(err)
		}
	}
	l := lists{devices: {count: MaxDeviceRecords - 1, wireBytes: maxDeviceWireBytes - proto.Size(p)}}
	if err := l.accept(p); err != nil || len(l) != 0 {
		t.Fatal(err)
	}
	// The decoder drops unknown fields, but they still cost wire bytes.
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	s := New(a, Sync, time.Second)
	s.in = lists{devices: {wireBytes: maxDeviceWireBytes - proto.Size(p)}}
	data, err := proto.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	go writeFrames(b, append(data, 0x98, 0x06, 1))
	if _, err := s.Read(false); err != Limit {
		t.Fatal(err)
	}
}

func TestLogIDSetLimit(t *testing.T) {
	c := &cursor{seen: make(map[[32]byte]bool, maxLogIDs)}
	for i := range maxLogIDs {
		var id [32]byte
		binary.BigEndian.PutUint64(id[:], uint64(i+1))
		c.seen[id] = true
	}
	l := lists{pb.IdPurpose_IDS_LOG: c}
	p := &pb.Packet{Body: &pb.Packet_Ids{Ids: &pb.IdPage{Purpose: pb.IdPurpose_IDS_LOG.Enum(), LogId: make([]byte, 16), More: proto.Bool(false), RecordIds: [][]byte{make([]byte, 32)}}}}
	if err := l.accept(p); err != Limit || len(c.seen) != maxLogIDs {
		t.Fatal(err, len(c.seen))
	}
}
