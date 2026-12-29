package core

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"time"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/pair"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/wire"
)

type progress struct {
	Step        string `json:"step"`
	Restore     bool   `json:"restore,omitempty"`
	Replacement string `json:"replacement,omitempty"`
	Code        string `json:"code"`
	Token       string `json:"token"`
	Error       string `json:"error"`
}

// A single attempt owns its digits, confirmation and cancellation. The
// confirmation nonce never belongs to the next connection or a retry.
type attempt struct {
	adding   bool
	restore  bool
	device   *Device
	ctx      context.Context
	cancel   context.CancelFunc
	prompt   context.Context
	answer   chan bool
	declined bool
	result   pair.Status
	refresh  chan struct{}
}

// Join starts one attempt at a user-selected destination and returns
// immediately. An empty address queries an existing pending result only.
func (d *Device) Join(address, name string) error {
	return d.startJoin(address, name, false, false)
}

// JoinNearby starts a user-requested search using only SetPeers candidates.
// Discovery cannot approve a match or replace an unresolved enrollment.
func (d *Device) JoinNearby(name string) error {
	return d.startJoin("", name, true, false)
}

// RequestRestore asks the approving device to offer a separate, explicit
// choice of replacement and chats. An empty address uses nearby discovery.
func (d *Device) RequestRestore(address, name string) error {
	return d.startJoin(address, name, address == "", true)
}

func (d *Device) startJoin(address, name string, nearby, restore bool) error {
	if d.closed() {
		return errClosed
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed() {
		return errClosed
	}
	if d.active != nil {
		return errBusy
	}
	if _, grouped := d.n.Group(); grouped {
		return errUnavailable
	}
	_, pending := d.n.Pending()
	if pending != (address == "" && !nearby) {
		return errInvalidState
	}
	if !pending && (strings.TrimSpace(name) == "" || record.CheckDeviceName(name) != nil) {
		return errInput
	}
	if !pending && !nearby {
		addr, err := endpoint(address)
		if err != nil {
			return errInput
		}
		address = addr
	}
	ctx, cancel := context.WithTimeout(d.ctx, 5*time.Minute)
	if restore {
		ctx = pair.RequestRestore(ctx)
	}
	a := &attempt{device: d, ctx: ctx, cancel: cancel, answer: make(chan bool, 1)}
	d.active = a
	d.state = progress{Step: "connecting"}
	if nearby {
		a.refresh = make(chan struct{}, 1)
		d.state.Step = "searching"
	}
	d.ops.Go(func() {
		defer cancel()
		var err error
		switch {
		case pending:
			err = d.n.Query(ctx, a)
		case nearby:
			err = a.search(name, d.n.Join)
		default:
			err = d.n.Join(ctx, address, name, a)
		}
		a.finish(err)
	})
	return nil
}

func (a *attempt) ShowCode(code string) { a.showCode(code) }

func (a *attempt) showCode(code string) bool {
	d := a.device
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.active == a && a.ctx.Err() == nil {
		d.state = progress{Step: "code", Code: code}
		return true
	}
	return false
}

func (a *attempt) Confirm(ctx context.Context) (bool, error) {
	d := a.device
	d.mu.Lock()
	if d.active != a || d.state.Step != "code" || ctx.Err() != nil || a.ctx.Err() != nil {
		d.mu.Unlock()
		return false, context.Canceled
	}
	a.prompt = ctx
	d.state.Step, d.state.Token = "confirm", rand.Text()
	d.mu.Unlock()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-a.ctx.Done():
		return false, a.ctx.Err()
	case accept := <-a.answer:
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err := a.ctx.Err(); err != nil {
			return false, err
		}
		return accept, nil
	}
}

func (a *attempt) Result(out pair.Outcome) {
	d := a.device
	d.mu.Lock()
	defer d.mu.Unlock()
	a.result, a.restore = out.Status, out.Restore
	// Join still has to publish the active runtime after the callback.
	d.state = progress{Step: "connecting"}
}

// Confirm accepts exactly one response after the other device reported a
// match. The app must get a fresh affirmative user action for this token.
func (d *Device) Confirm(token string, accept bool) error {
	if d.closed() {
		return errClosed
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	a := d.active
	if token == "" || token != d.state.Token || d.state.Step != "confirm" || a == nil || a.ctx.Err() != nil || a.prompt.Err() != nil {
		return errInvalidState
	}
	d.state = progress{Step: "connecting"}
	a.declined = !accept
	a.answer <- accept
	return nil
}

// Cancel withdraws the current prompt. A result already committed or pending
// on disk remains authoritative even when the user cancels.
func (d *Device) Cancel() {
	if d.closed() {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.active != nil {
		d.active.cancel()
		d.state = progress{Step: "connecting"}
	}
}

var errInvalidState = errors.New("expired")

func (a *attempt) finish(err error) {
	d := a.device
	d.mu.Lock()
	defer d.mu.Unlock()
	d.active = nil
	_, pending := d.n.Pending()
	_, joined := d.n.Group()
	state := progress{Step: "failed", Error: "unavailable"}
	switch {
	case joined && a.result == pair.Joined && (err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)):
		state = progress{Step: "joined", Restore: a.restore}
	case joined || errors.Is(err, home.ErrKey) || errors.Is(err, errStorage):
		state.Error = "storage"
	case errors.Is(err, pair.ErrRestoreUnavailable):
		state.Error = "restore_unavailable"
	case a.result == pair.NotCommitted:
		state.Error = "not_committed"
	case errors.Is(a.ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, wire.Timeout):
		state.Error = "timeout"
	case a.declined || errors.Is(a.ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled):
		state.Error = "canceled"
	}
	// An unsuccessful query does not clear the durable pending result.
	if pending {
		state.Step = "waiting"
		if err == nil {
			state.Error = ""
		}
	}
	d.state = state
}
