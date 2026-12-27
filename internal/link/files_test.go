package link

import (
	"context"
	"testing"
	"testing/synctest"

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
	// During a check the writer cannot accept a business packet. Intercept
	// the pending request here so an eager load always sees the old content.
	queued := await(t, s.send)
	close(evicted)
	go func() { queued.done <- s.submit(queued) }()
	e.align()
	if e.read().GetSignal() != pb.Signal_SIGNAL_UNAVAILABLE {
		t.Fatal("sent evicted file")
	}
	if err := await(t, done); err != nil {
		t.Fatal(err)
	}
}

func TestCanceledFileReplySkipsLoad(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		// Keep the writer unavailable as it is during a device check.
		s := &Session{c: &connection{slot: slot{purpose: wire.File}, ctx: ctx}, send: make(chan request)}
		loaded := false
		done := make(chan error, 1)
		go func() {
			done <- s.SendFileReply(func() (*pb.Packet, error) {
				loaded = true
				return signal(pb.Signal_SIGNAL_UNAVAILABLE), nil
			})
		}()
		synctest.Wait()
		cancel()
		if err := <-done; err != context.Canceled || loaded {
			t.Fatalf("canceled send: error=%v loaded=%v", err, loaded)
		}
	})
}
