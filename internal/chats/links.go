package chats

import (
	"maps"
	"slices"

	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

// Only the verified mapping is persisted. Proofs are rebuilt in memory
// over the next shared primary session. Callers hold the catalog mutex.
type links map[string]*pb.DeviceLink

func (s *Server) sharedLinks(svc *service, c location, chat node.ID) []*pb.DeviceLink {
	parent, grouped, _ := s.primary.PairContext()
	if !grouped {
		return nil
	}
	primary, member := s.primary.DeviceID(), svc.app.DeviceID()
	key := deviceString(member)
	if svc.proofs == nil {
		svc.proofs = make(links)
	}
	if svc.proofs[key] == nil {
		a, err := s.primary.Node().SignAssociation(parent, chat, primary, member)
		if err != nil {
			return nil
		}
		b, err := svc.app.Node().SignAssociation(parent, chat, primary, member)
		if err != nil {
			return nil
		}
		svc.proofs[key] = &pb.DeviceLink{Member: member[:], Primary: primary[:], PrimarySignature: a, MemberSignature: b}
	}
	out := []*pb.DeviceLink{svc.proofs[key]}
	for id, proof := range svc.proofs {
		paired := deviceString(node.ID(proof.Primary))
		if id != key && c.Peers[id] == paired && current(s.primary.Node(), paired) && current(svc.app.Node(), id) {
			out = append(out, proof)
			if len(out) == wire.MaxDevices {
				break
			}
		}
	}
	return out
}

func (s *Server) learnLinks(svc *service, c *location, chat node.ID, proofs []*pb.DeviceLink) bool {
	parent, grouped, _ := s.primary.PairContext()
	if !grouped {
		return false
	}
	if svc.proofs == nil {
		svc.proofs = make(links)
	}
	updated := false
	for _, p := range proofs {
		primary, member := node.ID(p.Primary), node.ID(p.Member)
		if primary == s.primary.DeviceID() || member == svc.app.DeviceID() {
			continue
		}
		key, paired := deviceString(member), deviceString(primary)
		if svc.proofs[key] != nil && c.Peers[key] == paired {
			continue
		}
		if old, exists := c.Peers[key]; exists && old != paired {
			continue
		}
		hash := record.Association(parent, chat, primary, member)
		if !s.primary.Node().VerifyAssociation(primary, hash, p.PrimarySignature) || !svc.app.Node().VerifyAssociation(member, hash, p.MemberSignature) {
			continue
		}
		svc.proofs[key] = p
		if c.Peers[key] == paired {
			continue
		}
		if !updated {
			c.Peers = maps.Clone(c.Peers)
		}
		c.Peers[key] = paired
		c.Invites = slices.DeleteFunc(slices.Clone(c.Invites), func(id string) bool { return id == paired })
		updated = true
	}
	return updated
}
