package api

import (
	"context"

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
