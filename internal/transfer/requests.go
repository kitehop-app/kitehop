package transfer

import (
	"context"
	"errors"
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
	report := m.peers[peer]
	count := 0
	if report != nil {
		count = len(report.files)
	}
	m.signals.Unlock()
	if count == 0 {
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
	var reserved uint64
	for _, f := range rows {
		if m.pending[f.ID].req != nil {
			reserved += f.Size - f.Saved
		}
	}
	rows = slices.DeleteFunc(rows, func(f store.FileState) bool {
		return f.Cleared || f.Complete || m.pending[f.ID].req != nil || !members.Reachable[f.Author] || !m.has(peer, f.ID)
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
		req := &pb.FileRequest{RecordId: id[:]}
		needed := uint64(0)
		if f.HasManifest {
			if !m.manual[id] {
				if f.Size > AutoLimit {
					continue
				}
				if used+reserved+f.Size-f.Saved > Limit {
					m.pause(id, "limit")
					continue
				}
			}
			needed = f.Size - f.Saved
			req.BlockIndex = &f.Next
		}
		if err := m.db.CheckFileSpace(reserved + needed); err != nil {
			if errors.Is(err, store.ErrFileSpace) {
				m.pause(id, "space")
				continue
			}
			return nil, err
		}
		delete(m.paused, id)
		m.pending[id] = flight{report, peer, req}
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
		data, err := m.db.FilePart(ctx, id, req.BlockIndex)
		if err == nil {
			if req.BlockIndex == nil {
				return &pb.Packet{Body: &pb.Packet_FileManifest{FileManifest: data}}, nil
			}
			return &pb.Packet{Body: &pb.Packet_FileBlock{FileBlock: data}}, nil
		}
		if errors.Is(err, manifest.ErrBlock) {
			return nil, wire.Protocol
		}
	}
	return &pb.Packet{Body: &pb.Packet_Signal{Signal: pb.Signal_SIGNAL_UNAVAILABLE}}, nil
}
