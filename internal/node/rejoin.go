package node

import (
	"context"
	"crypto/rand"
	"errors"
	"net"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/pair"
	"github.com/kitehop-app/kitehop/internal/store"
)

var ErrRejoinPeer = pair.ErrDestination

type generationKey struct{}

// Bind pins a request to this identity. Changed also ends long-lived readers
// that might otherwise remain idle until after the replacement is active.
func (n *Node) Bind(ctx context.Context) context.Context {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return context.WithValue(ctx, generationKey{}, n.generation.Done())
}

func (n *Node) Changed(ctx context.Context) <-chan struct{} {
	ch, _ := ctx.Value(generationKey{}).(<-chan struct{})
	return ch
}

// Caller holds mu.
func (n *Node) stale(ctx context.Context) bool {
	ch := n.Changed(ctx)
	return ch != nil && ch != n.generation.Done()
}

func (n *Node) RejoinToken() string {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.tokenLocked()
}

func (n *Node) tokenLocked() string {
	if n.run == nil || n.run.syncer == nil || n.network.Err() != nil || !n.run.links.Members().Removed[n.h.Key().ID()] {
		return ""
	}
	return n.token
}

// ConsumeRejoinToken also covers cancellation during discovery, before any
// network attempt has had a chance to change the candidate state.
func (n *Node) ConsumeRejoinToken(token string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if token == "" || token != n.tokenLocked() {
		return false
	}
	n.token = rand.Text()
	return true
}

func (n *Node) RejoinPending() bool { return n.slot.RejoinPending() }

// The peer's admission and this device's change of identity are separate
// commits. Do not report success to the caller before the latter.
type candidateUI struct {
	pair.NewUI
	out pair.Outcome
}

func (u *candidateUI) Result(out pair.Outcome) { u.out = out }

// Rejoin recovers only the caller's own, explicitly revoked membership.
// An empty address resumes an existing attempt, never a fresh enrollment.
func (n *Node) Rejoin(ctx context.Context, address, name string, ui pair.NewUI) error {
	if ui == nil {
		return home.ErrState
	}
	return n.recover(ctx, func(ctx context.Context, old *runtime) error {
		u := &candidateUI{NewUI: ui, out: pair.Outcome{Status: pair.Interrupted}}
		defer func() {
			if n.RejoinPending() {
				u.out = pair.Outcome{Status: pair.Waiting}
			}
			ui.Result(u.out)
		}()
		if (address == "") != n.RejoinPending() {
			return home.ErrState
		}
		if address != "" {
			addr, err := link.Address(address)
			if err != nil {
				return err
			}
			address = addr
		}
		next, err := n.slot.Candidate(ctx)
		if err != nil {
			return err
		}
		group, _ := old.home.Group()
		peers := old.links.Members().Current
		if pending, waiting := next.Pending(); waiting {
			if !peers[pending.OldID] {
				return ErrRejoinPeer
			}
			address = pending.Address
			err = pair.Query(n.enrollment(ctx), next, u)
		} else if _, joined := next.Group(); !joined {
			if address == "" {
				return home.ErrState
			}
			err = pair.Rejoin(n.enrollment(ctx), next, address, name, u, group, peers)
		}
		g, joined := next.Group()
		if !joined {
			return err
		}
		if g != group || !peers[next.AdmittedBy()] {
			return ErrRejoinPeer
		}
		// A crash after a complete admission can leave no pending query.
		// Reconnect only to the peer that issued the verified response.
		if address == "" {
			address = next.AdmittedAddress()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		out, err := n.activate(ctx, old, next, address)
		if err == nil {
			u.out = out
		}
		return err
	})
}

func (n *Node) AbandonRejoin(ctx context.Context) error {
	return n.recover(ctx, func(ctx context.Context, old *runtime) error {
		if !n.RejoinPending() {
			return home.ErrState
		}
		return n.slot.Abandon(ctx)
	})
}

func (n *Node) recover(ctx context.Context, action func(context.Context, *runtime) error) error {
	if !n.changing.TryLock() {
		return home.ErrBusy
	}
	defer n.changing.Unlock()
	n.mu.RLock()
	old, stale := n.run, n.stale(ctx)
	n.mu.RUnlock()
	if n.network.Err() != nil || old == nil {
		return net.ErrClosed
	}
	if stale || old.syncer == nil || !old.links.Members().Removed[old.home.Key().ID()] {
		return home.ErrState
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(n.network, cancel)
	defer stop()
	err := action(ctx, old)
	n.mu.Lock()
	n.token = rand.Text()
	n.mu.Unlock()
	n.emit(Event{Kind: Refresh})
	return err
}

func (n *Node) activate(ctx context.Context, old *runtime, h *home.Home, address string) (pair.Outcome, error) {
	var out pair.Outcome
	next, err := n.prepare(ctx, h)
	if err != nil {
		return out, err
	}
	defer func() {
		if out.Status != pair.Joined {
			next.stop()
		}
	}()
	// Stop accepting work before waiting for existing requests to return.
	// Neither the listener nor any other conversation is restarted.
	n.mu.Lock()
	n.run = nil
	n.mu.Unlock()
	old.stop()
	peer := h.AdmittedBy()
	err = next.links.PreserveRemovals(ctx, old.links)
	if err == nil {
		m := next.links.Members()
		if !m.Current[peer] || !m.Current[h.Key().ID()] || !m.Removed[old.home.Key().ID()] {
			err = ErrRejoinPeer
		}
	}
	if err == nil {
		err = n.slot.Commit(ctx, old.home, h)
	}
	if err != nil {
		if n.ctx.Err() == nil {
			if restart := n.rebuild(""); restart != nil {
				n.cancel()
				return out, errors.Join(err, restart)
			}
		}
		return out, err
	}
	// Nothing after the durable switch may roll back to the revoked key.
	n.mu.Lock()
	n.retire()
	n.generation, n.retire = context.WithCancel(n.ctx)
	n.h = h
	n.saved, n.manual = nil, nil
	out.Status = pair.Joined
	for _, d := range next.links.Devices() {
		if d.ID == peer {
			out.Name = d.Name
		}
		if d.Current {
			out.Members++
		}
	}
	if closeErr := old.home.Close(); closeErr != nil {
		n.report("", closeErr)
	}
	n.startLocked(next, address)
	n.mu.Unlock()
	return out, nil
}

// ArchivedHistory reads only closed histories. Each uses the membership
// snapshot that determined visibility before the identity was replaced.
func (n *Node) ArchivedHistory(ctx context.Context, visit func(Message) error) error {
	n.mu.RLock()
	if n.ctx.Err() != nil || n.run == nil || n.stale(ctx) {
		n.mu.RUnlock()
		return net.ErrClosed
	}
	generation, active := n.generation, n.h
	n.readers.Add(1)
	n.mu.RUnlock()
	defer n.readers.Done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(generation, cancel)
	defer stop()
	err := n.slot.Archives(ctx, active, func(group home.Group, archive *store.Archive) error {
		rows, err := archive.Devices(ctx)
		if err != nil {
			return err
		}
		set, err := link.StoredDevices(group.ID, group.RootID, rows)
		if err != nil {
			return err
		}
		var after *store.Cursor
		for {
			page, err := archive.History(ctx, after, 16, func(id ID) bool { return set.Members.Reachable[id] })
			if err != nil {
				return err
			}
			if len(page) == 0 {
				return nil
			}
			for _, row := range page {
				select {
				case <-generation.Done():
					return net.ErrClosed
				case <-ctx.Done():
					return ctx.Err()
				default:
				}
				m, err := message(row, set.Members.Removed[row.Author])
				if err != nil {
					return err
				}
				if err = visit(m); err != nil {
					return err
				}
				after = &m.Cursor
			}
		}
	})
	if generation.Err() != nil || errors.Is(err, home.ErrState) {
		return net.ErrClosed
	}
	return err
}
