package home

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/kitehop-app/kitehop/internal/keystore"
	"github.com/kitehop-app/kitehop/internal/store"
)

// A Slot selects exactly one active Home for a conversation. The caller owns
// that Home. The slot owns the staging Home until Commit hands it over.
type Slot struct {
	mu                sync.Mutex
	dir               string
	keys              keystore.Store
	lock              *os.File
	index             *store.Store
	state             selection
	active, candidate *Home
}

type generation struct {
	Dir     [16]byte // zero is the original, in-place database
	Signing [16]byte
	Storage string
}

type selection struct {
	Group   Group
	Active  generation
	Next    *generation
	History []generation
	// Only signing credentials are retired for an archive. A discarded
	// candidate has no history and can also drop its storage credential.
	Retire *generation
}

func (s *Slot) path(g generation) string {
	if g.Dir == [16]byte{} {
		return s.dir
	}
	return filepath.Join(s.dir, "local", "recovery", hex.EncodeToString(g.Dir[:]))
}

// OpenSlot holds a stable process lock across identity changes. Leave ordinary
// installations in place and create the encrypted index only on first use.
func OpenSlot(ctx context.Context, dir string, keys keystore.Store) (*Slot, *Home, error) {
	return openSlot(ctx, dir, keys, false)
}

// OpenExistingSlot opens only the selected identity of a local history. It
// must never create a replacement home or resume a staged enrollment.
func OpenExistingSlot(ctx context.Context, dir string, keys keystore.Store) (*Slot, *Home, error) {
	return openSlot(ctx, dir, keys, true)
}

func openSlot(ctx context.Context, dir string, keys keystore.Store, existing bool) (*Slot, *Home, error) {
	dir, err := DataDir(dir)
	if err != nil {
		return nil, nil, err
	}
	lock, err := store.OpenLockFile(filepath.Join(dir, "local", "slot.lock"))
	if err != nil {
		return nil, nil, err
	}
	if tryLock(lock) != nil {
		lock.Close()
		return nil, nil, ErrBusy
	}
	s := &Slot{dir: dir, lock: lock, keys: keys}
	if _, err = os.Lstat(filepath.Join(dir, "local", "recovery", "store.db")); err == nil {
		err = s.load(ctx, true)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err == nil {
		s.active, err = s.open(ctx, s.state.Active, existing)
	}
	if err != nil {
		s.Close()
		return nil, nil, err
	}
	if !existing && s.index != nil {
		_ = s.retire(ctx)
		if s.state.Next != nil {
			// A damaged candidate must not take down the current identity.
			// Candidate retries the open and returns the actual error.
			_, _ = s.Candidate(ctx)
		}
	}
	return s, s.active, nil
}

func (s *Slot) load(ctx context.Context, existing bool) error {
	dir := filepath.Join(s.dir, "local", "recovery")
	open := store.Open
	if existing {
		open = store.OpenExisting
	}
	db, err := open(ctx, dir, s.keys)
	if err != nil {
		return err
	}
	var st selection
	err = db.UpdateLocal(ctx, func(tx *store.LocalTx) error {
		b, err := tx.Get("selection")
		if errors.Is(err, sql.ErrNoRows) {
			// Interrupted first creation. No candidate can run until the
			// selection pointing at the original Home has been saved.
			return nil
		}
		if err != nil {
			return err
		}
		if json.Unmarshal(b, &st) != nil || st.Active.Storage == "" ||
			st.Next != nil && (st.Next.Dir == [16]byte{} || st.Next.Dir == st.Active.Dir) {
			return ErrState
		}
		return nil
	})
	if err != nil {
		db.Close()
		return err
	}
	s.index, s.state = db, st
	return nil
}

func (s *Slot) save(ctx context.Context, st selection) error {
	if err := s.index.UpdateLocal(ctx, func(tx *store.LocalTx) error { return put(tx, "selection", st) }); err != nil {
		return err
	}
	s.state = st
	return nil
}

func (s *Slot) open(ctx context.Context, g generation, existing bool) (*Home, error) {
	h, err := open(ctx, s.path(g), s.keys, existing || g.Storage != "")
	if err != nil {
		return nil, err
	}
	if g.Storage != "" {
		group, joined := h.Group()
		if h.db.StorageCredential() != g.Storage || joined && group != s.state.Group ||
			g.Dir == s.state.Active.Dir && (!joined || h.state.Ref != g.Signing) {
			h.Close()
			return nil, ErrState
		}
	}
	return h, nil
}

func (s *Slot) Existing() *Home {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.candidate
}

func (s *Slot) HasCandidate() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Next != nil
}

// RejoinPending reads the slot and its candidate as one snapshot. A directory
// reservation cannot have sent a confirmation. An initialized but unavailable
// candidate might have one outstanding, so don't start another attempt.
func (s *Slot) RejoinPending() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil || s.state.Next == nil || s.state.Next.Storage == "" {
		return false
	}
	h := s.candidate
	if h == nil {
		return true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state.Pending != nil || h.state.Group != nil
}

// Candidate reserves a stable random directory before creating any keys.
// Once initialized, missing data is never interpreted as a new attempt.
func (s *Slot) Candidate(ctx context.Context) (*Home, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return nil, ErrState
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.candidate != nil {
		return s.candidate, nil
	}
	group, ok := s.active.Group()
	if !ok {
		return nil, ErrState
	}
	if s.index == nil {
		if err := s.load(ctx, false); err != nil {
			return nil, err
		}
	}
	if err := s.retire(ctx); err != nil {
		return nil, err
	}
	st := s.state
	if st.Next == nil {
		if st.Active.Storage == "" {
			st.Active = generation{Signing: s.active.state.Ref, Storage: s.active.db.StorageCredential()}
			st.Group = group
		}
		st.Next = new(generation)
		rand.Read(st.Next.Dir[:])
		if err := s.save(ctx, st); err != nil {
			return nil, err
		}
	}
	g := *st.Next
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	h, err := s.open(ctx, g, false)
	if err != nil {
		return nil, err
	}
	if g.Storage == "" || g.Signing != h.state.Ref {
		g.Signing = h.state.Ref
		g.Storage = h.db.StorageCredential()
		st.Next = &g
		// Keep both credential names discoverable even if the caller
		// cancels just after initialization. On a write error the original
		// reservation remains intact and can be opened again.
		if err := s.save(context.WithoutCancel(ctx), st); err != nil {
			h.Close()
			return nil, err
		}
	}
	h.recovery = s
	s.candidate = h
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return h, nil
}

// Commit requires all users of the previous runtime to have drained. The old
// Home remains usable on failure. No operation after save can undo success.
func (s *Slot) Commit(ctx context.Context, old, next *Home) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil || old != s.active || next == nil || next != s.candidate {
		return ErrState
	}
	st := s.state
	group, ok := next.Group()
	if !ok || group != st.Group || next.Key() == nil || next.Key().ID() == old.Key().ID() {
		return ErrState
	}
	next.mu.Lock()
	defer next.mu.Unlock()
	if next.enrolling {
		return ErrBusy
	}
	if err := next.loadKey(ctx); err != nil {
		return err
	}
	// Verify both files at their final paths, not just the open handles.
	if err := s.checkpoint(ctx, old, st.Active); err != nil {
		return err
	}
	if err := s.checkpoint(ctx, next, *st.Next); err != nil {
		return err
	}
	st.Retire = &generation{Signing: st.Active.Signing}
	st.History = append(st.History, st.Active)
	st.Active = *st.Next
	st.Active.Signing = next.state.Ref
	st.Next = nil
	if err := s.save(ctx, st); err != nil {
		return err
	}
	s.active, s.candidate = next, nil
	_ = s.retire(ctx)
	return nil
}

func (s *Slot) checkpoint(ctx context.Context, h *Home, g generation) error {
	if err := h.db.PrepareArchive(ctx); err != nil {
		return err
	}
	a, err := s.archive(ctx, g)
	if err != nil {
		return err
	}
	return a.Close()
}

func (s *Slot) archive(ctx context.Context, g generation) (*store.Archive, error) {
	a, err := store.OpenArchive(ctx, filepath.Join(s.path(g), "local"), s.keys)
	if err != nil {
		return nil, err
	}
	if a.StorageCredential() != g.Storage {
		a.Close()
		return nil, ErrState
	}
	return a, nil
}

func (s *Slot) Abandon(ctx context.Context) error {
	return s.discard(ctx, nil, nil)
}

// An operation on a specific Home must still own the current attempt.
// Acquire the slot before the candidate, including from the enrollment callback.
func (s *Slot) discard(ctx context.Context, expected *Home, invalid *Attempt) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state
	if s.lock == nil || st.Next == nil || st.Next.Storage == "" || expected != nil && expected != s.candidate {
		return ErrState
	}
	discard := *st.Next
	if h := s.candidate; h != nil {
		h.mu.Lock()
		defer h.mu.Unlock()
		if expected != nil && h.state.Pending == nil {
			return ErrState
		}
		if invalid != nil {
			if !h.enrolling || !invalid.Matches(h.state.Pending.Attempt) {
				return ErrState
			}
		} else if h.enrolling {
			return ErrBusy
		}
		discard.Signing = h.state.Ref
	}
	st.Retire, st.Next = &discard, nil
	if err := s.save(ctx, st); err != nil {
		return err
	}
	if h := s.candidate; h != nil {
		s.candidate = nil
		h.state.Pending = nil
		h.key = nil
		if err := h.Close(); err != nil {
			return err
		}
	}
	return s.retire(ctx)
}

// Retire is durable until cleanup succeeds. A crash can repeat a delete,
// but cannot cause a retired credential to become active again.
func (s *Slot) retire(ctx context.Context) error {
	st := s.state
	g := st.Retire
	if g == nil {
		return nil
	}
	for _, name := range []string{credential(g.Signing), g.Storage} {
		if name != "" {
			if err := s.keys.Delete(name); err != nil && !errors.Is(err, keystore.ErrNotFound) {
				return ErrKey
			}
		}
	}
	if g.Dir != [16]byte{} {
		if err := os.RemoveAll(s.path(*g)); err != nil {
			return err
		}
	}
	st.Retire = nil
	return s.save(ctx, st)
}

// Bind the archive snapshot to the caller's active home in the same critical
// section as Commit. Never hold the slot mutex across reads or user callbacks.
func (s *Slot) Archives(ctx context.Context, active *Home, visit func(Group, *store.Archive) error) error {
	s.mu.Lock()
	if s.lock == nil || s.active != active {
		s.mu.Unlock()
		return ErrState
	}
	history, group := slices.Clone(s.state.History), s.state.Group
	s.mu.Unlock()
	for _, g := range history {
		a, err := s.archive(ctx, g)
		if err != nil {
			return err
		}
		err = visit(group, a)
		if err = errors.Join(err, a.Close()); err != nil {
			return err
		}
	}
	return nil
}

// A crash can leave a candidate database initialized before its credential
// references reached the slot index. Inspect only that existing database,
// without creating a home, loading a signing key or resuming enrollment.
func (s *Slot) reservedCredentials(g generation) (generation, error) {
	dir := filepath.Join(s.path(g), "local")
	if _, err := os.Lstat(filepath.Join(dir, "store.db")); errors.Is(err, os.ErrNotExist) {
		return g, nil
	} else if err != nil {
		return g, err
	}
	ctx := context.Background()
	db, err := store.OpenExisting(ctx, dir, s.keys)
	if err != nil {
		return g, err
	}
	g.Storage = db.StorageCredential()
	err = db.UpdateLocal(ctx, func(tx *store.LocalTx) error {
		st, err := readState(tx)
		if errors.Is(err, sql.ErrNoRows) {
			return nil // No device credential has been reserved yet.
		}
		g.Signing = st.Ref
		return err
	})
	return g, errors.Join(err, db.Close())
}

// CredentialNames returns slot-relative names for erasure after shutdown.
// A nil result means an interrupted reservation could not be inspected.
// An archive need not have been opened in this process, and there may be
// a staged identity or an interrupted credential retirement.
func (s *Slot) CredentialNames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var names []string
	add := func(g generation) {
		if g.Signing != [16]byte{} {
			names = append(names, credential(g.Signing))
		}
		if g.Storage != "" {
			names = append(names, g.Storage)
		}
	}
	for _, h := range []*Home{s.active, s.candidate} {
		if h != nil {
			h.mu.Lock()
			add(generation{Signing: h.state.Ref, Storage: h.db.StorageCredential()})
			if h.state.Retire != nil {
				names = append(names, credential(*h.state.Retire))
			}
			h.mu.Unlock()
		}
	}
	if s.index != nil {
		names = append(names, s.index.StorageCredential())
		add(s.state.Active)
		for _, g := range s.state.History {
			// Archive signing keys have already been retired. Any
			// unfinished deletion is also recorded in Retire.
			add(generation{Storage: g.Storage})
		}
		if next := s.state.Next; next != nil {
			g := *next
			if g.Storage == "" {
				var err error
				g, err = s.reservedCredentials(g)
				if err != nil {
					return nil
				}
			}
			add(g)
		}
		if s.state.Retire != nil {
			add(*s.state.Retire)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// Close is called after closing the active Home.
func (s *Slot) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	if s.candidate != nil {
		err = s.candidate.Close()
		s.candidate = nil
	}
	if s.index != nil {
		err = errors.Join(err, s.index.Close())
	}
	err = errors.Join(err, s.lock.Close())
	s.lock = nil
	return err
}
