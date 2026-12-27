package node

import (
	"context"

	"github.com/kitehop-app/kitehop/internal/relay"
)

// Relay returns only currently connected, compatible peer IDs and metadata.
// Like other node operations, Bind the request before checking local identity.
func (n *Node) Relay(ctx context.Context) ([]ID, []relay.Offer, error) {
	r, err := n.acquire(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer r.wg.Done()
	return r.relay.Peers(), r.relay.Pending(), nil
}

// SendRelay has no disk or chat fallback. Retirement closes the hub before
// waiting for this operation, so blocked sends cannot pin an old identity.
func (n *Node) SendRelay(ctx context.Context, peer ID, kind relay.Kind, data []byte) error {
	r, err := n.acquire(ctx)
	if err != nil {
		return err
	}
	defer r.wg.Done()
	return r.relay.Send(ctx, peer, kind, data)
}

func (n *Node) TakeRelay(ctx context.Context, id [16]byte) (relay.Payload, error) {
	r, err := n.acquire(ctx)
	if err != nil {
		return relay.Payload{}, err
	}
	defer r.wg.Done()
	if err := ctx.Err(); err != nil {
		return relay.Payload{}, err
	}
	return r.relay.Take(id)
}

func (n *Node) DismissRelay(ctx context.Context, id [16]byte) error {
	r, err := n.acquire(ctx)
	if err != nil {
		return err
	}
	defer r.wg.Done()
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.relay.Dismiss(id)
}
