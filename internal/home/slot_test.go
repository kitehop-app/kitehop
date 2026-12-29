package home

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kitehop-app/kitehop/internal/keystore"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/store"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

type slotKeys struct {
	values      map[string][]byte
	blockDelete string
	onSet       func(string)
}

func (k *slotKeys) Set(name string, b []byte) error {
	k.values[name] = b
	if k.onSet != nil {
		k.onSet(name)
	}
	return nil
}
func (k *slotKeys) Get(name string) ([]byte, error) {
	if b, ok := k.values[name]; ok {
		return b, nil
	}
	return nil, keystore.ErrNotFound
}
func (k *slotKeys) Delete(name string) error {
	if name == k.blockDelete {
		return ErrKey
	}
	if _, ok := k.values[name]; !ok {
		return keystore.ErrNotFound
	}
	delete(k.values, name)
	return nil
}
func (*slotKeys) IsFallback() bool { return false }

func checkSlot(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func createSlot(t *testing.T) (*Slot, *Home, *slotKeys) {
	t.Helper()
	keys := &slotKeys{values: make(map[string][]byte)}
	s, h, err := OpenSlot(t.Context(), t.TempDir(), keys)
	checkSlot(t, err)
	_, err = h.CreateGroup(t.Context(), "first")
	checkSlot(t, err)
	return s, h, keys
}

func stage(t *testing.T, s *Slot, old *Home) *Home {
	t.Helper()
	h, err := s.Candidate(t.Context())
	checkSlot(t, err)
	g, _ := old.Group()
	a := Attempt{OldID: old.Key().ID(), NewID: h.Key().ID()}
	p := Pending{Attempt: a, Address: "127.0.0.1:47893", Context: record.PairContext(g.ID, g.RootID)}
	err = h.WithEnrollment(false, func(*record.Key, Pending) error { return h.Wait(t.Context(), p) })
	checkSlot(t, err)
	return h
}

func finish(t *testing.T, old, next *Home) {
	t.Helper()
	g, _ := old.Group()
	rows, err := old.db.Devices(t.Context())
	checkSlot(t, err)
	var raw []*pb.Record
	for _, r := range rows {
		raw = append(raw, &pb.Record{Header: r.Header, Signature: r.Signature, Payload: r.Payload})
	}
	add, err := old.Key().NewDeviceAdd(g.ID, 1, next.Key().SPKI(), "next")
	checkSlot(t, err)
	set, err := link.VerifyDevices(g.ID, g.RootID, append(raw, add.Proto()))
	checkSlot(t, err)
	err = next.WithEnrollment(true, func(_ *record.Key, p Pending) error { return next.Join(t.Context(), p.Attempt, g, set) })
	checkSlot(t, err)
}

func TestSlotPublication(t *testing.T) {
	ctx := t.Context()
	s, old, keys := createSlot(t)
	dir := s.dir
	if len(keys.values) != 2 || s.HasCandidate() {
		t.Fatal("ordinary startup created extra credentials")
	}
	oldID := old.Key().ID()
	oldCred := credential(old.state.Ref)
	group, _ := old.Group()
	checkSlot(t, old.SaveAddresses(ctx, []string{"127.0.0.1:45873"}))
	next := stage(t, s, old)
	newID := next.Key().ID()
	if newID == oldID {
		t.Fatal("reused identity")
	}
	if addr, err := next.Addresses(ctx); err != nil || len(addr) != 0 {
		t.Fatal("inherited address", err)
	}
	if err := s.Commit(ctx, old, next); !errors.Is(err, ErrState) {
		t.Fatal("published pending", err)
	}
	checkSlot(t, old.Close())
	checkSlot(t, s.Close())

	s, old, err := OpenSlot(ctx, dir, keys)
	checkSlot(t, err)
	next = s.Existing()
	if next == nil || next.Key().ID() != newID || old.Key().ID() != oldID {
		t.Fatal("lost pending candidate or active identity")
	}
	finish(t, old, next)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Commit(canceled, old, next); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled commit", err)
	}
	checkSlot(t, old.Close())
	checkSlot(t, s.Close())

	s, old, err = OpenSlot(ctx, dir, keys)
	checkSlot(t, err)
	next = s.Existing()
	if old.Key().ID() != oldID || next == nil || next.AdmittedBy() != oldID || next.AdmittedAddress() != "127.0.0.1:47893" || next.Key().ID() != newID {
		t.Fatal("premature activation on restart")
	}
	raw := keys.values[s.state.Next.Storage]
	delete(keys.values, s.state.Next.Storage)
	if err := s.Commit(ctx, old, next); !errors.Is(err, store.ErrKeyMissing) {
		t.Fatal("published unusable home", err)
	}
	keys.values[s.state.Next.Storage] = raw
	if _, err := old.Addresses(ctx); err != nil || keys.values[oldCred] == nil || len(s.state.History) > 0 {
		t.Fatal("old state not usable after failed commit", err)
	}
	keys.blockDelete = oldCred
	checkSlot(t, s.Commit(ctx, old, next))
	checkSlot(t, old.Close())
	if _, _, err := OpenSlot(ctx, dir, keys); !errors.Is(err, ErrBusy) {
		t.Fatal("lost slot lock", err)
	}
	checkSlot(t, next.Close())
	checkSlot(t, s.Close())
	keys.blockDelete = ""
	s, active, err := OpenSlot(ctx, dir, keys)
	checkSlot(t, err)
	if s.HasCandidate() || s.Existing() != nil || active.Key().ID() != newID || keys.values[oldCred] != nil {
		t.Fatal("lost switch or pending retirement")
	}
	n := 0
	checkSlot(t, s.Archives(ctx, active, func(g Group, a *store.Archive) error {
		n++
		rows, err := a.Devices(ctx)
		checkSlot(t, err)
		if g != group || s.HasCandidate() || len(rows) != 1 || rows[0].Author != oldID {
			t.Fatal("wrong archive snapshot")
		}
		return nil
	}))
	if n != 1 {
		t.Fatal("expected one archive")
	}
	checkSlot(t, active.Close())
	checkSlot(t, s.Close())
	checkSlot(t, os.Remove(filepath.Join(s.path(s.state.Active), "local", "store.db")))
	if _, _, err := OpenSlot(ctx, dir, keys); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("recreated missing active store", err)
	}
}

func TestSlotAbandon(t *testing.T) {
	ctx := t.Context()
	s, h, keys := createSlot(t)
	c := stage(t, s, h)
	id := c.Key().ID()
	p := credential(c.state.Ref)
	d := s.path(*s.state.Next)
	checkSlot(t, h.Close())
	checkSlot(t, s.Close())
	delete(keys.values, p)
	s, h, err := OpenSlot(ctx, s.dir, keys)
	checkSlot(t, err)
	defer s.Close()
	defer h.Close()
	if !s.HasCandidate() || s.Existing() != nil || !s.RejoinPending() {
		t.Fatal("unavailable candidate lost")
	}
	if _, err := s.Candidate(ctx); !errors.Is(err, ErrKey) {
		t.Fatal("missing credential recreated", err)
	}
	checkSlot(t, s.Abandon(ctx))
	if _, err := os.Stat(d); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("abandoned directory", err)
	}
	for i := 0; i < 3; i++ {
		c = stage(t, s, h)
		if c.Key().ID() == id {
			t.Fatal("reused abandoned identity")
		}
		id = c.Key().ID()
		if i%2 == 0 {
			finish(t, h, c)
		}
		checkSlot(t, s.Abandon(ctx))
		if s.HasCandidate() || s.Existing() != nil || len(keys.values) != 3 {
			t.Fatal("abandoned keys", len(keys.values))
		}
	}
}

func TestSlotInterruptedReservation(t *testing.T) {
	for _, failure := range []string{"cancel creation", "index write"} {
		t.Run(failure, func(t *testing.T) {
			ctx := t.Context()
			s, h, keys := createSlot(t)
			attempt, cancel := context.WithCancel(ctx)
			defer cancel()
			var signing string
			keys.onSet = func(name string) {
				if !strings.HasPrefix(name, "device/") {
					return
				}
				signing = name
				if failure == "cancel creation" {
					cancel()
				} else {
					// The reservation is durable. Fail only the write that
					// would attach credential names to it.
					checkSlot(t, s.index.Close())
				}
			}
			_, err := s.Candidate(attempt)
			keys.onSet = nil
			if err == nil || signing == "" || !s.HasCandidate() || s.RejoinPending() || s.state.Next.Storage != "" {
				t.Fatalf("interrupted initialization reported pending: %v", err)
			}
			if !slices.Equal(s.CredentialNames(), slices.Sorted(maps.Keys(keys.values))) {
				t.Fatal("missing credentials from interrupted reservation")
			}
			if failure == "cancel creation" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			dir := s.state.Next.Dir
			if err := s.Abandon(ctx); !errors.Is(err, ErrState) || !s.HasCandidate() || len(keys.values) != 5 {
				t.Fatalf("discarded incomplete reservation: %v", err)
			}
			if failure == "index write" {
				checkSlot(t, h.Close())
				checkSlot(t, s.Close())
				s, h, err = OpenSlot(ctx, s.dir, keys)
				checkSlot(t, err)
			}
			defer s.Close()
			defer h.Close()
			next, err := s.Candidate(ctx)
			checkSlot(t, err)
			if s.RejoinPending() || s.state.Next.Dir != dir || credential(next.state.Ref) != signing || len(keys.values) != 5 {
				t.Fatal("retry did not reuse reserved credentials")
			}
			checkSlot(t, s.Abandon(ctx))
			if len(keys.values) != 3 || keys.values[signing] != nil {
				t.Fatal("abandoned reservation leaked credentials")
			}
		})
	}
}

func TestInvalidCandidateRetiresWithoutRotation(t *testing.T) {
	ctx := t.Context()
	s, h, keys := createSlot(t)
	defer s.Close()
	defer h.Close()
	next := stage(t, s, h)
	discard := *s.state.Next
	if !s.RejoinPending() {
		t.Fatal("lost pending attempt")
	}
	keys.blockDelete = credential(discard.Signing)
	err := next.WithEnrollment(true, func(_ *record.Key, p Pending) error {
		wrong := p.Attempt
		wrong.Commitment[0] ^= 1
		if err := next.Invalid(ctx, wrong); !errors.Is(err, ErrState) {
			t.Fatal("accepted wrong attempt", err)
		}
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if err := next.Invalid(canceled, p.Attempt); !errors.Is(err, context.Canceled) || !s.RejoinPending() {
			t.Fatal("lost pending attempt on write failure", err)
		}
		return next.Invalid(ctx, p.Attempt)
	})
	if !errors.Is(err, ErrKey) || s.HasCandidate() || s.RejoinPending() || next.Key() != nil || len(keys.values) != 5 {
		t.Fatalf("invalid identity not detached before cleanup: %v", err)
	}
	if _, waiting := next.Pending(); waiting || s.state.Retire == nil || *s.state.Retire != discard {
		t.Fatal("lost durable retirement")
	}
	if !slices.Equal(s.CredentialNames(), slices.Sorted(maps.Keys(keys.values))) {
		t.Fatal("lost discarded candidate credentials while retirement was blocked")
	}
	keys.blockDelete = ""
	fresh := stage(t, s, h)
	if fresh.state.Ref == discard.Signing || keys.values[credential(discard.Signing)] != nil || keys.values[discard.Storage] != nil {
		t.Fatal("invalid credentials survived retry")
	}
	if err := next.Abandon(ctx); !errors.Is(err, ErrState) || s.Existing() != fresh || !s.RejoinPending() {
		t.Fatal("stale candidate affected new attempt", err)
	}
	checkSlot(t, s.Abandon(ctx))
	if len(keys.values) != 3 {
		t.Fatal("extra signing credential")
	}
}

func TestSuccessiveArchives(t *testing.T) {
	ctx := t.Context()
	s, active, keys := createSlot(t)
	for range 2 {
		next := stage(t, s, active)
		finish(t, active, next)
		if !s.RejoinPending() {
			t.Fatal("lost unpublished admission")
		}
		checkSlot(t, s.Commit(ctx, active, next))
		if err := s.Archives(ctx, active, func(Group, *store.Archive) error {
			t.Fatal("retired reader saw a new archive")
			return nil
		}); !errors.Is(err, ErrState) {
			t.Fatal(err)
		}
		checkSlot(t, active.Close())
		active = next
	}
	checkSlot(t, active.Close())
	checkSlot(t, s.Close())
	if err := s.Archives(ctx, active, func(Group, *store.Archive) error { t.Fatal("opened a closed slot"); return nil }); !errors.Is(err, ErrState) {
		t.Fatal(err)
	}
	s, active, err := OpenSlot(ctx, s.dir, keys)
	checkSlot(t, err)
	defer s.Close()
	defer active.Close()
	count := 0
	checkSlot(t, s.Archives(ctx, active, func(_ Group, a *store.Archive) error {
		g := s.state.History[count]
		count++
		rows, err := a.Devices(ctx)
		checkSlot(t, err)
		if len(rows) != count || keys.values[g.Storage] == nil || keys.values[credential(g.Signing)] != nil {
			t.Fatal("archive or its credential was not retired correctly")
		}
		return nil
	}))
	if count != 2 || s.RejoinPending() {
		t.Fatal("expected two archives and no pending admission")
	}
}

func TestLocalHistoryCredentialNames(t *testing.T) {
	for _, pending := range []bool{false, true} {
		ctx := t.Context()
		s, active, keys := createSlot(t)
		candidate := stage(t, s, active)
		if !pending {
			finish(t, active, candidate)
			keys.blockDelete = credential(active.state.Ref)
			checkSlot(t, s.Commit(ctx, active, candidate))
			checkSlot(t, active.Close())
			active = candidate
		}
		want := slices.Sorted(maps.Keys(keys.values))
		checkSlot(t, active.Close())
		checkSlot(t, s.Close())
		keys.blockDelete = ""
		local, h, err := OpenExistingSlot(ctx, s.dir, keys)
		checkSlot(t, err)
		if local.Existing() != nil || !slices.Equal(want, slices.Sorted(maps.Keys(keys.values))) {
			t.Fatal("local history resumed a staged enrollment or changed credentials")
		}
		if !slices.Equal(want, local.CredentialNames()) {
			t.Fatal("incomplete credential references after restart")
		}
		checkSlot(t, h.Close())
		checkSlot(t, local.Close())
	}
}

func TestLocalHistoryDoesNotInitializeMissingDatabase(t *testing.T) {
	keys := &slotKeys{values: make(map[string][]byte)}
	if _, _, err := OpenExistingSlot(t.Context(), t.TempDir(), keys); !errors.Is(err, os.ErrNotExist) || len(keys.values) != 0 {
		t.Fatal("created replacement credentials or database", err)
	}
}
