package link

import (
	"testing"

	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

func TestFileReplyLoadsAfterDeviceCheck(t *testing.T) {
	a, b := peers(t)
	b.listen(t)
	e := rawClient(t, a, b, wire.File)
	e.authorize()
	s := await(t, b.entered)
	e.write(&pb.Packet{Body: &pb.Packet_FileRequest{FileRequest: &pb.FileRequest{RecordId: make([]byte, 32)}}})
	if await(t, s.events).Packet.GetFileRequest() == nil {
		t.Fatal("missing file request")
	}
	s.CheckDevices()
	if e.read().GetSignal() != pb.Signal_SIGNAL_CHECK_DEVICES || await(t, s.events).Kind != AlignStart {
		t.Fatal("missing check")
	}
	evicted := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- s.SendFileReply(func() (*pb.Packet, error) {
			select {
			case <-evicted:
				return signal(pb.Signal_SIGNAL_UNAVAILABLE), nil
			default:
				return &pb.Packet{Body: &pb.Packet_FileManifest{FileManifest: make([]byte, 8)}}, nil
			}
		})
	}()
	close(evicted)
	e.align()
	if e.read().GetSignal() != pb.Signal_SIGNAL_UNAVAILABLE {
		t.Fatal("sent evicted file")
	}
	if err := await(t, done); err != nil {
		t.Fatal(err)
	}
}
