package home

import (
	"context"
	"crypto/rand"
	"crypto/subtle"

	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/record"
)

type Attempt struct {
	OldID, NewID, Commitment [32]byte
}

func (a Attempt) Matches(b Attempt) bool {
	return subtle.ConstantTimeCompare(a.Commitment[:], b.Commitment[:]) == 1 && a.OldID == b.OldID && a.NewID == b.NewID
}

type Pending struct {
	Attempt
	Address string
	Context [32]byte
	Restore bool `json:",omitempty"`
}

func (h *Home) Pending() (Pending, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state.Pending == nil {
		return Pending{}, false
	}
	return *h.state.Pending, true
}

// WithEnrollment pins the identity for one outgoing connection. Only a query
// may run while a previous confirmation might have reached the other device.
func (h *Home) WithEnrollment(query bool, run func(*record.Key, Pending) error) error {
	h.mu.Lock()
	if h.enrolling || h.state.Group != nil || (h.state.Pending != nil) != query || h.key == nil {
		h.mu.Unlock()
		return ErrState
	}
	h.enrolling = true
	key := h.key
	var p Pending
	if query {
		p = *h.state.Pending
	}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.enrolling = false
		h.mu.Unlock()
	}()
	return run(key, p)
}

func (h *Home) Wait(ctx context.Context, p Pending) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.state
	if !h.enrolling || st.Pending != nil || st.Group != nil || p.NewID != st.DeviceID || p.Address == "" {
		return ErrState
	}
	st.Pending = &p
	return h.save(ctx, st, nil)
}

// Join installs a complete, verified response and clears the wait atomically.
func (h *Home) Join(ctx context.Context, attempt Attempt, g Group, set *link.DeviceSet) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.state
	binding := record.PairContext(g.ID, g.RootID)
	if !h.enrolling || st.Pending == nil || !attempt.Matches(st.Pending.Attempt) ||
		subtle.ConstantTimeCompare(binding[:], st.Pending.Context[:]) != 1 ||
		!set.Members.Current[attempt.NewID] || !set.Members.Current[attempt.OldID] {
		return ErrState
	}
	if h.recovery != nil {
		st.AdmittedAddress = st.Pending.Address
	}
	st.Group, st.Pending = &g, nil
	st.AdmittedBy = &attempt.OldID
	return h.save(ctx, st, set.Rows)
}

// AdmittedBy identifies the peer that returned the verified enrollment.
func (h *Home) AdmittedBy() [32]byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state.AdmittedBy != nil {
		return *h.state.AdmittedBy
	}
	return [32]byte{}
}

// AdmittedAddress is the original recovery target if publication was
// interrupted after admission. It is not a saved dial preference.
func (h *Home) AdmittedAddress() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state.AdmittedAddress
}

// NotCommitted is the only negative answer that permits keeping the key.
func (h *Home) NotCommitted(ctx context.Context, a Attempt) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.state
	if !h.enrolling || st.Pending == nil || !a.Matches(st.Pending.Attempt) {
		return ErrState
	}
	st.Pending = nil
	return h.save(ctx, st, nil)
}

func (h *Home) Invalid(ctx context.Context, a Attempt) error {
	if h.recovery != nil {
		// An invalid recovery candidate has no other purpose. Discard it
		// through its owner rather than rotating a key behind the index.
		return h.recovery.discard(ctx, h, &a)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.enrolling || h.state.Pending == nil || !a.Matches(h.state.Pending.Attempt) {
		return ErrState
	}
	return h.reset(ctx)
}

// Abandon forgets a pending enrollment, not a group. An interrupted credential
// rotation must finish on reopen before this identity can be used again.
func (h *Home) Abandon(ctx context.Context) error {
	if h.recovery != nil {
		return h.recovery.discard(ctx, h, nil)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.enrolling || h.state.Pending == nil {
		return ErrState
	}
	return h.reset(ctx)
}

func (h *Home) reset(ctx context.Context) error {
	old := h.state.Ref
	st := state{Retire: &old}
	rand.Read(st.Ref[:])
	if err := h.save(ctx, st, nil); err != nil {
		return err
	}
	h.key = nil
	return h.loadKey(ctx)
}

// AcceptInvitation installs an already authenticated grant in a fresh
// conversation. There is no undecided user prompt to journal. All device
// records and the local membership become durable in the same transaction.
func (h *Home) AcceptInvitation(ctx context.Context, g Group, source [32]byte, set *link.DeviceSet) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.state
	if h.enrolling || h.recovery != nil || st.Group != nil || st.Pending != nil || h.key == nil ||
		source == st.DeviceID || !set.Members.Current[st.DeviceID] || !set.Members.Current[source] || !set.AddedBy(source, st.DeviceID) {
		return ErrState
	}
	st.Group = &g
	st.AdmittedBy = &source
	return h.save(ctx, st, set.Rows)
}
