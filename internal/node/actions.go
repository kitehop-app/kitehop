package node

import (
	"context"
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
	if key := n.h.Key(); key != nil {
		return key.ID()
	}
	return ID{}
}

func (n *Node) Group() (home.Group, bool)     { return n.h.Group() }
func (n *Node) Pending() (home.Pending, bool) { return n.h.Pending() }

// change never holds the runtime lock across user input. Reconcile with the
// durable outcome even if the call was canceled just after commit.
func (n *Node) change(ctx context.Context, address string, action func(context.Context) error) error {
	if !n.changing.TryLock() {
		return home.ErrBusy
	}
	defer n.changing.Unlock()
	if n.ctx.Err() != nil {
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
	stop := context.AfterFunc(n.ctx, cancel)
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

func (n *Node) Join(ctx context.Context, address, name string, ui pair.NewUI) error {
	addr, err := link.Address(address)
	if err != nil {
		return err
	}
	return n.change(ctx, addr, func(ctx context.Context) error {
		return pair.Join(ctx, n.h, addr, name, ui)
	})
}

func (n *Node) Query(ctx context.Context, ui pair.NewUI) error {
	return n.change(ctx, "", func(ctx context.Context) error { return pair.Query(ctx, n.h, ui) })
}

func (n *Node) Abandon(ctx context.Context) error { return n.change(ctx, "", n.h.Abandon) }

// Hold a reference until the operation returns, so shutdown cannot close the
// database underneath it. A grouped runtime is final until shutdown.
func (n *Node) acquire() (*runtime, error) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if n.run == nil || n.ctx.Err() != nil {
		return nil, net.ErrClosed
	}
	if n.run.syncer == nil {
		return nil, home.ErrState
	}
	n.run.wg.Add(1)
	return n.run, nil
}

func (n *Node) OpenWindow(ctx context.Context) error {
	r, err := n.acquire()
	if err != nil {
		return err
	}
	defer r.wg.Done()
	return r.server.OpenWindow(ctx)
}

func (n *Node) CloseWindow() {
	if r, err := n.acquire(); err == nil {
		defer r.wg.Done()
		r.server.CloseWindow()
	}
}

func (n *Node) Devices() []link.Device {
	r, err := n.acquire()
	if err != nil {
		return nil
	}
	defer r.wg.Done()
	return r.links.Devices()
}

func (n *Node) RemoveDevice(ctx context.Context, target ID) (ID, error) {
	r, err := n.acquire()
	if err != nil {
		return ID{}, err
	}
	defer r.wg.Done()
	return r.links.RemoveDevice(ctx, target)
}

func (n *Node) SendText(ctx context.Context, text string) (ID, error) {
	r, err := n.acquire()
	if err != nil {
		return ID{}, err
	}
	defer r.wg.Done()
	return r.syncer.SendText(ctx, text)
}

// Delete returns the deletion record ID. A store.ErrCleanupPending result
// means the deletion committed and must not be retried.
func (n *Node) Delete(ctx context.Context, target ID) (ID, error) {
	r, err := n.acquire()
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
	r, err := n.acquire()
	if err != nil {
		return nil, err
	}
	defer r.wg.Done()
	rows, err := r.syncer.History(ctx, after, limit)
	if err != nil {
		return nil, err
	}
	removed := r.links.Members().Removed
	out := make([]Message, 0, len(rows))
	for _, row := range rows {
		var payload pb.Payload
		if proto.Unmarshal(row.Payload, &payload) != nil || payload.GetItem() == nil {
			return nil, store.ErrInvalidRecord
		}
		out = append(out, Message{Cursor: store.Cursor{TimeMS: row.TimeMS, ID: row.ID}, Author: row.Author,
			AuthorRemoved: removed[row.Author], Item: payload.GetItem()})
	}
	return out, nil
}
