package syncer

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

func TestReadAheadDuringSend(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	const pages = 12
	events := make(chan link.Event, pages+2)
	p := peer{ctx: ctx, Session: &link.Session{Events: events}, feed: newFeed(), turn: make(chan error)}
	for i := range pages {
		id := logID{byte(i)}
		entry := &pb.LogEntry{LogId: id[:], Digest: make([]byte, 32), Contiguous: proto.Int64(1)}
		page := &pb.LogPage{More: proto.Bool(i+1 < pages), Entries: []*pb.LogEntry{entry}}
		events <- link.Event{Packet: &pb.Packet{Body: &pb.Packet_Logs{Logs: page}}}
	}
	events <- link.Event{Kind: link.AlignStart}
	events <- link.Event{Kind: link.AlignEnd}
	for range pages + 1 {
		check(t, p.poll(nil))
	}
	if !p.aligning {
		t.Fatal("alignment blocked by pending send")
	}
	check(t, p.poll(nil))
	if p.aligning {
		t.Fatal("alignment did not finish")
	}
	events <- link.Event{Packet: &pb.Packet{Body: &pb.Packet_Signal{Signal: pb.Signal_SIGNAL_END}}}
	if err := p.poll(nil); !errors.Is(err, wire.Protocol) {
		t.Fatalf("extra control: %v", err)
	}
	seen := 0
	for len(p.control) > 0 {
		page := p.pop().GetLogs()
		for _, e := range page.Entries {
			if logID(e.LogId) != (logID{byte(seen)}) {
				t.Fatal("control pages reordered")
			}
			seen++
		}
		if page.GetMore() != (seen < pages) {
			t.Fatal("wrong list boundary")
		}
	}
	if seen != pages {
		t.Fatalf("lost pages: got %d of %d", seen, pages)
	}
}

func TestControlOverflow(t *testing.T) {
	p := peer{turn: make(chan error)}
	packet := &pb.Packet{Body: &pb.Packet_Signal{Signal: pb.Signal_SIGNAL_END}}
	check(t, p.packet(packet, nil))
	if err := p.packet(packet, nil); !errors.Is(err, wire.Protocol) {
		t.Fatalf("duplicate END: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	events := make(chan link.Event, 1)
	events <- link.Event{Packet: packet}
	p.ctx, p.Session, p.feed = ctx, &link.Session{Events: events}, newFeed()
	// Consume the first END but keep the write blocked. Another END is
	// invalid even when it is the only packet left in the queue.
	if err := p.exchange(nil, end, nil, p.nextRound); !errors.Is(err, wire.Protocol) {
		t.Fatalf("unexpected next turn: %v", err)
	}
}

func TestCumulativeListLimits(t *testing.T) {
	for _, purpose := range []pb.IdPurpose{0, pb.IdPurpose_IDS_LOG, pb.IdPurpose_IDS_FILES, pb.IdPurpose_IDS_NEED_PAYLOAD} {
		t.Run(purpose.String(), func(t *testing.T) {
			p := peer{}
			ids := make([][]byte, wire.MaxEntries)
			for i := range ids {
				ids[i] = make([]byte, 32)
			}
			packet := &pb.Packet{Body: &pb.Packet_Ids{Ids: &pb.IdPage{More: proto.Bool(true), Purpose: &purpose, LogId: make([]byte, 16), RecordIds: ids}}}
			if purpose == 0 {
				packet.Body = &pb.Packet_Logs{Logs: &pb.LogPage{More: proto.Bool(true), Entries: make([]*pb.LogEntry, wire.MaxEntries)}}
			}
			// Page-local validation and uniqueness belong to the stream reader.
			for range maxRequests / wire.MaxEntries {
				check(t, p.packet(packet, nil))
				if len(p.control) > 0 {
					p.pop()
				}
			}
			if err := p.packet(packet, nil); !errors.Is(err, wire.Limit) {
				t.Fatalf("overlong list: %v", err)
			}
		})
	}
}

func TestSideSendFairness(t *testing.T) {
	ns := nodes(t, 2)
	a, b := ns[0], ns[1]
	c := dialClient(t, a, b)
	c.hash(t, emptyDigest)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	p := peer{Session: c.Session, ctx: ctx, owner: a.Syncer, feed: newFeed(), need: true}
	request := &pb.IdPage{Purpose: pb.IdPurpose_IDS_NEED_PAYLOAD.Enum(), More: proto.Bool(false)}
	var pushes []ID
	for i := range 6 {
		r := item(t, a.key, logID{byte(i)}, 1, "send")
		check(t, a.db.Save(ctx, r))
		if i%2 == 0 {
			request.RecordIds = append(request.RecordIds, r.ID[:])
		} else {
			pushes = append(pushes, r.ID)
			p.enqueue(r.ID)
			p.enqueue(r.ID)
		}
	}
	request.RecordIds = append(request.RecordIds, pushes[0][:]) // Already queued as a push.
	packet := &pb.Packet{Body: &pb.Packet_Ids{Ids: request}}
	check(t, p.packet(packet, nil))
	check(t, p.packet(packet, nil))
	check(t, p.poll(nil))
	if p.need || len(p.replies) != 3 || len(p.push) != 3 {
		t.Fatal("outgoing request did not precede queued replies")
	}
	for len(p.replies) > 0 || len(p.push) > 0 || p.side != nil {
		check(t, p.poll(nil))
	}
	if p.replies != nil {
		t.Fatal("empty reply queue retained its backing array")
	}
	for i := range 6 {
		select {
		case e := <-b.Events():
			if i%2 == 1 && e.ID != pushes[i/2] {
				t.Fatalf("push starved at send %d: %x", i+1, e.ID)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestCloseJoinsSendsAfterHandlerExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stopped := make(chan struct{})
		s := &Syncer{stop: func() { close(stopped) }, stopped: stopped}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		p := peer{owner: s, ctx: ctx, Session: &link.Session{}, feed: newFeed()}
		p.control = []*pb.Packet{{Body: &pb.Packet_Signal{Signal: pb.Signal_SIGNAL_CHECK_LOGS}}}
		// The link only cancels the session after the handler reports failure.
		if err := p.exchange(func() error { <-ctx.Done(); return ctx.Err() }, end, nil, p.nextRound); err != wire.Protocol {
			t.Fatal(err)
		}
		closed := make(chan struct{})
		go func() { s.Close(); close(closed) }()
		synctest.Wait()
		select {
		case <-closed:
			t.Fatal("Close returned with a pending send")
		default:
		}
		cancel()
		<-closed
		if err := <-p.turn; err != context.Canceled {
			t.Fatal(err)
		}
		if err := <-s.launch(func() error { return nil }); err != context.Canceled {
			t.Fatal("send started after Close")
		}
	})
}

func TestCleanupLifetime(t *testing.T) {
	n := nodes(t, 1)[0]
	ctx, cancel := context.WithCancel(t.Context())
	s, err := New(ctx, link.Config{Key: n.key, GroupID: group, RootID: n.root, Store: n.db})
	cancel()
	check(t, err)
	defer s.Close()
	select {
	case <-s.stopped:
		t.Fatal("initialization context stopped periodic cleanup")
	case <-time.After(50 * time.Millisecond):
	}
	s.Close()
	select {
	case <-s.stopped:
	default:
		t.Fatal("Close returned before cleanup stopped")
	}
}

func TestClockSkewWithoutVisibleChange(t *testing.T) {
	s := &Syncer{events: make(chan Event, 1)}
	for _, kind := range []store.Kind{store.Delete, 99} {
		r := store.Record{ID: ID{byte(kind)}, Kind: kind, TimeMS: time.Now().Add(11 * time.Minute).UnixMilli()}
		s.publish(r, store.Change{Inserted: true}, nil)
		select {
		case e := <-s.Events():
			if !e.ClockSkew || e.Kind != Refresh {
				t.Errorf("unexpected event for %d: %+v", kind, e)
			}
		default:
			t.Errorf("no clock warning for kind %d", kind)
		}
		r.TimeMS = time.Now().Add(10 * time.Minute).UnixMilli()
		s.publish(r, store.Change{Inserted: true}, nil)
		if len(s.events) != 0 {
			t.Fatal("spurious clock warning")
		}
	}
}
