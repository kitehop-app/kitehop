package pair

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"sync"
	"time"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

const (
	window           = 5 * time.Minute
	maxAttempts      = 3
	queriesPerMinute = 8
)

// Use one Server per home, shared by all listeners and both handlers.
type Server struct {
	h       *home.Home
	ui      OldUI
	mu      sync.Mutex
	until   time.Time
	used    int
	future  bool
	active  *attempt
	queries []time.Time
}

type attempt struct {
	future    bool
	cancel    context.CancelCauseFunc
	key       home.Attempt
	nonceSent bool
	committed bool
}

func NewServer(h *home.Home, ui OldUI) *Server { return &Server{h: h, ui: ui} }

func (o *Server) OpenWindow(ctx context.Context) error { return o.OpenWithHistory(ctx, false) }

func (o *Server) OpenWithHistory(ctx context.Context, future bool) error {
	cfg := o.h.Config()
	if cfg.Store == nil || o.ui == nil {
		return wire.Membership
	}
	rows, err := cfg.Store.Devices(ctx)
	if err != nil {
		return err
	}
	d, err := link.StoredDevices(cfg.GroupID, cfg.RootID, rows)
	if err != nil {
		return err
	}
	if !d.Members.Current[cfg.Key.ID()] {
		return wire.Membership
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.active != nil || time.Now().Before(o.until) {
		return wire.Busy
	}
	o.until, o.used, o.future = time.Now().Add(window), 0, future
	return nil
}

func (o *Server) CloseWindow() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.until = time.Time{}
	if o.active != nil && !o.active.committed {
		o.active.cancel(wire.PairFailed)
	}
}

func (o *Server) begin(ctx context.Context) (context.Context, *attempt, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.active != nil || o.used >= maxAttempts || !time.Now().Before(o.until) {
		return nil, nil, wire.Busy
	}
	ctx, stop := context.WithDeadlineCause(ctx, o.until, wire.Timeout)
	ctx, cancel := context.WithCancelCause(ctx)
	o.active = &attempt{future: o.future, cancel: func(err error) { cancel(err); stop() }}
	return ctx, o.active, nil
}

func (o *Server) finish(a *attempt) {
	a.cancel(nil)
	if a.nonceSent && !a.committed {
		o.ui.Result(Outcome{Status: DoNotConfirm})
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if a.committed || o.used == maxAttempts {
		o.until = time.Time{}
	}
	o.active = nil
}

// Pair is the inbound link handler. The deadline stops applying only once
// the addition and its exact result have committed together.
func (o *Server) Pair(parent context.Context, s *link.Session) error {
	if s.Client {
		return wire.Protocol
	}
	ctx, a, err := o.begin(parent)
	if err != nil {
		return err
	}
	defer o.finish(a)
	if a.future && !s.SupportsHistory {
		return wire.Protocol
	}
	g, ok := o.h.Group()
	if !ok {
		return wire.Membership
	}
	binding := record.PairContext(g.ID, g.RootID)
	key := o.h.Key()
	t, err := record.NewPairing(key.SPKI(), s.PeerSPKI, binding, s.PairExporter)
	if err != nil {
		return wire.PairFailed
	}
	if err := s.Send(&pb.Packet{Body: &pb.Packet_PairCtx{PairCtx: binding[:]}}); err != nil {
		return err
	}
	p, err := receive(ctx, s)
	if err != nil {
		return err
	}
	if p.GetPairCommit() == nil {
		return wire.Protocol
	}
	var oldNonce [32]byte
	rand.Read(oldNonce[:])
	o.mu.Lock()
	if err := context.Cause(ctx); err != nil {
		o.mu.Unlock()
		return err
	}
	a.key = home.Attempt{OldID: key.ID(), NewID: s.Peer, Commitment: [32]byte(p.GetPairCommit())}
	o.used++ // Even an interrupted write consumes a slot.
	o.mu.Unlock()
	if err := s.Send(nonce(oldNonce)); err != nil {
		return err
	}
	a.nonceSent = true
	p, err = receive(ctx, s)
	if err != nil {
		return err
	}
	if p.GetPairNonce() == nil {
		return wire.Protocol
	}
	newNonce := [32]byte(p.GetPairNonce())
	if !t.VerifyCommitment(newNonce, a.key.Commitment[:]) {
		return wire.PairFailed
	}
	if err := o.h.Remember(ctx, g, a.key); err != nil {
		return failure(err)
	}
	entered, err := prompt(ctx, s, o.ui.Input)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(entered), []byte(t.Code(newNonce, oldNonce))) != 1 {
		return wire.PairFailed
	}
	// Never send a match on the strength of a callback returning alone.
	// The service may already be shutting down before this link is canceled.
	displayErr := o.ui.Matched(ctx)
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if displayErr != nil {
		return wire.PairFailed
	}
	handler, supports := o.ui.(interface{ CanRestore() bool })
	canRestore := supports && handler.CanRestore()
	matched := &pb.PairMatched{CanRestore: canRestore}
	if err := s.Send(&pb.Packet{Body: &pb.Packet_PairMatched{PairMatched: matched}}); err != nil {
		return err
	}
	p, err = receive(ctx, s)
	if err != nil {
		return err
	}
	name := p.GetPairConfirm()
	if name == "" || (p.GetRequestRestore() && !canRestore) {
		return wire.Protocol
	}
	if err := o.h.Commit(ctx, s, a.key, name, a.future); err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		return failure(err)
	}
	o.mu.Lock()
	a.committed = true
	o.until = time.Time{}
	o.mu.Unlock()
	out := Outcome{Status: Added, Name: name}
	if p.GetRequestRestore() {
		out.Restore, out.Inviter, out.AddedID = true, a.key.OldID, a.key.NewID
	}
	o.ui.Result(out)
	return o.answer(parent, s, a.key)
}

func (o *Server) allowQuery() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := time.Now()
	for len(o.queries) > 0 && now.Sub(o.queries[0]) >= time.Minute {
		o.queries = o.queries[1:]
	}
	if len(o.queries) >= queriesPerMinute {
		return false
	}
	o.queries = append(o.queries, now)
	return true
}

// Result is independent of the window and never creates an addition.
func (o *Server) Result(ctx context.Context, s *link.Session) error {
	if s.Client {
		return wire.Protocol
	}
	if !o.allowQuery() {
		return wire.Busy
	}
	p, err := receive(ctx, s)
	if err != nil {
		return err
	}
	if p.GetPairQuery() == nil {
		return wire.Protocol
	}
	a := home.Attempt{OldID: o.h.Key().ID(), NewID: s.Peer, Commitment: [32]byte(p.GetPairQuery())}
	return o.answer(ctx, s, a)
}

func (o *Server) answer(ctx context.Context, s *link.Session, a home.Attempt) error {
	// Do not allow a commitment to become active between the busy check
	// and the durable snapshot, or keep admission locked across network I/O.
	o.mu.Lock()
	if o.active != nil && !o.active.committed && o.active.key.Matches(a) {
		o.mu.Unlock()
		return wire.Busy
	}
	status, set, err := o.h.Lookup(ctx, a)
	o.mu.Unlock()
	if err != nil {
		return failure(err)
	}
	r := &pb.PairResult{Status: &status}
	if status == pb.PairStatus_PAIR_COMMITTED {
		// Lookup verified a nonempty set against one group in the transaction.
		var header pb.Header
		if err := proto.Unmarshal(set.Rows[0].Header, &header); err != nil {
			return wire.PairFailed
		}
		r.GroupId = header.GroupId
	} else if s.Purpose == wire.Pair {
		return wire.Membership
	}
	if err := s.Send(&pb.Packet{Body: &pb.Packet_PairResult{PairResult: r}}); err != nil {
		return err
	}
	if set != nil {
		for _, page := range set.Pages() {
			select {
			case <-s.Events:
				return wire.Protocol
			default:
			}
			if err := s.Send(page); err != nil {
				return err
			}
		}
	}
	return nil
}
