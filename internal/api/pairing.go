package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/pair"
)

// The stream owns the attempt. Each input belongs to a single, short-lived
// prompt, even if the same client reconnects or replies after cancellation.
type dialog struct {
	s      *Server
	ctx    context.Context
	events chan Event
}

func (d *dialog) post(e Event) {
	select {
	case d.events <- e:
	case <-d.s.done:
	case <-d.ctx.Done():
	}
}

func (d *dialog) ask(ctx context.Context, kind string) (string, error) {
	key := rand.Text()
	answer := make(chan string, 1)
	d.s.answers.Store(key, answer)
	defer d.s.answers.Delete(key)
	select {
	case d.events <- Event{Type: kind, Prompt: key}:
	case <-ctx.Done():
		return "", ctx.Err()
	case <-d.s.done:
		return "", context.Canceled
	case <-d.ctx.Done():
		return "", d.ctx.Err()
	}
	select {
	case v := <-answer:
		return v, nil
	case <-ctx.Done():
		return "", ctx.Err()
	case <-d.s.done:
		return "", context.Canceled
	case <-d.ctx.Done():
		return "", d.ctx.Err()
	}
}

func (s *Server) answer(w http.ResponseWriter, r *http.Request) {
	var in Input
	if !read(w, r, &in) {
		return
	}
	ch, ok := s.answers.LoadAndDelete(in.Prompt)
	if !ok {
		fail(w, "expired")
		return
	}
	ch.(chan string) <- in.Answer
	write(w, Result{})
}

func (d *dialog) serve(w http.ResponseWriter) {
	send := streaming(w)
	if send(Event{Type: "waiting"}) != nil {
		return
	}
	timer := time.NewTimer(networkDelay)
	defer timer.Stop()
	for {
		select {
		case <-d.s.done:
			return
		case <-d.ctx.Done():
			send(Event{Type: "error", Error: "expired"})
			return
		case <-timer.C:
			if send(Event{Type: "network"}) != nil {
				return
			}
		case ev := <-d.events:
			timer.Stop()
			if send(ev) != nil {
				return
			}
			switch ev.Type {
			case "added", "joined", "error":
				return
			}
		}
	}
}

// oldUI routes the node's inbound callbacks only to the open window.
type oldUI struct {
	mu      sync.Mutex
	active  *dialog
	enabled bool
	restore func(string, string) error
}

// SetRestoreHandler is installed only on the primary invitation service.
func (s *Server) SetRestoreHandler(f func(owner, replacement string) error) {
	s.old.mu.Lock()
	defer s.old.mu.Unlock()
	s.old.restore = f
}

func (o *oldUI) CanRestore() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.active != nil && o.enabled && o.restore != nil
}

func (o *oldUI) current() *dialog {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.active
}

func (o *oldUI) Input(ctx context.Context) (string, error) {
	if d := o.current(); d != nil {
		return d.ask(ctx, "digits")
	}
	return "", context.Canceled
}

func (o *oldUI) Matched(ctx context.Context) error {
	d := o.current()
	if d == nil {
		return context.Canceled
	}
	ack, err := d.ask(ctx, "matched")
	if err != nil {
		return err
	}
	if ack != "displayed" {
		return context.Canceled
	}
	return nil
}

func (o *oldUI) Result(out pair.Outcome) {
	o.mu.Lock()
	d, save := o.active, o.restore
	o.mu.Unlock()
	ev := Event{Type: "error", Error: "mismatch"}
	if out.Status == pair.Added {
		ev = Event{Type: "added", Name: out.Name, Restore: out.Restore}
		if out.Restore {
			// A committed admission can outlive its dialog. Record the request
			// even if the stream ended while the write was in progress.
			ev.ID = hex.EncodeToString(out.AddedID[:])
			if save == nil || save(hex.EncodeToString(out.Inviter[:]), ev.ID) != nil {
				// Pairing succeeded. Do not prompt for a second enrollment.
				ev.Error = "storage"
			}
		}
	}
	if d != nil {
		d.post(ev)
	}
}

func (s *Server) add(w http.ResponseWriter, r *http.Request) {
	var in Input
	if r.Body != nil && r.ContentLength != 0 {
		if !read(w, r, &in) {
			return
		}
		if in.History != "" && (r.URL.Path != "/pair-device" || in.History != "all" && in.History != "new") {
			fail(w, "input")
			return
		}
	}
	// Use a distinct endpoint for explicit choices: old services ignored
	// the entire /add body. An unsupported decision must fail closed.
	if r.URL.Path == "/pair-device" && in.History == "" {
		fail(w, "input")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	d := &dialog{s, ctx, make(chan Event)}
	s.old.mu.Lock()
	if s.old.active != nil {
		s.old.mu.Unlock()
		fail(w, "busy")
		return
	}
	if err := s.n.OpenWithHistory(ctx, in.History == "new"); err != nil {
		s.old.mu.Unlock()
		fail(w, problem(err))
		return
	}
	s.old.enabled = r.URL.Path == "/pair-device"
	s.old.active = d
	s.old.mu.Unlock()
	d.serve(w)
	cancel()
	s.n.CloseWindow()
	s.old.mu.Lock()
	s.old.active = nil
	s.old.mu.Unlock()
}

type newUI struct {
	*dialog
	shown bool
	out   pair.Outcome
}

func (u *newUI) ShowCode(code string) {
	u.shown = true
	u.post(Event{Type: "code", Code: code})
}
func (u *newUI) Confirm(ctx context.Context) (bool, error) {
	v, err := u.ask(ctx, "confirm")
	return v == "y", err
}
func (u *newUI) Result(out pair.Outcome) { u.out = out }

type joinedKey struct{}

// BeforeJoined lets the desktop finish activating a transferred profile before
// the UI can observe success, even if the streaming client already disconnected.
func BeforeJoined(ctx context.Context, activate func() error) context.Context {
	return context.WithValue(ctx, joinedKey{}, activate)
}

func (s *Server) join(w http.ResponseWriter, r *http.Request) {
	s.enroll(w, r, false)
}

func (s *Server) rejoin(w http.ResponseWriter, r *http.Request) {
	s.enroll(w, r, true)
}

// The client confirms the exact state shown to the user. Check while holding
// joining so a delayed confirmation cannot resume or discard another attempt.
func (s *Server) confirmed(w http.ResponseWriter, in Input) bool {
	if in.Answer != "y" || in.Name != "" || in.Text != "" {
		fail(w, "input")
		return false
	}
	if in.Prompt == "" || in.Prompt != s.n.RejoinToken() {
		fail(w, "rejoin_state")
		return false
	}
	// A removed device cannot open another admission window. Allow a
	// window opened before removal to finish closing on its own identity.
	if s.old.current() != nil {
		fail(w, "busy")
		return false
	}
	return true
}

func (s *Server) abandonRejoin(w http.ResponseWriter, r *http.Request) {
	var in Input
	if !read(w, r, &in) {
		return
	}
	if !s.joining.TryLock() {
		fail(w, "busy")
		return
	}
	defer s.joining.Unlock()
	if !s.confirmed(w, in) {
		return
	}
	if in.Address != "" || !s.n.RejoinPending() {
		fail(w, "rejoin_state")
		return
	}
	if err := s.n.AbandonRejoin(r.Context()); err != nil {
		if errors.Is(err, home.ErrState) {
			fail(w, "rejoin_state")
		} else {
			fail(w, problem(err))
		}
		return
	}
	write(w, Result{})
}

func (s *Server) enroll(w http.ResponseWriter, r *http.Request, rejoin bool) {
	var in Input
	if !read(w, r, &in) {
		return
	}
	if in.Name != "" {
		fail(w, "input")
		return
	}
	if in.Address != "" && !validAddress(in.Address) {
		fail(w, "address")
		return
	}
	if !s.joining.TryLock() {
		fail(w, "busy")
		return
	}
	defer s.joining.Unlock()
	if rejoin {
		if !s.confirmed(w, in) {
			return
		}
		if s.n.RejoinPending() && in.Address != "" {
			fail(w, "rejoin_pending")
			return
		}
	} else if _, grouped := s.n.Group(); grouped {
		fail(w, "grouped")
		return
	}
	// The operation may time out just after persisting a decision. Keep
	// the response stream alive until enrollment reports that outcome.
	ctx, cancel := context.WithCancel(r.Context())
	d := &dialog{s, ctx, make(chan Event)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		attempt, stop := context.WithTimeout(ctx, 5*time.Minute)
		defer stop()
		u := &newUI{dialog: d}
		err := u.enroll(attempt, in.Address, rejoin)
		if rejoin {
			// Discovery can end before dialing anyone. Invalidate even a
			// token read during the search before reporting the result.
			if s.n.ConsumeRejoinToken(s.n.RejoinToken()) {
				s.events.notify(Event{Type: "devices"})
			}
			d.post(rejoinResult(u.out, err))
		} else {
			result := joinResult(u.out, err, attempt.Err())
			if activate, ok := ctx.Value(joinedKey{}).(func() error); ok && result.Type == "joined" {
				if activate() != nil {
					result = Event{Type: "error", Error: "storage"}
				}
			}
			d.post(result)
		}
	}()
	d.serve(w)
	cancel()
	<-done
}

func rejoinResult(out pair.Outcome, err error) Event {
	switch {
	case out.Status == pair.Joined:
		return Event{Type: "joined", Name: out.Name}
	case out.Status == pair.Waiting:
		return Event{Type: "error", Error: "rejoin_pending"}
	case errors.Is(err, node.ErrRejoinPeer):
		return Event{Type: "error", Error: "rejoin_peer"}
	case errors.Is(err, home.ErrState):
		return Event{Type: "error", Error: "rejoin_state"}
	case errors.Is(err, home.ErrBusy):
		return Event{Type: "error", Error: "busy"}
	default:
		return Event{Type: "error", Error: "rejoin_failed"}
	}
}

func joinResult(out pair.Outcome, err, cause error) Event {
	switch {
	case out.Status == pair.Joined:
		return Event{Type: "joined", Name: out.Name}
	case out.Status == pair.Waiting:
		return Event{Type: "error", Error: "pending"}
	case errors.Is(err, pair.ErrDuplicate):
		return Event{Type: "error", Error: "duplicate_chat"}
	case errors.Is(cause, context.DeadlineExceeded):
		return Event{Type: "error", Error: "expired"}
	case errors.Is(err, home.ErrBusy):
		return Event{Type: "error", Error: "busy"}
	default:
		return Event{Type: "error", Error: "join"}
	}
}

func (u *newUI) enroll(ctx context.Context, address string, rejoin bool) error {
	n := u.s.n
	join := n.Join
	if rejoin {
		join = n.Rejoin
		if n.RejoinPending() {
			return join(ctx, "", u.s.hostname, u)
		}
	} else if _, pending := n.Pending(); pending {
		return n.Query(ctx, u)
	}
	if address != "" {
		return join(ctx, address, u.s.hostname, u)
	}
	ch, unsubscribe := u.s.events.subscribe()
	defer unsubscribe()
	// A failed dial also emits a refresh. Only try new candidates so a
	// stale saved address cannot end discovery or trigger a retry loop.
	tried := make(map[string]bool)
	for {
		addrs := n.SavedAddresses()
		slices.Reverse(addrs)
		addrs = append(addrs, u.s.events.candidates()...)
		for _, addr := range addrs {
			if tried[addr] {
				continue
			}
			tried[addr] = true
			err := join(ctx, addr, u.s.hostname, u)
			// Never retry a handshake once the user has seen digits.
			if err == nil || errors.Is(err, pair.ErrDuplicate) || u.shown || u.out.Status == pair.Waiting || ctx.Err() != nil || errors.Is(err, home.ErrBusy) || errors.Is(err, home.ErrState) {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
		}
	}
}
