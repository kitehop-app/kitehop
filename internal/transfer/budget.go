package transfer

import (
	"context"
	"sync"
	"time"

	"github.com/kitehop-app/kitehop/internal/members"
	"github.com/kitehop-app/kitehop/internal/store"
)

// Budget is shared by the conversations of one installation. It knows
// only counters and wake channels. No manager, database or callback is
// accessed while holding its lock.
type Budget struct {
	mu             sync.Mutex
	ready          bool
	unknown        int
	used, reserved uint64
	waiting        map[*Account]bool
}

// Account stays with the local conversation across identity changes.
// Its last saved usage remains charged while the old files become archives.
type Account struct {
	budget         *Budget
	wake           chan struct{}
	known          bool
	used, reserved uint64
}

func NewBudget() *Budget { return &Budget{waiting: make(map[*Account]bool)} }

func (b *Budget) Account() *Account {
	if b == nil {
		return nil
	}
	return &Account{budget: b, wake: make(chan struct{}, 1)}
}

// Release drops the final charge only after the conversation has stopped
// and its local files have been erased. Detaching a manager alone must not
// do this: the files can still exist in a local history.
func (a *Account) Release() {
	if a == nil {
		return
	}
	b := a.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	if a.used != 0 {
		b.used -= a.used
		a.used = 0
		b.resume()
	}
}

// Ready seals the initial roster. Each registered conversation must also
// have measured its own history before automatic transfers can start.
func (b *Budget) Ready() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ready = true
	b.resume()
}

func (b *Budget) resume() {
	if !b.ready || b.unknown != 0 {
		return
	}
	for a := range b.waiting {
		select {
		case a.wake <- struct{}{}:
		default:
		}
		delete(b.waiting, a)
	}
}

// AttachBudget runs only when a prepared identity becomes active. The
// preceding manager has drained by then, and no new peer has started.
func (m *Manager) AttachBudget(a *Account) {
	m.account = a
	m.held = make(map[ID]uint64)
	m.refresh = make(chan struct{}, 1)
	b := a.budget
	b.mu.Lock()
	a.known = false
	b.unknown++
	b.mu.Unlock()
	m.refresh <- struct{}{}
}

// DetachBudget runs after the last session and budget watcher have stopped.
func (m *Manager) DetachBudget() {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.account
	if a == nil {
		return
	}
	b := a.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	m.account = nil
	m.held = nil
	delete(b.waiting, a)
	if !a.known {
		b.unknown--
	}
	a.known = false
	b.reserved -= a.reserved
	a.reserved = 0
	b.resume()
}

// WatchBudget refreshes this account even if a deletion came from a
// different device and there is no live file connection to call Next.
func (m *Manager) WatchBudget(ctx context.Context) {
	var retry <-chan time.Time
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-m.account.wake:
			m.notify()
			continue
		case <-m.refresh:
		case <-retry:
		}
		m.mu.Lock()
		_, _, err := m.snapshot(ctx)
		m.mu.Unlock()
		retry = nil
		if err != nil {
			retry = time.After(time.Second)
		}
	}
}

// Reconcile with the same local snapshot already used by the scheduler.
// A peer disappearing between two blocks must also release its reservation.
func (m *Manager) reconcile(rows []store.FileState, used uint64) {
	a := m.account
	if a == nil {
		return
	}
	var reserved uint64
	if len(m.held) != 0 {
		next := make(map[ID]uint64, len(m.held))
		members := m.members()
		for _, f := range rows {
			if m.held[f.ID] == 0 || f.Local || f.Complete || f.Cleared {
				continue
			}
			if m.pending[f.ID].req == nil && (!members.Current[m.self] || !members.Reachable[f.Author] || !m.offered(f.ID, members.Current)) {
				continue
			}
			next[f.ID] = f.Size - f.Saved
			reserved += next[f.ID]
		}
		m.held = next
	}
	b := a.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	freed := a.used+a.reserved > used+reserved
	b.used = b.used - a.used + used
	b.reserved = b.reserved - a.reserved + reserved
	a.used, a.reserved = used, reserved
	if !a.known {
		a.known = true
		b.unknown--
		b.resume()
	} else if freed {
		b.resume()
	}
}

func (m *Manager) offered(id ID, current members.Set) bool {
	m.signals.Lock()
	defer m.signals.Unlock()
	for peer, report := range m.peers {
		if current[peer] && report.files[id] {
			select {
			case <-report.live:
			default:
				return true
			}
		}
	}
	return false
}

func (m *Manager) usage(local uint64) uint64 {
	if m.account == nil {
		return local
	}
	b := m.account.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used
}

// Reserve the remaining file bytes exactly once. Ahead counts unclaimed
// work that has priority on another connection of this same manager.
func (m *Manager) reserve(id ID, needed, ahead uint64, offered bool) (allow, temporary bool) {
	a := m.account
	if a == nil {
		return true, false
	}
	b := a.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	held := m.held[id]
	if !m.manual[id] && (!b.ready || b.unknown != 0 || b.used+b.reserved-held+needed+ahead > Limit) {
		b.waiting[a] = true
		return false, b.used+needed <= Limit
	}
	if offered && needed != 0 {
		b.reserved = b.reserved - held + needed
		a.reserved = a.reserved - held + needed
		m.held[id] = needed
	}
	return true, false
}

// A verified block moves bytes from the reservation to storage without
// creating a gap for a competing chat or waking it on every block.
func (m *Manager) settle(id ID, saved uint64, local bool) {
	held := m.held[id]
	if held == 0 {
		return
	}
	a := m.account
	b := a.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	if saved == 0 {
		delete(m.held, id)
		a.reserved -= held
		b.reserved -= held
		b.resume()
		return
	}
	saved = min(saved, held)
	if saved == held {
		delete(m.held, id)
	} else {
		m.held[id] -= saved
	}
	a.reserved -= saved
	b.reserved -= saved
	if !local {
		a.used += saved
		b.used += saved
	}
	// A finished reservation can make a temporarily blocked priority
	// file permanently too large. Recheck the queue for smaller files.
	if local || saved == held {
		b.resume()
	}
}
