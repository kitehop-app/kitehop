package transfer

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/kitehop-app/kitehop/internal/manifest"
	"github.com/kitehop-app/kitehop/internal/members"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

var self, a, b, first, second = ID{1}, ID{2}, ID{3}, ID{4}, ID{5}

type disk struct {
	storage
	beforeList func()
	rows       []store.FileState
	free       uint64
	written    int
	failed     error
}

func (d *disk) FileStates(context.Context) ([]store.FileState, error) {
	if d.beforeList != nil {
		d.beforeList()
	}
	return slices.Clone(d.rows), nil
}
func (d *disk) FileState(_ context.Context, id ID) (store.FileState, error) {
	for _, r := range d.rows {
		if r.ID == id {
			return r, nil
		}
	}
	return store.FileState{}, store.ErrFileUnavailable
}
func (d *disk) CheckFileSpace(n uint64) error {
	if n > d.free {
		return store.ErrFileSpace
	}
	return nil
}
func (d *disk) SaveFileBlock(context.Context, ID, uint32, []byte) error { d.written++; return d.failed }
func (d *disk) AllowFile(context.Context, ID) error                     { return nil }
func (d *disk) ClearFile(context.Context, ID) error                     { return nil }

func manager(archive uint64, rows ...store.FileState) (*Manager, *disk) {
	d := &disk{rows: rows, free: Limit}
	current := members.Set{self: true, a: true, b: true}
	m := New(d, self, func() members.Result { return members.Result{Current: current, Reachable: current} }, func(context.Context) (uint64, error) { return archive, nil })
	m.Peer(a, make(chan struct{}), []ID{first})
	m.Peer(b, make(chan struct{}), []ID{second})
	return m, d
}

func next(t *testing.T, m *Manager, peer ID, expected bool) *pb.FileRequest {
	t.Helper()
	req, err := m.Next(t.Context(), peer)
	if err != nil || (req != nil) != expected {
		t.Fatalf("next %x = %v, %v", peer[:1], req, err)
	}
	return req
}

func state(t *testing.T, m *Manager, index int, why string, usage uint64) {
	t.Helper()
	files, used, err := m.Files(t.Context())
	if err != nil || used != usage || len(files) <= index || files[index].State != why {
		t.Fatalf("want %s and %d bytes, got %+v, %d, %v", why, usage, files, used, err)
	}
}

func TestDownloadLimits(t *testing.T) {
	ctx := t.Context()
	f := store.FileState{ID: first, Author: a, HasManifest: true, Size: AutoLimit}
	g := store.FileState{ID: second, Author: b, HasManifest: true, Size: AutoLimit + 1}
	m, d := manager(Limit-AutoLimit, f, g)
	req := next(t, m, a, true)
	if req.BlockIndex == nil || *req.BlockIndex != 0 {
		t.Fatal("must request block zero explicitly")
	}
	next(t, m, b, false)
	state(t, m, 1, "manual", Limit-AutoLimit)
	d.rows[1].Size = AutoLimit
	next(t, m, b, false)
	state(t, m, 1, "limit", Limit-AutoLimit)
	m.Release(a, req)
	req = next(t, m, b, true)
	m.Release(b, req)
	d.rows[0].Saved = 10
	next(t, m, b, false)
	state(t, m, 1, "limit", Limit-AutoLimit+10)
	if err := m.Fetch(ctx, second); err != nil {
		t.Fatal(err)
	}
	d.free = AutoLimit - 1
	next(t, m, b, false)
	state(t, m, 1, "space", Limit-AutoLimit+10)
	d.free = AutoLimit
	if err := m.Fetch(ctx, second); err != nil {
		t.Fatal(err)
	}
	next(t, m, b, true)
}

func TestBadSourceLateReplyAndFailover(t *testing.T) {
	ctx := t.Context()
	f := store.FileState{ID: first, Author: a, HasManifest: true, Size: 2}
	m, d := manager(0, f)
	m.Peer(b, make(chan struct{}), []ID{first})
	req := next(t, m, a, true)
	next(t, m, b, false)
	d.failed = manifest.ErrBlock
	packet := &pb.Packet{Body: &pb.Packet_FileBlock{FileBlock: []byte("hi")}}
	if err := m.Reply(ctx, a, req, packet); !errors.Is(err, wire.FileFailed) {
		t.Fatal(err)
	}
	next(t, m, a, false)
	req = next(t, m, b, true)
	if err := m.Clear(ctx, first); err != nil {
		t.Fatal(err)
	}
	d.rows[0].Cleared = true
	if err := m.Reply(ctx, b, req, packet); err != nil || d.written != 1 {
		t.Fatalf("accepted cleared data %d, %v", d.written, err)
	}
	next(t, m, b, false)
	state(t, m, 0, "cleared", 0)
}

func TestReplacedSource(t *testing.T) {
	f := store.FileState{ID: first, Author: a}
	m, _ := manager(0, f)
	old := make(chan struct{})
	m.Peer(a, old, []ID{first})
	req := next(t, m, a, true)
	if req.BlockIndex != nil {
		t.Fatal("wanted manifest")
	}
	close(old)
	m.Peer(a, make(chan struct{}), []ID{first})
	m.Peer(a, old, nil)
	if err := m.Reply(t.Context(), a, req, &pb.Packet{Body: &pb.Packet_Signal{Signal: pb.Signal_SIGNAL_UNAVAILABLE}}); err != nil {
		t.Fatal(err)
	}
	req = next(t, m, a, true)
	if err := m.Reply(t.Context(), a, req, &pb.Packet{Body: &pb.Packet_Signal{Signal: pb.Signal_SIGNAL_UNAVAILABLE}}); err != nil {
		t.Fatal(err)
	}
	next(t, m, a, false)
}

func TestReserveBetweenBlocksAndReleaseUnusedSpace(t *testing.T) {
	f := store.FileState{ID: first, Author: a, HasManifest: true, Size: 80}
	g := store.FileState{ID: second, Author: b, HasManifest: true, Size: 30}
	m, d := manager(0, f, g)
	d.free = 100
	r := next(t, m, a, true)
	next(t, m, b, false)
	m.Release(a, r)
	next(t, m, b, true)

	f.Saved = 72
	g.Size = 25
	m, _ = manager(Limit-100, f, g)
	next(t, m, b, false)
	state(t, m, 1, "limit", Limit-28)
	next(t, m, a, true)
}

func TestSourceReplacedDuringDiskRead(t *testing.T) {
	m, d := manager(0, store.FileState{ID: first, Author: a})
	d.beforeList = func() { d.beforeList = nil; m.Peer(a, make(chan struct{}), []ID{first, second}) }
	req := next(t, m, a, true)
	if err := m.Reply(t.Context(), a, req, &pb.Packet{Body: &pb.Packet_Signal{Signal: pb.Signal_SIGNAL_UNAVAILABLE}}); err != nil {
		t.Fatal(err)
	}
	next(t, m, a, false)
}

func (d *disk) FilePart(context.Context, ID, *uint32) ([]byte, error) { return nil, d.failed }

func TestMembershipAndUnavailableBlock(t *testing.T) {
	ctx := t.Context()
	m, d := manager(0, store.FileState{ID: first, Author: b, HasManifest: true, Size: 1})
	req := next(t, m, a, true)
	delete(m.members().Reachable, b)
	if err := m.Reply(ctx, a, req, &pb.Packet{Body: &pb.Packet_FileBlock{FileBlock: []byte{1}}}); err != nil || d.written != 0 {
		t.Fatal(err)
	}
	m.members().Reachable[b] = true
	d.rows[0].Complete = true
	d.failed = manifest.ErrBlock
	p, err := m.Serve(ctx, a, req)
	if err != nil || p.GetSignal() != pb.Signal_SIGNAL_UNAVAILABLE {
		t.Fatalf("bad local block: %v %v", p, err)
	}
	*req.BlockIndex = 1
	if _, err = m.Serve(ctx, a, req); !errors.Is(err, wire.Protocol) {
		t.Fatal(err)
	}
	delete(m.members().Current, self)
	if files, _, err := m.Files(ctx); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	if ids, err := m.Holdings(ctx); err != nil || len(ids) != 0 {
		t.Fatal(ids, err)
	}
}

func TestPriorityIsIndependentOfRequestingPeer(t *testing.T) {
	// F needs 50 more bytes, G needs 20. While a third download holds
	// 20 bytes out of 60, only G would fit. It must not steal F's place.
	third := ID{6}
	h := store.FileState{ID: third, Author: b, HasManifest: true, Size: 20}
	f := store.FileState{ID: first, Author: a, HasManifest: true, Size: 80, Saved: 30}
	g := store.FileState{ID: second, Author: a, HasManifest: true, Size: 20}
	for _, quota := range []bool{true, false} {
		m, d := manager(0, h)
		m.Peer(b, make(chan struct{}), []ID{third})
		if quota {
			m.archive = func(context.Context) (uint64, error) { return Limit - 90, nil }
		} else {
			d.free = 60
		}
		r := next(t, m, b, true)
		d.rows = append(d.rows, f, g)
		m.Peer(a, make(chan struct{}), []ID{first, second})
		next(t, m, a, false)
		m.Release(b, r)
		m.paused[first] = "limit"
		m.Peer(a, make(chan struct{}), []ID{first})
		m.Peer(b, make(chan struct{}), []ID{second})
		next(t, m, b, false)
		if req := next(t, m, a, true); ID(req.RecordId) != first {
			t.Fatal("lost priority")
		}
	}
	// A file that no longer fits on its own must not block the queue.
	m, d := manager(0, f, g)
	d.free = 40
	if req := next(t, m, b, true); ID(req.RecordId) != second {
		t.Fatal("small file stalled")
	}
	state(t, m, 0, "space", 30)
}
