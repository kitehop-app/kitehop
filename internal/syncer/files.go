package syncer

import (
	"context"
	"slices"
	"time"

	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

// Files decides which items are available and verifies the requested data.
// Holdings returns an immutable, sorted snapshot. Subscribe wakes each session
// independently. Peer replaces a complete snapshot for one sync session and
// withdraws that session on nil. Peer and Changed must not block on I/O.
//
// Next returns nil until a peer has reported the item. Each non-nil request
// is returned by pointer to either Reply or Release, including on disconnect.
type Files interface {
	Holdings(ctx context.Context) ([]ID, error)
	Subscribe() (<-chan struct{}, func())
	Peer(peer ID, live <-chan struct{}, ids []ID)
	Next(ctx context.Context, peer ID) (*pb.FileRequest, error)
	Reply(ctx context.Context, peer ID, req *pb.FileRequest, packet *pb.Packet) error
	Release(peer ID, req *pb.FileRequest)
	Serve(ctx context.Context, peer ID, req *pb.FileRequest) (*pb.Packet, error)
	Changed(id ID)
}

func (p *peer) filePage(page *pb.IdPage) error {
	if err := countPage(&p.fileCount, len(page.RecordIds), page.GetMore()); err != nil {
		return err
	}
	if p.available == nil {
		return nil
	}
	if p.holdings == nil {
		p.holdings = make([]ID, 0, len(page.RecordIds))
	}
	for _, id := range page.RecordIds {
		p.holdings = append(p.holdings, ID(id))
	}
	if !page.GetMore() {
		p.owner.files.Peer(p.Peer, p.ctx.Done(), p.holdings)
		// Only the latest complete snapshot matters to the dialer.
		select {
		case <-p.available:
		default:
		}
		p.available <- len(p.holdings) != 0
		p.holdings = nil
	}
	return nil
}

// One task owns all FILES writes. Neither slow storage nor reconnecting a
// secondary connection holds up the message reader or its inventory turns.
func (p *peer) shareFiles() error {
	changed, unsubscribe := p.owner.files.Subscribe()
	defer unsubscribe()
	var last []ID
	var dial <-chan error
	var redial, retry <-chan time.Time
	var started time.Time
	var ready, remote, sent bool
	delay := time.Second
	refresh := true
	for p.ctx.Err() == nil {
		if refresh {
			refresh = false
			ids, err := p.owner.files.Holdings(p.ctx)
			if err != nil {
				// Withdraw stale offers on a read failure, then retry even
				// when no other message or file has changed.
				ids = nil
				retry = time.After(time.Second)
			} else {
				retry = nil
			}
			if p.owner.Links.HistoryFilter(p.Peer) != nil {
				ids = slices.DeleteFunc(slices.Clone(ids), func(id ID) bool { return !p.owner.fileVisible(p.ctx, p.Peer, id) })
			}
			if !sent || !slices.Equal(last, ids) {
				if err := p.sendIDs(pb.IdPurpose_IDS_FILES, nil, ids); err != nil {
					return err
				}
				sent, last = true, ids
			}
		}
		if p.Client && ready && (remote || len(last) != 0) && dial == nil && redial == nil {
			started = time.Now()
			dial = p.owner.launch(p.DialFile)
		}
		select {
		case <-p.ctx.Done():
			return p.ctx.Err()
		case <-changed:
			refresh = true
		case <-retry:
			refresh = true
		case remote = <-p.available:
			ready = true
		case <-dial:
			dial = nil
			if time.Since(started) >= time.Minute {
				delay = time.Second
			}
			redial = time.After(delay)
			delay = min(2*delay, time.Minute)
		case <-redial:
			redial = nil
		}
	}
	return p.ctx.Err()
}

func matchesRequest(req *pb.FileRequest, reply *pb.Packet) bool {
	if req == nil {
		return false
	}
	switch reply.GetBody().(type) {
	case *pb.Packet_FileManifest:
		return req.BlockIndex == nil
	case *pb.Packet_FileBlock:
		return req.BlockIndex != nil
	}
	return reply.GetSignal() == pb.Signal_SIGNAL_UNAVAILABLE
}

func (s *Syncer) handleFiles(ctx context.Context, session *link.Session) error {
	changed, unsubscribe := s.files.Subscribe()
	defer unsubscribe()
	var pending *pb.FileRequest
	defer func() {
		if pending != nil {
			s.files.Release(session.Peer, pending)
		}
	}()
	var sending <-chan error
	check := true
	for ctx.Err() == nil {
		if check && pending == nil && sending == nil {
			check = false
			req, err := s.files.Next(ctx, session.Peer)
			if err != nil {
				return err
			}
			if req != nil {
				pending = req
				// Reply or Release may return the original request to its
				// owner before the asynchronous writer has finished with it.
				out := proto.CloneOf(req)
				sending = s.launch(func() error {
					return session.Send(&pb.Packet{Body: &pb.Packet_FileRequest{FileRequest: out}})
				})
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
			check = true
		case err := <-sending:
			if err != nil {
				return err
			}
			sending = nil
		case event := <-session.Events:
			if event.Kind != link.Packet {
				continue // The link pauses writes and response deadlines.
			}
			if req := event.Packet.GetFileRequest(); req != nil {
				// The writer propagates loader and write errors to the session.
				// Keep reading while a simultaneous request or check is on the wire.
				s.launch(func() error {
					return session.SendFileReply(func() (*pb.Packet, error) {
						if !s.fileVisible(ctx, session.Peer, ID(req.RecordId)) {
							return &pb.Packet{Body: &pb.Packet_Signal{Signal: pb.Signal_SIGNAL_UNAVAILABLE}}, nil
						}
						reply, err := s.files.Serve(ctx, session.Peer, req)
						if err == nil && !matchesRequest(req, reply) {
							return nil, wire.Protocol
						}
						return reply, err
					})
				})
				continue
			}
			if event.Unsolicited || !matchesRequest(pending, event.Packet) {
				return wire.Protocol
			}
			req := pending
			pending, check = nil, true
			if err := s.files.Reply(ctx, session.Peer, req, event.Packet); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}
