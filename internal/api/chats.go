package api

import (
	"context"

	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/record"
)

// Initialize starts a new conversation using the same name as /add.
func (s *Server) Initialize(ctx context.Context) error {
	_, err := s.n.CreateGroup(ctx, s.hostname)
	return err
}

func (s *Server) DeviceID() [32]byte { return s.n.ID() }

// PairContext identifies an existing membership or an unfinished admission.
// A removed device also counts until it is re-paired in its original slot.
func (s *Server) PairContext() (binding [32]byte, grouped, pending bool) {
	if g, ok := s.n.Group(); ok {
		return record.PairContext(g.ID, g.RootID), true, false
	}
	if p, ok := s.n.Pending(); ok {
		return p.Context, false, true
	}
	return binding, false, false
}

// Notify requests a fresh installation-level snapshot without forwarding
// another conversation's messages, peer information, or prompts.
func (s *Server) Notify(kind string) { s.events.notify(Event{Type: kind}) }

// Node exposes this service to trusted in-process adapters only.
func (s *Server) Node() *node.Node                  { return s.n }
func (s *Server) Subscribe() (<-chan Event, func()) { return s.events.subscribe() }

type labelsKey struct{}
type Labels struct {
	Aliases map[string]string
	// Independent signing identity to the corresponding paired device.
	Devices map[string]string
}

func WithLabels(ctx context.Context, l Labels) context.Context {
	return context.WithValue(ctx, labelsKey{}, l)
}
func (l Labels) apply(d *Device) {
	d.PrimaryID = l.Devices[d.ID]
	if d.PrimaryID == "" {
		return
	}
	d.OriginalName = d.Name
	if alias := l.Aliases[d.PrimaryID]; alias != "" {
		d.Name = alias
	}
}

// Revision is scoped to this service lifetime. A native foreground view
// can refresh on out-of-order arrivals even if the last item is identical.
func (s *Server) Revision() uint64 {
	s.events.mu.Lock()
	defer s.events.mu.Unlock()
	return s.events.revision
}
