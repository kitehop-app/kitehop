package syncer

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

type report struct {
	peer ID
	live <-chan struct{}
	ids  []ID
}

type fileResult struct {
	req   *pb.FileRequest
	reply *pb.Packet
}

type fileService struct {
	mu       sync.Mutex
	wake     map[chan struct{}]bool
	ids      []ID
	read     chan struct{}
	requests map[ID][]*pb.FileRequest
	reports  chan report
	results  chan fileResult
	changes  chan ID
	serve    func(context.Context, *pb.FileRequest) (*pb.Packet, error)
}

func attachFiles(t *testing.T, n *node, ids ...ID) *fileService {
	t.Helper()
	f := &fileService{wake: make(map[chan struct{}]bool), ids: ids, requests: make(map[ID][]*pb.FileRequest),
		reports: make(chan report, 32), results: make(chan fileResult, 32), changes: make(chan ID, 32)}
	n.Syncer.Close()
	s, err := PrepareFiles(t.Context(), link.Config{Key: n.key, GroupID: group, RootID: n.root, Store: n.db,
		OnError: func(_ net.Addr, err error) {
			select {
			case n.errs <- err:
			default:
			}
		}}, f)
	check(t, err)
	n.Syncer = s
	t.Cleanup(s.Close)
	return f
}

func (f *fileService) Subscribe() (<-chan struct{}, func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch := make(chan struct{}, 1)
	f.wake[ch] = true
	return ch, func() {
		f.mu.Lock()
		delete(f.wake, ch)
		f.mu.Unlock()
	}
}

func (f *fileService) update(ids ...ID) <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids = ids
	f.read = make(chan struct{})
	for ch := range f.wake {
		notify(ch)
	}
	return f.read
}

func (f *fileService) Holdings(context.Context) ([]ID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.read != nil {
		close(f.read)
		f.read = nil
	}
	return f.ids, nil
}

func (f *fileService) Peer(peer ID, live <-chan struct{}, ids []ID) {
	f.reports <- report{peer, live, ids}
}

func (f *fileService) Changed(id ID) { f.changes <- id }

func (f *fileService) Next(_ context.Context, peer ID) (*pb.FileRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	q := f.requests[peer]
	if len(q) == 0 {
		return nil, nil
	}
	f.requests[peer] = q[1:]
	return q[0], nil
}

func (f *fileService) Reply(_ context.Context, _ ID, req *pb.FileRequest, reply *pb.Packet) error {
	f.results <- fileResult{req, reply}
	return nil
}

func (f *fileService) Release(_ ID, req *pb.FileRequest) { f.results <- fileResult{req, nil} }

func (f *fileService) Serve(ctx context.Context, _ ID, req *pb.FileRequest) (*pb.Packet, error) {
	if f.serve != nil {
		return f.serve(ctx, req)
	}
	return &pb.Packet{Body: &pb.Packet_Signal{Signal: pb.Signal_SIGNAL_UNAVAILABLE}}, nil
}

func fileEvent[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("missing file event")
		panic("unreachable")
	}
}

func (f *fileService) snapshot(t *testing.T, n *node, want []ID) <-chan struct{} {
	t.Helper()
	r := fileEvent(t, f.reports)
	if r.peer != n.key.ID() || !slices.Equal(r.ids, want) || (r.ids == nil) != (want == nil) || r.live == nil {
		t.Fatalf("unexpected snapshot: peer %x, %d IDs, disconnected=%v", r.peer, len(r.ids), r.ids == nil)
	}
	return r.live
}

func TestFileSnapshotsAcrossSessions(t *testing.T) {
	ns := nodes(t, 3)
	a, b, c := ns[0], ns[1], ns[2]
	ids := make([]ID, wire.MaxEntries+7)
	for i := range ids {
		binary.BigEndian.PutUint32(ids[i][:], uint32(i))
	}
	fa, fb, fc := attachFiles(t, a, ids...), attachFiles(t, b), attachFiles(t, c, ID{7})
	stop := connect(t, a, b)
	first := fb.snapshot(t, a, ids)
	fa.snapshot(t, b, []ID{})
	connect(t, b, c)
	fb.snapshot(t, c, []ID{{7}})
	fc.snapshot(t, b, []ID{})

	// Wait for the unchanged snapshot to be read before clearing it. The two
	// notifications must not coalesce and hide a duplicate on the wire.
	fileEvent(t, fa.update(ids...))
	fa.update()
	if fb.snapshot(t, a, []ID{}) != first {
		t.Fatal("empty snapshot changed session")
	}
	stop()
	if fb.snapshot(t, a, nil) != first {
		t.Fatal("disconnect did not withdraw its own snapshot")
	}
	fileEvent(t, first)
	fc.update(ID{8})
	fb.snapshot(t, c, []ID{{8}})
	fa.update(ID{9})
	connect(t, b, a)
	if fb.snapshot(t, a, []ID{{9}}) == first {
		t.Fatal("reconnection reused previous lifetime")
	}
}

func TestFileSimultaneousRequests(t *testing.T) {
	ns := nodes(t, 2)
	a, b := ns[0], ns[1]
	fa, fb := attachFiles(t, a, ID{1}), attachFiles(t, b, ID{2})
	data := bytes.Repeat([]byte("payload"), 3*wire.MaxFragment)
	for i, f := range []*fileService{fa, fb} {
		peer := ns[1-i].key.ID()
		id := ID{byte(2 - i)}
		f.requests[peer] = []*pb.FileRequest{{RecordId: id[:]}, {RecordId: id[:], BlockIndex: proto.Uint32(0)}}
		f.serve = func(_ context.Context, r *pb.FileRequest) (*pb.Packet, error) {
			if ID(r.RecordId) != (ID{byte(i + 1)}) {
				return nil, wire.Protocol
			}
			if r.BlockIndex == nil {
				return &pb.Packet{Body: &pb.Packet_FileManifest{FileManifest: []byte("manifest")}}, nil
			}
			return &pb.Packet{Body: &pb.Packet_FileBlock{FileBlock: data}}, nil
		}
	}
	connect(t, a, b)
	for _, f := range []*fileService{fa, fb} {
		manifest, block := fileEvent(t, f.results), fileEvent(t, f.results)
		if manifest.req.BlockIndex != nil || string(manifest.reply.GetFileManifest()) != "manifest" ||
			block.req.BlockIndex == nil || *block.req.BlockIndex != 0 || !bytes.Equal(block.reply.GetFileBlock(), data) {
			t.Fatal("responses out of order")
		}
	}
}

func TestFileSessionRetriesWithoutInterruptingText(t *testing.T) {
	ns := nodes(t, 2)
	a, b := ns[0], ns[1]
	fa, fb := attachFiles(t, a, ID{1}), attachFiles(t, b)
	first := &pb.FileRequest{RecordId: fa.ids[0][:]}
	second := proto.CloneOf(first)
	fb.requests[a.key.ID()] = []*pb.FileRequest{first, second}
	var failed atomic.Bool
	fa.serve = func(_ context.Context, _ *pb.FileRequest) (*pb.Packet, error) {
		if !failed.Swap(true) {
			return nil, wire.FileFailed
		}
		return &pb.Packet{Body: &pb.Packet_Signal{Signal: pb.Signal_SIGNAL_UNAVAILABLE}}, nil
	}
	connect(t, a, b)
	live := fb.snapshot(t, a, []ID{{1}})
	if got := fileEvent(t, fb.results); got.req != first || got.reply != nil {
		t.Fatal("lost request was not released")
	}
	b.event(t, NewMessage, a.send(t, "text while retrying"))
	if got := fileEvent(t, fb.results); got.req != second || got.reply.GetSignal() != pb.Signal_SIGNAL_UNAVAILABLE {
		t.Fatal("failed to resume on replacement file connection")
	}
	select {
	case <-live:
		t.Fatal("file failure closed the sync connection")
	default:
	}
}

func TestFilesOptionalForMessagePeers(t *testing.T) {
	ns := nodes(t, 2)
	a, b := ns[0], ns[1]
	f := attachFiles(t, a, ID{1})
	connect(t, a, b)
	f.snapshot(t, b, []ID{})
	if err := fileEvent(t, b.errs); !errors.Is(err, wire.Busy) {
		t.Fatalf("disabled service: %v", err)
	}
	a.event(t, NewMessage, b.send(t, "only messages"))
}

func TestRejectOutOfOrderFilePackets(t *testing.T) {
	for _, tc := range []string{"unsolicited", "manifest-for-block", "block-for-manifest", "second-request"} {
		t.Run(tc, func(t *testing.T) {
			ns := nodes(t, 2)
			a, b := ns[0], ns[1]
			f := attachFiles(t, b)
			req := &pb.FileRequest{RecordId: make([]byte, 32)}
			started := make(chan struct{})
			switch tc {
			case "manifest-for-block":
				req.BlockIndex = proto.Uint32(0)
				fallthrough
			case "block-for-manifest":
				f.requests[a.key.ID()] = []*pb.FileRequest{req}
			case "second-request":
				f.serve = func(ctx context.Context, r *pb.FileRequest) (*pb.Packet, error) {
					close(started)
					<-ctx.Done()
					return nil, ctx.Err()
				}
			}
			c := manualClient(t, a, b, wire.File)
			switch tc {
			case "unsolicited":
				check(t, c.Send(&pb.Packet{Body: &pb.Packet_Signal{Signal: pb.Signal_SIGNAL_UNAVAILABLE}}))
			case "second-request":
				p := &pb.Packet{Body: &pb.Packet_FileRequest{FileRequest: req}}
				check(t, c.Send(p))
				fileEvent(t, started)
				check(t, c.Send(p))
			default:
				if !proto.Equal(c.next(t).Packet.GetFileRequest(), req) {
					t.Fatal("unexpected request")
				}
				if req.BlockIndex == nil {
					check(t, c.Send(&pb.Packet{Body: &pb.Packet_FileBlock{FileBlock: []byte{1}}}))
				} else {
					check(t, c.Send(&pb.Packet{Body: &pb.Packet_FileManifest{FileManifest: make([]byte, 8)}}))
				}
				if got := fileEvent(t, f.results); got.req != req || got.reply != nil {
					t.Fatal("delivered a mismatched reply")
				}
			}
			c.rejected(t, wire.Protocol)
		})
	}
}

func TestSendFileCommitNotifications(t *testing.T) {
	ns := nodes(t, 2)
	a, b := ns[0], ns[1]
	fa, fb := attachFiles(t, a), attachFiles(t, b)
	connect(t, a, b)
	b.event(t, NewMessage, a.send(t, "plain text"))
	ctx := t.Context()
	for _, caption := range []string{"", "caption"} {
		file, err := a.db.StageFile(ctx, bytes.NewReader([]byte("abc")))
		check(t, err)
		id, err := a.SendFile(ctx, file, "filename.txt", "text/plain", caption)
		check(t, err)
		check(t, file.Discard(ctx))
		b.event(t, NewMessage, id)
		for _, f := range []*fileService{fa, fb} {
			if got := fileEvent(t, f.changes); got != id {
				t.Fatal("wrong attachment notice")
			}
		}
		row, err := b.db.Get(ctx, id)
		check(t, err)
		var payload pb.Payload
		check(t, proto.Unmarshal(row.Payload, &payload))
		item := payload.GetItem()
		hash := file.Manifest.Hash()
		if !bytes.Equal(item.GetManifestHash(), hash[:]) || item.GetFileName() != "filename.txt" ||
			item.GetMediaType() != "text/plain" || item.GetText() != caption {
			t.Fatal("attachment metadata changed")
		}
		b.delete(t, id)
		b.event(t, Deleted, id)
		for _, f := range []*fileService{fa, fb} {
			if got := fileEvent(t, f.changes); got != id {
				t.Fatal("missing deletion notice")
			}
		}
	}
}
