package syncer

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

// The reader owns the session state. At most one inventory turn and one
// independent push or payload send can be waiting for the link writer.
type peer struct {
	*link.Session
	*feed
	ctx                                    context.Context
	owner                                  *Syncer
	tick, requestDue                       <-chan time.Time
	aligned                                time.Time
	aligning, afterAlign, afterNext, again bool
	control                                []*pb.Packet
	logCount, idCount, fileCount           int
	holdings                               []ID
	available                              chan bool
	sharing                                <-chan error
	turn, side                             <-chan error
	need, preferPush                       bool
	incoming, replies                      []ID
	sending                                *ID
}

func (s *Syncer) handle(ctx context.Context, session *link.Session) error {
	s.mu.Lock()
	f := s.feeds[ctx.Done()]
	s.mu.Unlock()
	if f == nil {
		return ctx.Err()
	}
	p := &peer{Session: session, ctx: ctx, owner: s, feed: f, aligned: time.Now(), need: true}
	if p.Client {
		t := time.NewTicker(s.period)
		defer t.Stop()
		p.tick, p.again = t.C, true
	} else {
		p.Expect(s.progress)
	}
	if s.files == nil {
		p.side = p.owner.launch(func() error { return p.sendIDs(pb.IdPurpose_IDS_FILES, nil, nil) })
	} else {
		p.available = make(chan bool, 1)
		defer s.files.Peer(p.Peer, ctx.Done(), nil)
		p.sharing = s.launch(p.shareFiles)
	}
	for {
		if err := p.start(); err != nil {
			return err
		}
		if err := p.round(); err != nil {
			return err
		}
		p.need = true
	}
}

// The server waits for the client's hash, even when it requested a check.
func (p *peer) start() error {
	requested := false
	for {
		if len(p.control) != 0 {
			if !p.nextRound(p.control[0]) {
				return wire.Protocol
			}
			p.Expect(0)
			p.again = false
			return nil
		}
		if p.again && !p.aligning {
			p.again = false
			if p.Client {
				return nil
			}
			if !requested {
				if err := p.exchange(func() error { return p.signal(pb.Signal_SIGNAL_CHECK_LOGS) }, nil, nil, p.nextRound); err != nil {
					return err
				}
				requested = true
				p.Expect(p.owner.progress)
				continue
			}
		}
		if err := p.poll(nil); err != nil {
			return err
		}
	}
}

// A failed handler must return before the link can cancel blocked sends.
// Join these tasks in Close, not on the handler's return path.
func (s *Syncer) launch(write func() error) <-chan error {
	done := make(chan error, 1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		done <- context.Canceled
	} else {
		s.sends.Go(func() { done <- write() })
	}
	return done
}

type accept func(*pb.Packet) (bool, error)
type related func(store.Record) bool

func (p *peer) nextRound(packet *pb.Packet) bool {
	return !p.Client && packet.GetInventoryHash() != nil
}

func (p *peer) pop() *pb.Packet {
	packet := p.control[0]
	p.control[0] = nil
	p.control = p.control[1:]
	return packet
}

// A peer can see our last packet before Send returns. Allow its next turn
// to arrive, but do not advance the local snapshot until both halves finish.
func (p *peer) exchange(write func() error, read accept, progress related, next func(*pb.Packet) bool) error {
	if write != nil {
		p.turn = p.owner.launch(write)
	}
	waiting := false
	for read != nil || p.turn != nil {
		if read == nil && len(p.control) != 0 && !next(p.control[0]) {
			return wire.Protocol
		}
		if read != nil && len(p.control) != 0 {
			done, err := read(p.pop())
			if err != nil {
				return err
			}
			if done {
				read, progress = nil, nil
				if waiting {
					p.Expect(0)
				}
			} else if waiting {
				p.Expect(p.owner.progress)
			}
			continue
		}
		if p.turn == nil && !waiting {
			waiting = true
			p.Expect(p.owner.progress)
		}
		if err := p.poll(progress); err != nil {
			return err
		}
	}
	return nil
}

func (p *peer) dispatch(id ID, reply bool) {
	p.mu.Lock()
	payloadOnly := reply && !p.queued[id]
	delete(p.queued, id)
	p.mu.Unlock()
	p.preferPush, p.sending = reply, &id
	p.side = p.owner.launch(func() error { return p.sendRecord(id, payloadOnly) })
}

func (p *peer) poll(progress related) error {
	var push <-chan ID
	if p.side == nil {
		switch {
		case p.need:
			ids, err := p.owner.db.MissingVisible(p.ctx, p.owner.Links.HistoryFilter(p.owner.key.ID()))
			if err != nil {
				return err
			}
			p.need, p.requestDue = false, nil
			p.side = p.owner.launch(func() error { return p.sendIDs(pb.IdPurpose_IDS_NEED_PAYLOAD, nil, ids) })
		case len(p.replies) > 0:
			if p.preferPush {
				select {
				case id := <-p.push:
					p.dispatch(id, false)
				default:
				}
			}
			if p.side == nil {
				p.dispatch(p.replies[0], true)
				p.replies = p.replies[1:]
				if len(p.replies) == 0 {
					p.replies = nil
				}
			}
		default:
			push = p.push
		}
	}
	select {
	case <-p.ctx.Done():
		return p.ctx.Err()
	case err := <-p.turn:
		p.turn = nil
		return err
	case err := <-p.sharing:
		return err
	case err := <-p.side:
		p.side, p.sending = nil, nil
		return err
	case id := <-push:
		p.dispatch(id, false)
	case <-p.missing:
		// Coalesce a burst of headers into one full missing-content list.
		if !p.need && p.requestDue == nil {
			p.requestDue = time.After(50 * time.Millisecond)
		}
	case <-p.requestDue:
		p.need, p.requestDue = true, nil
	case <-p.gap:
		p.again = true
	case now := <-p.tick:
		// The link also schedules device checks. Share one if already due.
		if p.aligning {
			p.afterAlign = true
		} else if now.Sub(p.aligned) >= p.owner.period {
			p.realign()
		} else {
			p.again = true
		}
	case event := <-p.Events:
		switch event.Kind {
		case link.AlignStart:
			p.aligning = true
		case link.AlignEnd:
			p.aligning, p.aligned = false, time.Now()
			p.again = p.again || p.afterAlign
			p.afterAlign, p.afterNext = p.afterNext, false
		case link.Packet:
			return p.packet(event.Packet, progress)
		}
	}
	return nil
}

func (p *peer) realign() {
	if p.aligning {
		p.afterNext = true
	} else {
		p.afterAlign = true
	}
	p.CheckDevices()
}

// Bound each complete list independently of page size and the push queue.
const maxRequests = 1 << 18

func countPage(total *int, n int, more bool) error {
	if n > maxRequests-*total {
		return wire.Limit
	}
	*total += n
	if !more {
		*total = 0
	}
	return nil
}

// Only one control turn can run ahead, but it may span many pages. Fold
// continuations into the last slot rather than retaining unbounded envelopes.
func (p *peer) queueControl(packet *pb.Packet) error {
	const slots = 8
	n := len(p.control)
	if n > 0 {
		last := p.control[n-1]
		switch {
		case last.GetLogs().GetMore() && packet.GetLogs() != nil:
		case last.GetIds().GetMore() && packet.GetIds() != nil && logID(last.GetIds().LogId) == logID(packet.GetIds().LogId):
		default:
			return wire.Protocol
		}
	}
	logs, ids := packet.GetLogs(), packet.GetIds()
	if logs != nil {
		if err := countPage(&p.logCount, len(logs.Entries), logs.GetMore()); err != nil {
			return err
		}
	} else if ids != nil {
		if err := countPage(&p.idCount, len(ids.RecordIds), ids.GetMore()); err != nil {
			return err
		}
	}
	if n < slots {
		p.control = append(p.control, packet)
	} else if logs != nil {
		last := p.control[n-1].GetLogs()
		last.Entries, last.More = append(last.Entries, logs.Entries...), logs.More
	} else {
		last := p.control[n-1].GetIds()
		last.RecordIds, last.More = append(last.RecordIds, ids.RecordIds...), ids.More
	}
	return nil
}

func (p *peer) packet(packet *pb.Packet, progress related) error {
	switch {
	case packet.GetChat() != nil:
		return p.DeliverChat(packet.GetChat())
	case packet.GetRecord() != nil:
		r, err := p.receive(packet.GetRecord())
		if err != nil {
			return err
		}
		if progress != nil && r.Seq > 0 && progress(r) && p.turn == nil {
			p.Expect(p.owner.progress)
		}
	case packet.GetSignal() == pb.Signal_SIGNAL_CHECK_LOGS:
		if !p.Client {
			return wire.Protocol
		}
		p.again = true
	case packet.GetIds().GetPurpose() == pb.IdPurpose_IDS_FILES:
		return p.filePage(packet.GetIds())
	case packet.GetIds().GetPurpose() == pb.IdPurpose_IDS_NEED_PAYLOAD:
		page := packet.GetIds()
		if len(page.RecordIds) > maxRequests-len(p.incoming) {
			return wire.Limit
		}
		for _, id := range page.RecordIds {
			p.incoming = append(p.incoming, ID(id))
		}
		if !page.GetMore() {
			p.mu.Lock()
			defer p.mu.Unlock()
			for _, id := range p.incoming {
				if _, ok := p.queued[id]; ok || p.sending != nil && *p.sending == id {
					continue
				}
				if len(p.replies) == maxRequests {
					return wire.Limit
				}
				p.queued[id] = false
				p.replies = append(p.replies, id)
			}
			p.incoming = nil
		}
	default:
		return p.queueControl(packet)
	}
	return nil
}

func (p *peer) signal(signal pb.Signal) error {
	return p.Send(&pb.Packet{Body: &pb.Packet_Signal{Signal: signal}})
}

func (p *peer) sendRecord(id ID, payloadOnly bool) error {
	return p.SendRecord(func() (*pb.Record, error) {
		r, err := p.owner.db.Get(p.ctx, id)
		if payloadOnly && errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if r.Kind < store.Item || payloadOnly && r.State != store.Present {
			return nil, nil
		}
		// Headers preserve log continuity. Resolve the audience for every
		// transfer, including repairs and explicit requests for old payloads.
		if r.Kind == store.Item && !p.owner.visibleTo(p.Peer, r) {
			if payloadOnly {
				return nil, nil
			}
			r.Payload = nil
		}
		return &pb.Record{Header: r.Header, Signature: r.Signature, Payload: r.Payload}, nil
	})
}
