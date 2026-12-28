package syncer

import (
	"context"

	"github.com/kitehop-app/kitehop/internal/store"
)

func (s *Syncer) visibleTo(peer ID, r store.Record) bool {
	allowed := s.Links.HistoryFilter(peer)
	return allowed == nil || allowed(r.Header)
}
func (s *Syncer) fileVisible(ctx context.Context, peer, id ID) bool {
	allowed := s.Links.HistoryFilter(peer)
	if allowed == nil {
		return true
	}
	r, err := s.db.Get(ctx, id)
	return err == nil && r.Kind == store.Item && allowed(r.Header)
}
