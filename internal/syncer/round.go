package syncer

import (
	"bytes"
	"crypto/sha256"
	"maps"
	"slices"

	"github.com/kitehop-app/kitehop/internal/logset"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

type logID = [16]byte
type table map[logID]logset.Summary

var emptyDigest = sha256.Sum256(nil)

func (t table) get(id logID) logset.Summary {
	if s, ok := t[id]; ok {
		return s
	}
	return logset.Summary{Digest: emptyDigest}
}

func (t table) differences(other table) []logID {
	var ids []logID
	for id, s := range t {
		if s.Digest != other.get(id).Digest {
			ids = append(ids, id)
		}
	}
	for id := range other {
		if _, ok := t[id]; !ok {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, compareLogs)
	return ids
}

func compareLogs(a, b logID) int { return bytes.Compare(a[:], b[:]) }

func (p *peer) nextRepair(packet *pb.Packet, remaining []logID) bool {
	if len(remaining) == 0 {
		return p.nextRound(packet)
	}
	page := packet.GetIds()
	return page.GetPurpose() == pb.IdPurpose_IDS_LOG && logID(page.LogId) == remaining[0]
}

func (p *peer) round() error {
	x, err := p.owner.db.Inventory(p.ctx)
	if err != nil {
		return err
	}
	hash := x.Hash
	var remote ID
	if !p.Client {
		remote = ID(p.pop().GetInventoryHash())
	}
	var receiveHash accept
	if p.Client {
		receiveHash = func(packet *pb.Packet) (bool, error) {
			if packet.GetInventoryHash() == nil {
				return false, wire.Protocol
			}
			remote = ID(packet.GetInventoryHash())
			return true, nil
		}
	}
	err = p.exchange(func() error {
		return p.Send(&pb.Packet{Body: &pb.Packet_InventoryHash{InventoryHash: hash[:]}})
	}, receiveHash, nil, func(packet *pb.Packet) bool {
		if hash == remote {
			return p.nextRound(packet)
		}
		return packet.GetLogs() != nil
	})
	if err != nil || hash == remote {
		return err
	}
	local := table(x.Summaries())
	keys := slices.SortedFunc(maps.Keys(local), compareLogs)
	other, diff, err := p.logs(local, keys, &remote)
	if err != nil {
		return err
	}
	if err := p.tails(x, local, diff, other); err != nil {
		return err
	}
	// The tail exchange changes both snapshots, including logs that gained
	// their first record. Only compare the originally differing logs again.
	x, err = p.owner.db.Inventory(p.ctx)
	if err != nil {
		return err
	}
	other, repairs, err := p.logs(x.Summaries(), diff, nil)
	if err != nil {
		return err
	}
	for i, id := range repairs {
		log, err := x.Log(p.ctx, id)
		if err != nil {
			return err
		}
		if err := p.repair(id, log.Positions, other[id].Digest, repairs[i+1:]); err != nil {
			return err
		}
	}
	return nil
}

// The first table is committed by hash. The second is committed to an exact
// sequence of log IDs, including explicit empty entries for absent logs.
func (p *peer) logs(local table, keys []logID, hash *ID) (table, []logID, error) {
	other := make(table)
	var diff []logID
	err := p.exchange(func() error {
		return pages(len(keys), func(start, end int, more bool) error {
			page := &pb.LogPage{More: &more}
			for _, id := range keys[start:end] {
				s := local.get(id)
				page.Entries = append(page.Entries, &pb.LogEntry{LogId: id[:], Contiguous: proto.Int64(s.Contiguous), Digest: s.Digest[:]})
			}
			return p.Send(&pb.Packet{Body: &pb.Packet_Logs{Logs: page}})
		})
	}, func(packet *pb.Packet) (bool, error) {
		page := packet.GetLogs()
		if page == nil {
			return false, wire.Protocol
		}
		for _, entry := range page.Entries {
			id := logID(entry.LogId)
			s := logset.Summary{Contiguous: entry.GetContiguous(), Digest: ID(entry.Digest)}
			if s.Digest == emptyDigest && (hash != nil || s.Contiguous != 0) {
				return false, wire.Protocol
			}
			if hash == nil && (len(other) >= len(keys) || id != keys[len(other)]) {
				return false, wire.Protocol
			}
			if hash == nil && s.Digest != local.get(id).Digest {
				diff = append(diff, id)
			}
			other[id] = s
		}
		if page.GetMore() {
			return false, nil
		}
		if hash != nil && logset.InventoryHash(other) != *hash || hash == nil && len(other) != len(keys) {
			return false, wire.Protocol
		}
		return true, nil
	}, nil, func(packet *pb.Packet) bool {
		if hash != nil {
			return packet.GetSignal() == pb.Signal_SIGNAL_END
		}
		return p.nextRepair(packet, diff)
	})
	if err == nil && hash != nil {
		diff = local.differences(other)
	}
	return other, diff, err
}

func end(packet *pb.Packet) (bool, error) {
	if packet.GetSignal() != pb.Signal_SIGNAL_END {
		return false, wire.Protocol
	}
	return true, nil
}

func (p *peer) tails(x store.Inventory, local table, diff []logID, other table) error {
	prefix := make(map[logID]int64, len(diff))
	for _, id := range diff {
		prefix[id] = local[id].Contiguous
	}
	seen := make(map[ID]bool)
	return p.exchange(func() error {
		for _, id := range diff {
			log, err := x.Log(p.ctx, id)
			if err != nil {
				return err
			}
			for _, pos := range log.After(other[id].Contiguous) {
				if err := p.sendRecord(pos.ID, false); err != nil {
					return err
				}
			}
		}
		return p.signal(pb.Signal_SIGNAL_END)
	}, end, func(r store.Record) bool {
		k, ok := prefix[r.LogID]
		if !ok || r.Seq <= k || seen[r.ID] {
			return false
		}
		seen[r.ID] = true
		return true
	}, func(packet *pb.Packet) bool { return packet.GetLogs() != nil })
}

func (p *peer) repair(id logID, positions []store.Position, digest ID, remaining []logID) error {
	local := make([]ID, len(positions))
	for i, pos := range positions {
		local[i] = pos.ID
	}
	h := sha256.New()
	remote := make(map[ID]bool)
	err := p.exchange(func() error { return p.sendIDs(pb.IdPurpose_IDS_LOG, id[:], local) }, func(packet *pb.Packet) (bool, error) {
		page := packet.GetIds()
		if page.GetPurpose() != pb.IdPurpose_IDS_LOG || logID(page.LogId) != id {
			return false, wire.Protocol
		}
		for _, raw := range page.RecordIds {
			h.Write(raw)
			remote[ID(raw)] = true
		}
		if page.GetMore() {
			return false, nil
		}
		if ID(h.Sum(nil)) != digest {
			return false, wire.Protocol
		}
		return true, nil
	}, nil, func(packet *pb.Packet) bool { return packet.GetSignal() == pb.Signal_SIGNAL_END })
	if err != nil {
		return err
	}
	// Keep each direction's missing IDs, preserving local send order.
	out := local[:0]
	for _, item := range local {
		if remote[item] {
			delete(remote, item)
		} else {
			out = append(out, item)
		}
	}
	return p.exchange(func() error {
		for _, item := range out {
			if err := p.sendRecord(item, false); err != nil {
				return err
			}
		}
		return p.signal(pb.Signal_SIGNAL_END)
	}, end, func(r store.Record) bool {
		if !remote[r.ID] {
			return false
		}
		delete(remote, r.ID)
		return true
	}, func(packet *pb.Packet) bool { return p.nextRepair(packet, remaining) })
}

func pages(n int, send func(start, end int, more bool) error) error {
	for start := 0; ; start += wire.MaxEntries {
		end := min(n, start+wire.MaxEntries)
		if err := send(start, end, end < n); err != nil || end == n {
			return err
		}
	}
}

func (p *peer) sendIDs(purpose pb.IdPurpose, log []byte, ids []ID) error {
	return pages(len(ids), func(start, end int, more bool) error {
		page := &pb.IdPage{Purpose: purpose.Enum(), LogId: log, More: &more}
		for i := start; i < end; i++ {
			page.RecordIds = append(page.RecordIds, ids[i][:])
		}
		return p.Send(&pb.Packet{Body: &pb.Packet_Ids{Ids: page}})
	})
}
