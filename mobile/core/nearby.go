package core

import (
	"context"
	"errors"
	"time"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/pair"
	"github.com/kitehop-app/kitehop/internal/wire"
)

// A slow, unresponsive endpoint must not block later discoveries. Stop the
// short dial timer at the first code and keep the normal confirmation window.
type nearbyUI struct {
	*attempt
	timer  *time.Timer
	pinned bool
}

func (u *nearbyUI) ShowCode(code string) {
	if u.timer.Stop() {
		u.pinned = u.attempt.showCode(code)
	}
}

func (u *nearbyUI) Result(out pair.Outcome) {
	// A failed pre-code dial leaves the native UI in the searching state.
	if u.pinned || out.Status == pair.Waiting || out.Status == pair.Joined {
		u.pinned = true
		u.attempt.Result(out)
	}
}

func (a *attempt) search(name string, join func(context.Context, string, string, pair.NewUI) error) error {
	d := a.device
	end := time.Now().Add(30 * time.Second)
	tried := make(map[string]bool)
	for {
		d.mu.Lock()
		peers := d.peers
		d.mu.Unlock()
		if err := a.ctx.Err(); err != nil {
			return err
		}
		if len(tried) >= wire.MaxCandidates {
			return errUnavailable
		}
		left := time.Until(end)
		if left <= 0 {
			return context.DeadlineExceeded
		}
		var addr string
		for _, peer := range peers {
			if !tried[peer] {
				addr = peer
				break
			}
		}
		if addr == "" {
			select {
			case <-a.ctx.Done():
				return a.ctx.Err()
			case <-time.After(left):
				return context.DeadlineExceeded
			case <-a.refresh:
				continue
			}
		}
		tried[addr] = true
		// The per-address timeout only cancels this dial. It must not
		// override a user cancellation or an error from local storage.
		ctx, cancel := context.WithCancel(a.ctx)
		u := &nearbyUI{attempt: a, timer: time.AfterFunc(min(left, 5*time.Second), cancel)}
		err := join(ctx, addr, name, u)
		u.timer.Stop()
		cancel()
		if err == nil || errors.Is(err, home.ErrKey) || errors.Is(err, errStorage) ||
			errors.Is(err, home.ErrBusy) || errors.Is(err, home.ErrState) || errors.Is(err, pair.ErrDuplicate) {
			return err
		}
		if a.ctx.Err() != nil {
			return a.ctx.Err()
		}
		// Join has completed all callbacks. Never retry a visible code,
		// even if the old device disconnected before the next native poll.
		if u.pinned {
			return err
		}
	}
}
