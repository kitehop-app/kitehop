package node

import (
	"context"
	"net"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

func (n *Node) PublicKey() []byte {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if k := n.h.Key(); k != nil {
		return k.SPKI()
	}
	return nil
}

func (n *Node) Grant(ctx context.Context, binding ID, spki []byte, name string) (home.Group, []*pb.Record, error) {
	r, err := n.acquire(ctx)
	if err != nil {
		return home.Group{}, nil, err
	}
	defer r.wg.Done()
	g, ok := r.home.Group()
	if !ok || record.PairContext(g.ID, g.RootID) != binding {
		return home.Group{}, nil, wire.Membership
	}
	rows, err := r.links.Grant(ctx, spki, name)
	return g, rows, err
}

// AcceptGrant only installs verified device records in a fresh secondary
// slot. A retry after a crash can resume the exact same enrollment.
func (n *Node) AcceptGrant(ctx context.Context, source ID, g home.Group, addr string, rows []*pb.Record) error {
	set, err := link.VerifyDevices(g.ID, g.RootID, rows)
	if err != nil {
		return err
	}
	return n.change(ctx, addr, func(ctx context.Context) error {
		return n.h.AcceptInvitation(ctx, g, source, set)
	})
}

func (n *Node) SignAssociation(primaryChat, chat, primary, member ID) ([]byte, error) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if n.network.Err() != nil {
		return nil, home.ErrState
	}
	k := n.h.Key()
	g, ok := n.h.Group()
	if !ok && k != nil && k.ID() == member && primary != member {
		return k.SignAssociation(primaryChat, chat, primary, member)
	}
	if !ok || k == nil {
		return nil, wire.Membership
	}
	b := record.PairContext(g.ID, g.RootID)
	if !(k.ID() == primary && b == primaryChat || k.ID() == member && b == chat) {
		return nil, wire.Membership
	}
	return k.SignAssociation(primaryChat, chat, primary, member)
}

func (n *Node) SignDeparture(binding ID, dissolve bool) ([]byte, error) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if n.network.Err() != nil {
		return nil, net.ErrClosed
	}
	k := n.h.Key()
	g, ok := n.h.Group()
	if k == nil || !ok || record.PairContext(g.ID, g.RootID) != binding {
		return nil, wire.Membership
	}
	return k.SignDeparture(binding, dissolve)
}

func (n *Node) VerifyAssociation(id, hash ID, sig []byte) bool {
	r, err := n.acquireRead(context.Background())
	if err != nil {
		return false
	}
	defer r.readers.Done()
	return r.links.Members().Current[id] && record.VerifyAssociation(r.links.AuthorKey(id), hash, sig)
}
