package transfer

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/kitehop-app/kitehop/internal/manifest"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

// Next reserves the remaining bytes before releasing the scheduler lock.
// Existing partial downloads have priority over starting another file.
func (m *Manager) Next(ctx context.Context, peer ID) (*pb.FileRequest, error) {
	m.signals.Lock()
	anyFiles := m.peers[peer] != nil && len(m.peers[peer].files) > 0
	m.signals.Unlock()
	if !anyFiles {
		return nil, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	members := m.members()
	if !members.Current[m.self] || !members.Current[peer] {
		return nil, nil
	}
	rows, used, err := m.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	// Peer publishes replacement snapshots. Only Reply, serialized by mu,
	// can remove a file from an existing report.
	m.signals.Lock()
	reports := maps.Clone(m.peers)
	m.signals.Unlock()
	for id, r := range reports {
		if !members.Current[id] {
			delete(reports, id)
			continue
		}
		select {
		case <-r.live:
			delete(reports, id)
		default:
		}
	}
	report := reports[peer]
	if report == nil {
		return nil, nil
	}
	var reserved uint64
	rows = slices.DeleteFunc(rows, func(f store.FileState) bool {
		if f.Cleared || f.Complete || !members.Reachable[f.Author] {
			return true
		}
		if m.pending[f.ID].req != nil {
			reserved += f.Size - f.Saved
			return true
		}
		return false
	})
	slices.SortStableFunc(rows, func(a, b store.FileState) int {
		if m.manual[a.ID] != m.manual[b.ID] {
			if m.manual[a.ID] {
				return -1
			}
			return 1
		}
		if a.Saved > b.Saved {
			return -1
		}
		if a.Saved < b.Saved {
			return 1
		}
		return compare(a.ID, b.ID)
	})
	for _, f := range rows {
		id := f.ID
		if m.paused[id] == "failed" || m.paused[id] == "space" {
			continue
		}
		// All connections walk the same priority order. Protect work that
		// has started (or the user chose) wherever its source happens to be.
		priority := m.manual[id] || f.Saved != 0
		offered := report.files[id]
		if !offered && (!priority || !available(reports, id)) {
			continue
		}
		needed := uint64(0)
		if f.HasManifest {
			needed = f.Size - f.Saved
		}
		if !m.manual[id] {
			if f.HasManifest && f.Size > AutoLimit {
				continue
			}
			if used+needed > Limit {
				m.pause(id, "limit")
				continue
			}
		}
		// Skip items that cannot fit even on their own. A genuine disk
		// shortage needs a user retry, a competing reservation does not.
		if err := m.db.CheckFileSpace(needed); err != nil {
			if !errors.Is(err, store.ErrFileSpace) {
				return nil, err
			}
			m.pause(id, "space")
			continue
		}
		err := m.db.CheckFileSpace(reserved + needed)
		if err != nil && !errors.Is(err, store.ErrFileSpace) {
			return nil, err
		}
		over := !m.manual[id] && used+needed+reserved > Limit
		if err != nil || over {
			if priority {
				// An earlier reservation is temporary. Do not let a later
				// item consume these bytes while we wait for it to settle.
				return nil, nil
			}
			if over {
				m.pause(id, "limit")
			}
			continue
		}
		if !offered {
			reserved += needed
			continue
		}
		req := &pb.FileRequest{RecordId: id[:]}
		if f.HasManifest {
			req.BlockIndex = &f.Next
		}
		delete(m.paused, id)
		m.pending[id] = flight{author: f.Author, report: report, peer: peer, req: req}
		m.Changed(id)
		return req, nil
	}
	return nil, nil
}

func (m *Manager) Release(peer ID, req *pb.FileRequest) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := ID(req.RecordId)
	if f := m.pending[id]; f.peer == peer && f.req == req {
		delete(m.pending, id)
		m.Changed(id)
	}
}

func (m *Manager) Reply(ctx context.Context, peer ID, req *pb.FileRequest, p *pb.Packet) error {
	id := ID(req.RecordId)
	m.mu.Lock()
	defer m.mu.Unlock()
	f := m.pending[id]
	if f.peer != peer || f.req != req {
		return nil
	}
	delete(m.pending, id)
	defer m.Changed(id)
	members := m.members()
	if !members.Current[peer] || !members.Current[m.self] {
		return wire.Membership
	}
	if !members.Reachable[f.author] {
		return nil
	}
	var err error
	switch b := p.GetBody().(type) {
	case *pb.Packet_Signal:
		if b.Signal != pb.Signal_SIGNAL_UNAVAILABLE {
			return wire.Protocol
		}
	case *pb.Packet_FileManifest:
		if req.BlockIndex != nil {
			return wire.Protocol
		}
		err = m.db.SaveFileManifest(ctx, id, b.FileManifest)
	case *pb.Packet_FileBlock:
		if req.BlockIndex == nil {
			return wire.Protocol
		}
		err = m.db.SaveFileBlock(ctx, id, *req.BlockIndex, b.FileBlock)
	default:
		return wire.Protocol
	}
	invalid := errors.Is(err, manifest.ErrBlock) || errors.Is(err, manifest.ErrMalformed) || errors.Is(err, manifest.ErrHash) || errors.Is(err, manifest.ErrLimit)
	if invalid || p.GetSignal() == pb.Signal_SIGNAL_UNAVAILABLE {
		// Don't busy-loop on a stale or broken source. A fresh report can
		// reinstate it, and other devices can serve the missing part now.
		m.signals.Lock()
		if m.peers[peer] == f.report {
			delete(f.report.files, id)
		}
		m.signals.Unlock()
		if invalid {
			return wire.FileFailed
		}
		return nil
	}
	switch {
	case err == nil, errors.Is(err, store.ErrFileUnavailable):
		return nil
	case errors.Is(err, store.ErrFileSpace):
		m.pause(id, "space")
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	default:
		m.pause(id, "failed")
		return err
	}
}

func (m *Manager) Serve(ctx context.Context, peer ID, req *pb.FileRequest) (*pb.Packet, error) {
	if len(req.GetRecordId()) != 32 {
		return nil, wire.Protocol
	}
	id := ID(req.RecordId)
	members := m.members()
	if !members.Current[m.self] || !members.Current[peer] {
		return nil, wire.Membership
	}
	f, err := m.db.FileState(ctx, id)
	if err == nil && f.Complete && members.Reachable[f.Author] {
		if req.BlockIndex != nil && uint64(*req.BlockIndex)*manifest.BlockSize >= f.Size {
			return nil, wire.Protocol
		}
		data, err := m.db.FilePart(ctx, id, req.BlockIndex)
		if err == nil {
			if req.BlockIndex == nil {
				return &pb.Packet{Body: &pb.Packet_FileManifest{FileManifest: data}}, nil
			}
			return &pb.Packet{Body: &pb.Packet_FileBlock{FileBlock: data}}, nil
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return &pb.Packet{Body: &pb.Packet_Signal{Signal: pb.Signal_SIGNAL_UNAVAILABLE}}, nil
}

func available(reports map[ID]*source, id ID) bool {
	for _, r := range reports {
		if r.files[id] {
			return true
		}
	}
	return false
}
