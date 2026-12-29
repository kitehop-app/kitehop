package pair

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/keystore"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

// A private test backend shared with the crash-test process, not the OS keyring.
type vault struct {
	dir        string
	failDelete bool
	failSet    bool
}

func (v *vault) IsFallback() bool { return false }
func (v *vault) path(k string) string {
	return filepath.Join(v.dir, fmt.Sprintf("%x", sha256.Sum256([]byte(k))))
}
func (v *vault) Get(k string) ([]byte, error) {
	b, err := os.ReadFile(v.path(k))
	if os.IsNotExist(err) {
		return nil, keystore.ErrNotFound
	}
	return b, err
}
func (v *vault) Set(k string, b []byte) error {
	if v.failSet {
		return errors.New("credential service unavailable")
	}
	return os.WriteFile(v.path(k), b, 0o600)
}
func (v *vault) Delete(k string) error {
	if v.failDelete {
		return errors.New("credential service unavailable")
	}
	err := os.Remove(v.path(k))
	if os.IsNotExist(err) {
		return keystore.ErrNotFound
	}
	return err
}
func (v *vault) contains(t *testing.T, k *record.Key) bool {
	t.Helper()
	raw, err := k.Bytes()
	must(t, err)
	files, err := os.ReadDir(v.dir)
	must(t, err)
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(v.dir, f.Name()))
		must(t, err)
		if bytes.Equal(b, raw) {
			return true
		}
	}
	return false
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out")
		var zero T
		return zero
	}
}

type device struct {
	*home.Home
	keys *vault
	dir  string
}

func fresh(t *testing.T, root string) *device {
	t.Helper()
	d := &device{dir: t.TempDir(), keys: &vault{dir: t.TempDir()}}
	d.reopen(t)
	t.Cleanup(func() {
		if d.Home != nil {
			if err := d.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	if root != "" {
		_, err := d.CreateGroup(t.Context(), root)
		must(t, err)
	}
	return d
}
func (d *device) reopen(t *testing.T) {
	t.Helper()
	if d.Home != nil {
		must(t, d.Close())
	}
	h, err := home.Open(t.Context(), d.dir, d.keys)
	must(t, err)
	d.Home = h
}
func (d *device) check(t *testing.T, grouped, waiting bool, count int) {
	t.Helper()
	_, hasGroup := d.Group()
	_, hasPending := d.Pending()
	cfg := d.Config()
	if grouped != hasGroup || waiting != hasPending || (cfg.Store != nil) != grouped {
		t.Fatalf("grouped=%v pending=%v", hasGroup, hasPending)
	}
	if grouped {
		m, err := link.New(t.Context(), cfg)
		must(t, err)
		if len(m.Members().Current) != count {
			t.Fatalf("members=%d, want %d", len(m.Members().Current), count)
		}
	}
}

type interaction struct {
	codes            chan string
	entered, cleared chan struct{}
	matched          atomic.Bool
	displayErr       error
	confirmations    atomic.Int32
	old, new         chan Outcome
	input            func(context.Context) (string, error)
	show             func(string)
	confirm          func(context.Context) (bool, error)
	onAdded          func()
}

func user() *interaction {
	return &interaction{codes: make(chan string, 8), entered: make(chan struct{}, 8), cleared: make(chan struct{}, 8),
		old: make(chan Outcome, 16), new: make(chan Outcome, 16)}
}
func (u *interaction) Input(ctx context.Context) (string, error) {
	u.entered <- struct{}{}
	defer func() { u.cleared <- struct{}{} }()
	if u.input != nil {
		return u.input(ctx)
	}
	select {
	case digits := <-u.codes:
		return digits, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
func (u *interaction) Matched(context.Context) error {
	u.matched.Store(true)
	return u.displayErr
}
func (u *interaction) ShowCode(code string) {
	if u.show != nil {
		u.show(code)
		return
	}
	u.codes <- code
}
func (u *interaction) Confirm(ctx context.Context) (bool, error) {
	u.confirmations.Add(1)
	if u.confirm != nil {
		return u.confirm(ctx)
	}
	return u.matched.Load(), nil
}
func (u *interaction) Result(r Outcome) {
	if r.Status == Added && u.onAdded != nil {
		u.onAdded()
	}
	if r.Status == Added || r.Status == DoNotConfirm {
		u.old <- r
	} else {
		u.new <- r
	}
}

type listener struct {
	*link.Manager
	addr string
	stop func()
	errs chan error
}

func listen(t *testing.T, cfg link.Config, addr string) *listener {
	t.Helper()
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	l, err := net.Listen("tcp", addr)
	must(t, err)
	errs := make(chan error, 32)
	cfg.OnError = func(_ net.Addr, err error) { errs <- err }
	m, err := link.New(t.Context(), cfg)
	must(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- m.Serve(ctx, l) }()
	stop := sync.OnceFunc(func() {
		cancel()
		if err := await(t, done); !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})
	t.Cleanup(stop)
	return &listener{m, l.Addr().String(), stop, errs}
}
func handlers(d *device, o *Server) link.Config {
	cfg := d.Config()
	cfg.Handlers.Pair, cfg.Handlers.Result = o.Pair, o.Result
	return cfg
}
func start(t *testing.T, d *device, u *interaction) (*Server, *listener) {
	t.Helper()
	o := NewServer(d.Home, u)
	must(t, o.OpenWindow(t.Context()))
	return o, listen(t, handlers(d, o), "")
}
func dial(ctx context.Context, k *record.Key, l *listener, p wire.Purpose, expected *link.ID, handler link.Handler) error {
	cfg := link.Config{Key: k, Handlers: link.Handlers{Pair: handler, Result: handler}}
	m, err := link.New(ctx, cfg)
	if err != nil {
		return err
	}
	return m.Dial(ctx, p, l.addr, expected)
}
func waitPacket(ctx context.Context, s *link.Session) error {
	_, err := receive(ctx, s)
	if err == nil {
		return errors.New("unexpected packet")
	}
	return err
}
func wantCode(t *testing.T, err error, code wire.Code) {
	t.Helper()
	if !errors.Is(err, code) && !errors.Is(err, wire.RemoteError{Code: code}) {
		t.Fatalf("got %v, want %v", err, code)
	}
}
func sendCommit(ctx context.Context, s *link.Session, c [32]byte) ([32]byte, error) {
	if err := s.Send(&pb.Packet{Body: &pb.Packet_PairCommit{PairCommit: c[:]}}); err != nil {
		return [32]byte{}, err
	}
	p, err := receive(ctx, s)
	if err != nil {
		return [32]byte{}, err
	}
	if p.GetPairNonce() == nil {
		return [32]byte{}, wire.Protocol
	}
	return [32]byte(p.GetPairNonce()), nil
}

func TestHomeLockPrecedesStore(t *testing.T) {
	d := fresh(t, "")
	other := &vault{dir: t.TempDir()}
	if _, err := home.Open(t.Context(), d.dir, other); !errors.Is(err, home.ErrBusy) {
		t.Errorf("second open with missing credentials: got %v, want ErrBusy", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := home.Open(ctx, d.dir, d.keys); !errors.Is(err, home.ErrBusy) {
		t.Errorf("second open with canceled database query: got %v, want ErrBusy", err)
	}
	must(t, d.Close())
	d.Home = nil
	if _, err := home.Open(t.Context(), d.dir, other); !errors.Is(err, store.ErrKeyMissing) {
		t.Fatalf("expected a missing storage key, got %v", err)
	}
	d.reopen(t) // A failed store open must release the lock.
}

func TestRejectUnsafeHomeLock(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions and symlinks")
	}
	for _, kind := range []string{"shared", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			local := filepath.Join(dir, "local")
			must(t, os.Mkdir(local, 0o700))
			path := filepath.Join(local, "home.lock")
			if kind == "shared" {
				must(t, os.WriteFile(path, nil, 0o600))
				must(t, os.Chmod(path, 0o644))
			} else {
				must(t, os.Symlink(filepath.Join(dir, "target"), path))
			}
			if h, err := home.Open(t.Context(), dir, &vault{dir: t.TempDir()}); err == nil {
				h.Close()
				t.Error("accepted unsafe lock")
			}
			for _, p := range []string{filepath.Join(local, "store.db"), filepath.Join(dir, "target")} {
				if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("unexpected file at %s: %v", p, err)
				}
			}
		})
	}
}

func TestJoinThroughMember(t *testing.T) {
	a, b, c := fresh(t, "one"), fresh(t, ""), fresh(t, "")
	id := a.Key().ID()
	a.reopen(t)
	if a.Key().ID() != id {
		t.Fatal("identity changed")
	}
	for i, tc := range []struct {
		old, next *device
		from, to  string
	}{{a, b, "one", "two"}, {b, c, "two", "three"}} {
		u := user()
		_, l := start(t, tc.old, u)
		must(t, Join(t.Context(), tc.next.Home, l.addr, tc.to, u))
		if got := await(t, u.new); got != (Outcome{Status: Joined, Name: tc.from, Members: i + 2}) {
			t.Fatal("wrong join outcome")
		}
		if got := await(t, u.old); got.Status != Added || got.Name != tc.to || u.confirmations.Load() != 1 {
			t.Fatal("missing match or addition")
		}
		if !l.Members().Current[tc.next.Key().ID()] {
			t.Fatal("live manager not updated")
		}
		tc.next.reopen(t)
		tc.next.check(t, true, false, i+2)
		if g, _ := tc.next.Group(); g.RootID != id {
			t.Fatal("changed root")
		}
		l.stop()
	}
}

func TestWindowBeforeMembership(t *testing.T) {
	d, n := fresh(t, "old"), fresh(t, "")
	o := NewServer(d.Home, user())
	l := listen(t, handlers(d, o), "")
	g, _ := d.Group()
	r, err := d.Key().NewDeviceRemove(g.ID, 1, n.Key().ID(), nil)
	must(t, err)
	must(t, l.ApplyDevices(t.Context(), r.Proto()))
	try := func() error { return dial(t.Context(), n.Key(), l, wire.Pair, nil, waitPacket) }
	wantCode(t, try(), wire.Busy)
	must(t, o.OpenWindow(t.Context()))
	_, a, err := o.begin(t.Context())
	must(t, err)
	wantCode(t, try(), wire.Busy)
	o.finish(a)
	wantCode(t, try(), wire.Membership)
}

func TestAdmissionBudget(t *testing.T) {
	d, n := fresh(t, "old"), fresh(t, "")
	u := user()
	o, l := start(t, d, u)
	if !errors.Is(o.OpenWindow(t.Context()), wire.Busy) {
		t.Fatal("window renewed")
	}
	for range 3 {
		err := dial(t.Context(), n.Key(), l, wire.Pair, nil, func(ctx context.Context, s *link.Session) error {
			if _, err := receive(ctx, s); err != nil {
				return err
			}
			var c [32]byte
			rand.Read(c[:])
			_, err := sendCommit(ctx, s, c)
			return err
		})
		must(t, err)
		await(t, l.errs)
		if await(t, u.old).Status != DoNotConfirm {
			t.Fatal("missing warning")
		}
	}
	wantCode(t, dial(t.Context(), n.Key(), l, wire.Pair, nil, waitPacket), wire.Busy)
	must(t, o.OpenWindow(t.Context()))
	l.stop()
	d.reopen(t)
	l = listen(t, handlers(d, NewServer(d.Home, u)), "")
	wantCode(t, dial(t.Context(), n.Key(), l, wire.Pair, nil, waitPacket), wire.Busy)
}

func TestMissingDisplayReceipt(t *testing.T) {
	d, n := fresh(t, "old"), fresh(t, "")
	u := user()
	u.displayErr = context.Canceled
	_, l := start(t, d, u)
	// Leave the link and window alive. Only the missing display receipt
	// prevents the peer from asking the user to confirm.
	wantCode(t, Join(t.Context(), n.Home, l.addr, "new", u), wire.PairFailed)
	if !u.matched.Load() || u.confirmations.Load() != 0 || await(t, u.old).Status != DoNotConfirm {
		t.Fatal("peer could confirm a match without a display receipt")
	}
	n.check(t, false, false, 0)
	d.check(t, true, false, 1)
}

func TestThirdAttemptAndPromptLifetime(t *testing.T) {
	d, n := fresh(t, "old"), fresh(t, "")
	u := user()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	u.show = func(string) {}
	_, l := start(t, d, u)
	done := make(chan error, 1)
	go func() { done <- Join(ctx, n.Home, l.addr, "new", u) }()
	await(t, u.entered)
	wantCode(t, dial(t.Context(), n.Key(), l, wire.Pair, nil, waitPacket), wire.Busy)
	await(t, l.errs)
	cancel()
	if await(t, done) == nil {
		t.Fatal("canceled join succeeded")
	}
	await(t, u.cleared)
	await(t, l.errs)
	if u.confirmations.Load() != 0 {
		t.Fatal("premature confirmation")
	}
	u.show = func(string) { u.codes <- "not digits" }
	wantCode(t, Join(t.Context(), n.Home, l.addr, "new", u), wire.PairFailed)
	await(t, l.errs)
	if u.confirmations.Load() != 0 {
		t.Fatal("confirmation after mismatch")
	}
	u.show = nil
	must(t, Join(t.Context(), n.Home, l.addr, "new", u))
	n.check(t, true, false, 2)
	wantCode(t, dial(t.Context(), n.Key(), l, wire.Pair, nil, waitPacket), wire.Busy)
}

type restoringInviter struct{ *interaction }

func (restoringInviter) CanRestore() bool { return true }

func TestRestoreIsExplicitAndBoundToCommit(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		supported, request, cancel bool
	}{
		{"requested", true, true, false},
		{"normal", true, false, false},
		{"declined", true, true, true},
		{"unsupported", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old, incoming := fresh(t, "Owner"), fresh(t, "")
			ui := user()
			var offer OldUI = ui
			if tc.supported {
				offer = restoringInviter{ui}
			}
			if tc.cancel {
				ui.confirm = func(context.Context) (bool, error) { return false, nil }
			}
			server := NewServer(old.Home, offer)
			must(t, server.OpenWindow(t.Context()))
			l := listen(t, handlers(old, server), "")
			ctx := t.Context()
			if tc.request {
				ctx = RequestRestore(ctx)
			}
			err := Join(ctx, incoming.Home, l.addr, "Phone", ui)
			out := await(t, ui.old)
			if tc.cancel || !tc.supported {
				if err == nil || out.Status == Added || out.Restore || l.Members().Current[incoming.Key().ID()] {
					t.Fatal("failed attempt created a request")
				}
				if !tc.supported && (!errors.Is(err, ErrRestoreUnavailable) || ui.confirmations.Load() != 0) {
					t.Fatalf("no support: %v", err)
				}
				if _, pending := incoming.Pending(); pending {
					t.Fatal("unexpected pending result")
				}
				return
			}
			must(t, err)
			if out.Status != Added || out.Restore != tc.request || !l.Members().Current[incoming.Key().ID()] {
				t.Fatal("wrong admission")
			}
			if out.Restore && (out.AddedID != incoming.Key().ID() || out.Inviter != old.Key().ID()) {
				t.Fatal("wrong binding")
			}
		})
	}
}
