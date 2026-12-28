package link

import (
	"slices"

	"github.com/kitehop-app/kitehop/internal/members"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

// Each new item attests to exactly which restricted grants the writer
// had learned about. Offline messages never inherit a later grant.
func (m *Manager) Admissions() [][]byte {
	d := m.snapshot()
	if len(d.boundaries) == 0 {
		return nil
	}
	survives := members.Survives(d.removes, d.Ever)
	var out [][]byte
	for _, id := range sortedIDs(d.boundaries) {
		if survives(d.boundaries[id]) && d.Reachable[d.boundaries[id].Author] && d.Reachable[d.boundaries[id].Target] {
			out = append(out, id[:])
		}
	}
	return out
}

// HistoryFilter returns nil when the unrestricted graph already reaches
// the recipient. Otherwise there must be a surviving path from the root
// using ordinary edges plus grants present in the signed item header.
// A downstream "all" can therefore share at most its sponsor's history.
func (m *Manager) HistoryFilter(peer ID) func([]byte) bool {
	d := m.snapshot()
	if d.fullHistory[peer] || len(d.boundaries) == 0 {
		return nil
	}
	root := m.cfg.RootID
	return func(raw []byte) bool {
		var header pb.Header
		if proto.Unmarshal(raw, &header) != nil {
			return false
		}
		if header.GetKind() != pb.Kind_KIND_ITEM {
			return true
		}
		if len(header.Admissions) == 0 {
			return false
		}
		allowed := slices.Clone(d.ordinary)
		for _, id := range header.Admissions {
			if len(id) != 32 {
				return false
			}
			if edge, ok := d.boundaries[ID(id)]; ok {
				allowed = append(allowed, edge)
			}
		}
		return members.Visible(root, allowed, d.removes, d.Ever)[peer]
	}
}
