package chats

import (
	"encoding/hex"
	"slices"
	"time"

	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/record"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

// The primary TLS connection already proves possession of the paired
// identity. Require proof of the exact secondary key before creating a
// slot, pinning any mapping, or accepting a membership response.
func (s *Server) prove(n *node.Node, p *pb.ChatControl) bool {
	root, grouped, _ := s.primary.PairContext()
	if !grouped {
		return false
	}
	p.Spki = n.PublicKey()
	var err error
	p.MemberProof, err = n.SignAssociation(root, node.ID(p.Binding), s.primary.DeviceID(), node.ID(p.Sender))
	return err == nil
}

func (s *Server) proved(peer string, p *pb.ChatControl) bool {
	root, grouped, _ := s.primary.PairContext()
	parent, err := hex.DecodeString(peer)
	if !grouped || err != nil || len(parent) != 32 {
		return false
	}
	id, err := record.DeviceID(p.Spki)
	if err != nil || id != node.ID(p.Sender) || id == node.ID(parent) {
		return false
	}
	hash := record.Association(root, node.ID(p.Binding), node.ID(parent), id)
	return record.VerifyAssociation(p.Spki, hash, p.MemberProof)
}

// Rotate each class separately so a congested link cannot starve a late
// invitation behind a large number of address refreshes.
func ordered(messages []*pb.ChatControl, round int) []*pb.ChatControl {
	var offers, updates []*pb.ChatControl
	for _, msg := range messages {
		if msg.Step == pb.ChatControl_OFFER || msg.Step == pb.ChatControl_ACCEPT {
			offers = append(offers, msg)
		} else {
			updates = append(updates, msg)
		}
	}
	out := messages[:0]
	for _, list := range [][]*pb.ChatControl{offers, updates} {
		if len(list) > 0 {
			at := round % len(list)
			out = append(out, list[at:]...)
			out = append(out, list[:at]...)
		}
	}
	return out
}

func (s *Server) roomForOffer(peer string) bool {
	var total, same int
	for _, c := range s.catalog.Entries {
		if c.Incoming != nil {
			total++
			if c.Incoming.Peer == peer {
				same++
			}
		}
	}
	return total < 12 && same < 4 && len(s.catalog.Entries) < 64
}

// A disconnected recipient cannot know whether its ACCEPT has committed
// remotely. Keep its key until the authenticated issuer explicitly releases
// it, or either identity has been revoked. Never infer cancellation from age.
func (s *Server) reconcileInvitations() {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			s.reconcile()
		}
	}
}

func withdrawn(n *node.Node, device string) bool {
	return removedFrom(n.Devices(), device)
}

func removedFrom(devices []link.Device, device string) bool {
	for _, d := range devices {
		if deviceString(d.ID) == device {
			return d.Removed
		}
	}
	return false
}

// Use one membership snapshot. An old removed key is not a revocation
// if the same paired device also has a current identity in this chat.
func canceled(c location, devices []link.Device, peer string) bool {
	removed := false
	for _, d := range devices {
		if c.Peers[deviceString(d.ID)] != peer {
			continue
		}
		if d.Current && !d.Removed {
			return false
		}
		removed = removed || d.Removed
	}
	return removed
}

// Derive the same pending list for reads, edits and durable cleanup.
// Only explicit removals count: a transiently missing device is not revoked.
func pendingInvites(c location, owner, local string, primary, members []link.Device) []string {
	if c.Owner != owner || removedFrom(primary, owner) || removedFrom(members, local) {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(c.Invites), func(peer string) bool {
		return removedFrom(primary, peer) || canceled(c, members, peer)
	})
}

func (s *Server) reconcile() {
	if !s.beginControl() {
		return
	}
	defer s.endControl()
	if !s.edit.TryLock() {
		return
	}
	defer s.edit.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	owner := deviceString(s.primary.DeviceID())
	primary := s.primary.Node().Devices()
	for i := len(s.catalog.Entries) - 1; i > 0; i-- {
		c := s.catalog.Entries[i]
		if c.Incoming != nil {
			if c.Owner != owner || removedFrom(primary, c.Incoming.Peer) || removedFrom(primary, owner) {
				_, _ = s.drop(s.ctx, i)
			}
			continue
		}
		if len(c.Invites) == 0 {
			continue
		}
		n := s.active[c.ID].app.Node()
		pending := pendingInvites(c, owner, deviceString(n.ID()), primary, n.Devices())
		if len(pending) != len(c.Invites) {
			c.Invites = pending
			_, _ = s.update(s.ctx, i, c)
		}
	}
}
