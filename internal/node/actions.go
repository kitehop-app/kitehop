package node

import (
	"context"
	"database/sql"
	"errors"
	"net"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/pair"
	"github.com/kitehop-app/kitehop/internal/store"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

type ID = link.ID

func (n *Node) ID() ID {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if key := n.h.Key(); key != nil {
		return key.ID()
	}
	return ID{}
}

// AdmittedBy returns the peer that confirmed this installation.
func (n *Node) AdmittedBy() ID {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.h.AdmittedBy()
}

func (n *Node) Group() (home.Group, bool) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.h.Group()
}
func (n *Node) Pending() (home.Pending, bool) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.h.Pending()
}

// change never holds the runtime lock across user input. Reconcile with the
// durable outcome even if the call was canceled just after commit.
func (n *Node) change(ctx context.Context, address string, action func(context.Context) error) error {
	if !n.changing.TryLock() {
		return home.ErrBusy
	}
	defer n.changing.Unlock()
	if n.network.Err() != nil {
		return net.ErrClosed
	}
	if _, grouped := n.Group(); grouped {
		return home.ErrState
	}
	if pending, ok := n.Pending(); ok {
		address = pending.Address
	}
	key := n.h.Key()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(n.network, cancel)
	defer stop()
	err := action(ctx)
	_, grouped := n.Group()
	if grouped || key != n.h.Key() {
		if rebuildErr := n.rebuild(address); rebuildErr != nil {
			n.cancel() // never serve with a retired key
			return errors.Join(err, rebuildErr)
		}
	}
	n.emit(Event{Kind: Refresh})
	return err
}

func (n *Node) CreateGroup(ctx context.Context, name string) (home.Group, error) {
	var g home.Group
	err := n.change(ctx, "", func(ctx context.Context) error {
		var err error
		g, err = n.h.CreateGroup(ctx, name)
		return err
	})
	return g, err
}

func (n *Node) enrollment(ctx context.Context) context.Context {
	return pair.ScopedEnrollment(ctx, n.chats != nil && n.clipboard != nil)
}

func (n *Node) Join(ctx context.Context, address, name string, ui pair.NewUI) error {
	addr, err := link.Address(address)
	if err != nil {
		return err
	}
	return n.change(ctx, addr, func(ctx context.Context) error {
		return pair.Join(n.enrollment(ctx), n.h, addr, name, ui)
	})
}

func (n *Node) Query(ctx context.Context, ui pair.NewUI) error {
	return n.change(ctx, "", func(ctx context.Context) error { return pair.Query(n.enrollment(ctx), n.h, ui) })
}

func (n *Node) Abandon(ctx context.Context) error {
	return n.change(ctx, "", func(ctx context.Context) error { return n.h.Abandon(ctx) })
}

// Pin the writer for this operation. A request spanning multiple operations
// must never silently start using a different database after a switch.
func (n *Node) acquire(ctx context.Context) (*runtime, error) {
	return n.pin(ctx, true)
}

// Only explicit read paths may run against a detached local history.
func (n *Node) acquireRead(ctx context.Context) (*runtime, error) {
	return n.pin(ctx, false)
}

func (n *Node) pin(ctx context.Context, write bool) (*runtime, error) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if n.run == nil || n.ctx.Err() != nil || n.stale(ctx) {
		return nil, net.ErrClosed
	}
	if n.run.files == nil || write && n.network.Err() != nil {
		return nil, home.ErrState
	}
	if write {
		n.run.wg.Add(1)
	} else {
		n.run.readers.Add(1)
	}
	return n.run, nil
}

func (n *Node) OpenWindow(ctx context.Context) error { return n.OpenWithHistory(ctx, false) }
func (n *Node) OpenWithHistory(ctx context.Context, future bool) error {
	r, err := n.acquire(ctx)
	if err != nil {
		return err
	}
	defer r.wg.Done()
	return r.server.OpenWithHistory(ctx, future)
}

func (n *Node) CloseWindow() {
	if r, err := n.acquire(context.Background()); err == nil {
		defer r.wg.Done()
		r.server.CloseWindow()
	}
}

func (n *Node) Devices() []link.Device {
	r, err := n.acquireRead(context.Background())
	if err != nil {
		return nil
	}
	defer r.readers.Done()
	return r.links.Devices()
}

func (n *Node) RemoveDevice(ctx context.Context, target ID) (ID, error) {
	r, err := n.acquire(ctx)
	if err != nil {
		return ID{}, err
	}
	defer r.wg.Done()
	return r.links.RemoveDevice(ctx, target)
}

func (n *Node) SendText(ctx context.Context, text string) (ID, error) {
	r, err := n.acquire(ctx)
	if err != nil {
		return ID{}, err
	}
	defer r.wg.Done()
	return r.syncer.SendText(ctx, text)
}

// Delete returns the deletion record ID. A store.ErrCleanupPending result
// means the deletion committed and must not be retried.
func (n *Node) Delete(ctx context.Context, target ID) (ID, error) {
	r, err := n.acquire(ctx)
	if err != nil {
		return ID{}, err
	}
	defer r.wg.Done()
	return r.syncer.Delete(ctx, target)
}

type Message struct {
	store.Cursor
	Author        ID
	AuthorRemoved bool
	Item          *pb.Item
}

func (n *Node) History(ctx context.Context, after *store.Cursor, limit int) ([]Message, error) {
	return n.history(ctx, after, limit, false)
}

func (n *Node) Recent(ctx context.Context, before *store.Cursor, limit int) ([]Message, error) {
	return n.history(ctx, before, limit, true)
}

func (n *Node) history(ctx context.Context, after *store.Cursor, limit int, reverse bool) ([]Message, error) {
	r, err := n.acquireRead(ctx)
	if err != nil {
		return nil, err
	}
	defer r.readers.Done()
	db := r.home.Config().Store
	page := db.History
	if reverse {
		page = db.Recent
	}
	members := r.links.Members()
	rows, err := page(ctx, after, limit, func(id ID) bool { return members.Reachable[id] })
	if err != nil {
		return nil, err
	}
	out := make([]Message, 0, len(rows))
	for _, row := range rows {
		m, err := message(row, members.Removed[row.Author])
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

// Message looks up a change by ID, including arrivals older than the last
// history cursor. A deleted, incomplete or no longer visible item returns nil.
func (n *Node) Message(ctx context.Context, id ID) (*Message, error) {
	r, err := n.acquireRead(ctx)
	if err != nil {
		return nil, err
	}
	defer r.readers.Done()
	row, err := r.home.Config().Store.Get(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	members := r.links.Members()
	if row.Kind != store.Item || row.Payload == nil || !members.Reachable[row.Author] {
		return nil, nil
	}
	m, err := message(row, members.Removed[row.Author])
	return &m, err
}

func message(row store.Record, removed bool) (Message, error) {
	var payload pb.Payload
	if proto.Unmarshal(row.Payload, &payload) != nil || payload.GetItem() == nil {
		return Message{}, store.ErrInvalidRecord
	}
	return Message{Cursor: store.Cursor{TimeMS: row.TimeMS, ID: row.ID}, Author: row.Author,
		AuthorRemoved: removed, Item: payload.GetItem()}, nil
}
