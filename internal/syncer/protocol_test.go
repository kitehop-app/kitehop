package syncer

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/logset"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

// A real TLS client with a manually driven application stream.
type client struct {
	*link.Session
	manager *link.Manager
	done    <-chan error
}

func dialClient(t *testing.T, a, b *node) *client {
	t.Helper()
	return manualClient(t, a, b, wire.Sync)
}

func manualClient(t *testing.T, a, b *node, purpose wire.Purpose) *client {
	t.Helper()
	entered := make(chan *link.Session, 1)
	cfg := link.Config{Key: a.key, GroupID: group, RootID: a.root, Store: a.db}
	handler := func(ctx context.Context, session *link.Session) error {
		entered <- session
		<-ctx.Done()
		return ctx.Err()
	}
	cfg.Handlers.Sync, cfg.Handlers.File = handler, handler
	m, err := link.New(t.Context(), cfg)
	check(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	result := dialPurpose(t, ctx, m, b, purpose)
	t.Cleanup(func() { cancel(); <-result })
	select {
	case s := <-entered:
		return &client{s, m, result}
	case err := <-result:
		t.Fatalf("dial: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("dial timeout")
	}
	return nil
}

func (c *client) next(t *testing.T) link.Event {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case e := <-c.Events:
			switch e.Packet.GetIds().GetPurpose() {
			case pb.IdPurpose_IDS_FILES, pb.IdPurpose_IDS_NEED_PAYLOAD:
				continue
			}
			return e
		case err := <-c.done:
			t.Fatalf("connection closed: %v", err)
		case <-deadline:
			t.Fatal("no response")
		}
	}
}

func (c *client) hash(t *testing.T, h ID) ID {
	t.Helper()
	check(t, c.Send(&pb.Packet{Body: &pb.Packet_InventoryHash{InventoryHash: h[:]}}))
	got := c.next(t).Packet.GetInventoryHash()
	if len(got) != 32 {
		t.Fatal("missing inventory hash")
	}
	return ID(got)
}

func (c *client) send(t *testing.T, r store.Record) {
	t.Helper()
	check(t, c.Send(&pb.Packet{Body: &pb.Packet_Record{Record: &pb.Record{Header: r.Header, Payload: r.Payload, Signature: r.Signature}}}))
}

func (c *client) rejected(t *testing.T, code wire.Code) {
	t.Helper()
	select {
	case err := <-c.done:
		if !errors.Is(err, wire.RemoteError{Code: code}) {
			t.Fatalf("got %v, want peer error %v", err, code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("peer did not reject invalid record or control packet")
	}
}

func TestUnknownAuthorAndRecheck(t *testing.T) {
	ns := nodes(t, 2)
	a, b := ns[0], ns[1]
	c := dialClient(t, a, b)
	c.hash(t, emptyDigest)
	unknown := newKey(t)
	r := item(t, unknown, logID{4}, 1, "unknown")
	c.send(t, r)
	if c.next(t).Kind != link.AlignStart || c.next(t).Kind != link.AlignEnd ||
		c.next(t).Packet.GetSignal() != pb.Signal_SIGNAL_CHECK_LOGS {
		t.Fatal("unknown author did not trigger alignment followed by a log check")
	}
	if got := c.hash(t, emptyDigest); got != emptyDigest {
		t.Fatal("unknown author entered inventory")
	}
	check(t, c.manager.ApplyDevices(t.Context(), add(t, a.key, unknown)))
	if c.next(t).Kind != link.AlignStart || c.next(t).Kind != link.AlignEnd {
		t.Fatal("device change did not propagate")
	}
	if got := c.hash(t, emptyDigest); got != emptyDigest {
		t.Fatal("message was buffered until author became known")
	}
	c.send(t, r)
	b.event(t, NewMessage, r.ID)
	c.send(t, r)
	r.Payload[0] ^= 1
	c.send(t, r)
	c.rejected(t, wire.Record)
	if len(b.events) != 0 || !b.has(t, r.ID, store.Present) {
		t.Fatal("duplicate or invalid copy changed committed data")
	}
}

func TestInvalidCommitments(t *testing.T) {
	for _, bad := range []string{"hash", "diff", "ids"} {
		t.Run(bad, func(t *testing.T) {
			ns := nodes(t, 2)
			a, b := ns[0], ns[1]
			log := logID{5}
			r := item(t, b.key, log, 1, "local")
			check(t, b.db.Save(t.Context(), r))
			c := dialClient(t, a, b)
			id := ID{7}
			digest := sha256.Sum256(id[:])
			h := logset.InventoryHash(table{log: {Contiguous: 1, Digest: digest}})
			if bad == "hash" {
				h[0] ^= 1
			}
			c.hash(t, h)
			page := func(log logID) *pb.Packet {
				e := &pb.LogEntry{LogId: log[:], Contiguous: proto.Int64(1), Digest: digest[:]}
				return &pb.Packet{Body: &pb.Packet_Logs{Logs: &pb.LogPage{More: proto.Bool(false), Entries: []*pb.LogEntry{e}}}}
			}
			if c.next(t).Packet.GetLogs() == nil {
				t.Fatal("missing logs")
			}
			check(t, c.Send(page(log)))
			if bad != "hash" {
				if c.next(t).Packet.GetSignal() != pb.Signal_SIGNAL_END {
					t.Fatal("missing empty tail END")
				}
				check(t, c.Send(&pb.Packet{Body: &pb.Packet_Signal{Signal: pb.Signal_SIGNAL_END}}))
				if c.next(t).Packet.GetLogs() == nil {
					t.Fatal("missing second table")
				}
				if bad == "diff" {
					check(t, c.Send(page(logID{6})))
				} else {
					check(t, c.Send(page(log)))
					if c.next(t).Packet.GetIds().GetPurpose() != pb.IdPurpose_IDS_LOG {
						t.Fatal("missing ID list")
					}
					ids := &pb.IdPage{Purpose: pb.IdPurpose_IDS_LOG.Enum(), LogId: log[:], More: proto.Bool(false)}
					check(t, c.Send(&pb.Packet{Body: &pb.Packet_Ids{Ids: ids}}))
				}
			}
			c.rejected(t, wire.Protocol)
		})
	}
}

func TestOnlyNewGapRequestsCheck(t *testing.T) {
	ns := nodes(t, 2)
	a, b := ns[0], ns[1]
	c := dialClient(t, a, b)
	c.hash(t, emptyDigest)
	log := logID{9}
	third := item(t, a.key, log, 3, "new gap")
	fourth := item(t, a.key, log, 4, "same gap")
	c.send(t, third)
	if c.next(t).Packet.GetSignal() != pb.Signal_SIGNAL_CHECK_LOGS {
		t.Fatal("no immediate gap check")
	}
	summary, _ := logset.Summarize([]logset.Row{{Seq: 3, RecordID: third.ID}})
	c.hash(t, logset.InventoryHash(table{log: summary}))
	c.send(t, third)
	c.send(t, fourth)
	summary, _ = logset.Summarize([]logset.Row{{Seq: 3, RecordID: third.ID}, {Seq: 4, RecordID: fourth.ID}})
	want := logset.InventoryHash(table{log: summary})
	if got := c.hash(t, want); got != want {
		t.Fatal("old gap changed the inventory")
	}
}

func TestAlignmentAndDeletionDuringInventory(t *testing.T) {
	ns := nodes(t, 2)
	a, b := ns[0], ns[1]
	id := b.send(t, "delete during comparison")
	c := dialClient(t, a, b)
	c.hash(t, emptyDigest)
	if c.next(t).Packet.GetLogs() == nil {
		t.Fatal("missing inventory")
	}
	c.CheckDevices()
	if c.next(t).Kind != link.AlignStart || c.next(t).Kind != link.AlignEnd {
		t.Fatal("alignment did not interrupt comparison")
	}
	del := b.delete(t, id)
	if got := c.next(t).Packet.GetRecord(); got == nil || sha256.Sum256(got.Header) != del {
		t.Fatal("missing deletion push")
	}
	check(t, c.Send(&pb.Packet{Body: &pb.Packet_Logs{Logs: &pb.LogPage{More: proto.Bool(false)}}}))
	got := c.next(t).Packet.GetRecord()
	if got == nil || sha256.Sum256(got.Header) != id || got.Payload != nil {
		t.Fatal("stale snapshot retained deleted content")
	}
	if c.next(t).Packet.GetSignal() != pb.Signal_SIGNAL_END {
		t.Fatal("original inventory changed during alignment")
	}
}

func TestLiveHeaderRequestsContent(t *testing.T) {
	ns := nodes(t, 2)
	a, b := ns[0], ns[1]
	c := dialClient(t, a, b)
	c.hash(t, emptyDigest)
	r := item(t, a.key, logID{7}, 1, "content")
	header := r
	header.Payload = nil
	c.send(t, header)
	if !b.event(t, NewMessage, r.ID).Missing {
		t.Fatal("missing payload not reported")
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case e := <-c.Events:
			page := e.Packet.GetIds()
			if page.GetPurpose() == pb.IdPurpose_IDS_NEED_PAYLOAD && len(page.RecordIds) == 1 && ID(page.RecordIds[0]) == r.ID {
				c.send(t, r)
				b.event(t, PayloadAdded, r.ID)
				return
			}
		case <-deadline:
			t.Fatal("missing independent payload request")
		}
	}
}

func TestPushQueueIsolation(t *testing.T) {
	ns := nodes(t, 3)
	slow, sender, fast := ns[0], ns[1], ns[2]
	c := dialClient(t, slow, sender)
	c.hash(t, emptyDigest)
	// Leave the slow client's application stream unread.
	var slowFeed *feed
	sender.mu.Lock()
	for _, f := range sender.feeds {
		slowFeed = f
	}
	sender.mu.Unlock()
	if slowFeed == nil || cap(slowFeed.push) != pushLimit {
		t.Fatal("push queue not bounded")
	}
	connect(t, fast, sender)
	ready := sender.send(t, strings.Repeat("x", 1<<20))
	fast.event(t, NewMessage, ready)
	// Fill only this peer's queue, reusing a large committed item.
	for range 2 * pushLimit {
		select {
		case slowFeed.push <- ready:
		default:
		}
	}
	last := sender.send(t, "still responsive")
	fast.event(t, NewMessage, last)
	if len(slowFeed.push) == 0 {
		t.Fatal("slow queue unexpectedly drained")
	}
}
