// Package transfer schedules verified downloads for one active identity.
package transfer

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/kitehop-app/kitehop/internal/members"
	"github.com/kitehop-app/kitehop/internal/store"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

const (
	AutoLimit uint64 = 100_000_000
	Limit     uint64 = 20_000_000_000
)

type ID = [32]byte
type source struct {
	live  <-chan struct{}
	files map[ID]bool
}
type flight struct {
	local  bool
	author ID
	report *source
	peer   ID
	req    *pb.FileRequest
}

type storage interface {
	FileStates(context.Context) ([]store.FileState, error)
	FileState(context.Context, ID) (store.FileState, error)
	FilePart(context.Context, ID, *uint32) ([]byte, error)
	SaveFileManifest(context.Context, ID, []byte) error
	SaveFileBlock(context.Context, ID, uint32, []byte) error
	CheckFileSpace(uint64) error
	AllowFile(context.Context, ID) error
	ClearFile(context.Context, ID) error
}

type Manager struct {
	db       storage
	self     ID
	members  func() members.Result
	archive  func(context.Context) (uint64, error)
	archived *uint64

	// Peer updates and record commits must never wait for a disk operation.
	signals   sync.Mutex
	listeners map[chan struct{}]bool
	peers     map[ID]*source

	account *Account
	refresh chan struct{}
	held    map[ID]uint64

	mu      sync.Mutex
	manual  map[ID]bool
	paused  map[ID]string
	pending map[ID]flight
}

func New(db storage, self ID, membership func() members.Result, archive func(context.Context) (uint64, error)) *Manager {
	return &Manager{db: db, self: self, members: membership, archive: archive,
		listeners: make(map[chan struct{}]bool), peers: make(map[ID]*source),
		pending: make(map[ID]flight), manual: make(map[ID]bool), paused: make(map[ID]string)}
}

func (m *Manager) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	m.signals.Lock()
	m.listeners[ch] = true
	m.signals.Unlock()
	return ch, func() { m.signals.Lock(); delete(m.listeners, ch); m.signals.Unlock() }
}

func (m *Manager) Changed(ID) {
	select {
	case m.refresh <- struct{}{}:
	default:
	}
	m.notify()
}

func (m *Manager) notify() {
	m.signals.Lock()
	defer m.signals.Unlock()
	for ch := range m.listeners {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (m *Manager) Peer(peer ID, live <-chan struct{}, ids []ID) {
	var next source
	if ids != nil {
		next = source{live: live, files: make(map[ID]bool, len(ids))}
		for _, id := range ids {
			next.files[id] = true
		}
	}
	m.signals.Lock()
	if ids == nil {
		if m.peers[peer] == nil || m.peers[peer].live != live {
			m.signals.Unlock()
			return
		}
		delete(m.peers, peer)
	} else {
		select {
		case <-live:
			m.signals.Unlock()
			return
		default:
		}
		m.peers[peer] = &next
	}
	m.signals.Unlock()
	m.Changed(ID{})
}

func (m *Manager) has(peer, id ID) bool {
	m.signals.Lock()
	defer m.signals.Unlock()
	p := m.peers[peer]
	if p == nil {
		return false
	}
	select {
	case <-p.live:
		return false
	default:
		return p.files[id]
	}
}

func compare(a, b ID) int { return bytes.Compare(a[:], b[:]) }

func (m *Manager) Holdings(ctx context.Context) ([]ID, error) {
	rows, err := m.db.FileStates(ctx)
	if err != nil {
		return nil, err
	}
	members := m.members()
	ids := make([]ID, 0)
	for _, f := range rows {
		if f.Complete && members.Current[m.self] && members.Reachable[f.Author] {
			ids = append(ids, f.ID)
		}
	}
	slices.SortFunc(ids, compare)
	return ids, nil
}

type File struct {
	store.FileState
	State   string
	Holders []ID
}

func (m *Manager) snapshot(ctx context.Context) ([]store.FileState, uint64, error) {
	if m.archived == nil {
		n, err := m.archive(ctx)
		if err != nil {
			return nil, 0, err
		}
		m.archived = &n
	}
	rows, err := m.db.FileStates(ctx)
	if err != nil {
		return nil, 0, err
	}
	used := *m.archived
	active := make(map[ID]bool)
	for _, f := range rows {
		if !f.Local {
			used += f.Saved
		}
		if !f.Complete && !f.Cleared {
			active[f.ID] = true
		}
	}
	for id := range m.manual {
		if !active[id] {
			delete(m.manual, id)
		}
	}
	for id := range m.paused {
		if !active[id] {
			delete(m.paused, id)
		}
	}
	m.reconcile(rows, used)
	return rows, used, nil
}

func (m *Manager) Files(ctx context.Context) ([]File, uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows, used, err := m.snapshot(ctx)
	if err != nil {
		return nil, 0, err
	}
	members := m.members()
	if !members.Current[m.self] {
		return []File{}, 0, nil
	}
	files := make([]File, 0, len(rows))
	for _, f := range rows {
		if !members.Reachable[f.Author] {
			continue
		}
		file := File{FileState: f, State: "waiting"}
		for peer := range members.Current {
			if peer != m.self && m.has(peer, f.ID) {
				file.Holders = append(file.Holders, peer)
			}
		}
		slices.SortFunc(file.Holders, compare)
		switch {
		case f.Cleared:
			file.State = "cleared"
		case f.Complete:
			file.State = "ready"
		case m.paused[f.ID] != "":
			file.State = m.paused[f.ID]
		case f.HasManifest && f.Size > AutoLimit && !m.manual[f.ID]:
			file.State = "manual"
		case m.pending[f.ID].req != nil:
			file.State = "downloading"
		}
		files = append(files, file)
	}
	return files, m.usage(used), nil
}

func (m *Manager) change(ctx context.Context, id ID, fetch bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, err := m.db.FileState(ctx, id)
	if err != nil {
		return err
	}
	members := m.members()
	if !members.Current[m.self] || !members.Reachable[f.Author] {
		return store.ErrFileUnavailable
	}
	if fetch {
		if f.Complete {
			return nil
		}
		if err = m.db.AllowFile(ctx, id); err != nil {
			return err
		}
		m.manual[id] = true
	} else {
		err = m.db.ClearFile(ctx, id)
		if err != nil && !errors.Is(err, store.ErrCleanupPending) {
			return err
		}
		delete(m.manual, id)
		delete(m.pending, id)
		m.settle(id, 0, false)
	}
	delete(m.paused, id)
	m.Changed(id)
	return err
}

func (m *Manager) Fetch(ctx context.Context, id ID) error { return m.change(ctx, id, true) }
func (m *Manager) Clear(ctx context.Context, id ID) error { return m.change(ctx, id, false) }

func (m *Manager) pause(id ID, why string) {
	if m.paused[id] != why {
		m.paused[id] = why
		m.notify()
	}
}
