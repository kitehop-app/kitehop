package clipboard

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kitehop-app/kitehop/internal/relay"
)

type blocked struct {
	version                      atomic.Uint64
	ready, read, release, closed chan struct{}
	once                         sync.Once
}

func (b *blocked) Version() (uint64, error) {
	v := b.version.Load()
	b.once.Do(func() { close(b.ready) })
	return v, nil
}
func (b *blocked) Read(v uint64) (relay.Kind, []byte, error) {
	close(b.read)
	<-b.release
	return relay.Text, []byte("late"), nil
}
func (b *blocked) Write(uint64, relay.Kind, []byte) (uint64, error) { panic("unexpected write") }
func (b *blocked) Close()                                           { close(b.closed) }

type socket struct{ copies atomic.Int32 }

func (s *socket) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == "POST" {
		s.copies.Add(1)
		return nil, relay.ErrUnavailable
	}
	r, w := io.Pipe()
	context.AfterFunc(req.Context(), func() { w.Close() })
	h := http.Header{}
	h.Set("KiteHop-Clipboard", "test")
	return &http.Response{StatusCode: 200, Header: h, Body: r}, nil
}

func TestNoReadBeforeOptInOrSendAfterDisable(t *testing.T) {
	dir := t.TempDir()
	local := filepath.Join(dir, "local")
	if err := os.Mkdir(local, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(local, "clipboard-enabled")
	if err := os.WriteFile(path, []byte("invalid\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s := new(socket)
	b := &blocked{ready: make(chan struct{}), read: make(chan struct{}), release: make(chan struct{}), closed: make(chan struct{})}
	c := New(t.Context(), dir, s, func() Board { return b })
	if c.Status().Enabled {
		t.Fatal("corrupt preference enabled reading")
	}
	if err := c.Set(true); err != nil {
		t.Fatal(err)
	}
	wait := func(ch chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal("clipboard stalled")
		}
	}
	wait(b.ready)
	b.version.Add(1)
	wait(b.read)
	if err := c.Set(false); err != nil {
		t.Fatal(err)
	}
	close(b.release)
	wait(b.closed)
	if s.copies.Load() != 0 || c.Status().Enabled {
		t.Fatal("sent after disable")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("opt-in survived disable")
	}
}

func TestRestoreSwitchOnly(t *testing.T) {
	dir := t.TempDir()
	local := filepath.Join(dir, "local")
	if err := os.Mkdir(local, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(local, "clipboard-enabled")
	if err := os.WriteFile(path, []byte(enabled), 0600); err != nil {
		t.Fatal(err)
	}
	b := &blocked{ready: make(chan struct{}), read: make(chan struct{}), closed: make(chan struct{})}
	b.version.Store(25)
	c := New(t.Context(), dir, new(socket), func() Board { return b })
	if !c.Status().Enabled {
		t.Fatal("lost switch")
	}
	select {
	case <-b.ready:
	case <-time.After(5 * time.Second):
		t.Fatal("not started")
	}
	select {
	case <-b.read:
		t.Fatal("read old content")
	case <-time.After(150 * time.Millisecond):
	}
	if err := c.Set(false); err != nil {
		t.Fatal(err)
	}
}

// A delayed Windows format notification and the next remote copy can
// arrive in one wakeup. Detect the marker without losing the new copy.
type synthesized struct {
	reads   atomic.Int32
	written chan uint64
	first   atomic.Bool
}

func (b *synthesized) Version() (uint64, error) {
	if !b.first.Swap(true) {
		return 8, nil
	}
	return 11, nil
}
func (b *synthesized) Read(uint64) (relay.Kind, []byte, error) {
	b.reads.Add(1)
	return "", nil, relay.ErrOwnWrite
}
func (b *synthesized) Write(v uint64, _ relay.Kind, _ []byte) (uint64, error) {
	b.written <- v
	return 11, nil
}

type incoming struct {
	socket
	feed chan *io.PipeWriter
}

func (s *incoming) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != "GET" {
		return s.socket.RoundTrip(req)
	}
	r, w := io.Pipe()
	context.AfterFunc(req.Context(), func() { w.Close() })
	s.feed <- w
	return &http.Response{Header: http.Header{"Kitehop-Clipboard": {"test"}}, StatusCode: 200, Body: r}, nil
}
func feed(t *testing.T, b Board) (*incoming, *json.Encoder) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	s := &incoming{feed: make(chan *io.PipeWriter, 1)}
	go run(ctx, b, s, new(atomic.Bool))
	w := <-s.feed
	synctest.Wait()
	return s, json.NewEncoder(w)
}

func TestOwnVersionAdvancePreservesPending(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &synthesized{written: make(chan uint64, 1)}
		s, stream := feed(t, b)
		if err := stream.Encode(relay.Update{Serial: 1, Kind: relay.Text, Data: []byte("A")}); err != nil {
			t.Fatal(err)
		}
		// No polling tick has elapsed: the inbound wake and version
		// advance must be handled in the same iteration.
		synctest.Wait()
		select {
		case v := <-b.written:
			if v != 11 || b.reads.Load() != 1 || s.copies.Load() != 0 {
				t.Fatal("incorrect version handling")
			}
		default:
			t.Fatal("lost or delayed new copy")
		}
	})
}

type busy struct{ synthesized }

func (b *busy) Read(uint64) (relay.Kind, []byte, error) {
	b.reads.Add(1)
	return "", nil, relay.ErrBusy
}

func TestNewInboundCopiesDoNotExtendBlockedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := new(busy)
		s, stream := feed(t, b)
		for i := range 5 {
			if err := stream.Encode(relay.Update{Serial: uint64(i + 1), Kind: relay.Text, Data: []byte("A")}); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		if b.reads.Load() != 5 || s.copies.Load() != 1 {
			t.Fatal("inbound copies restarted read retries")
		}
	})
}

type acknowledged struct {
	incoming
	reply string
}

func (s *acknowledged) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != "POST" {
		return s.incoming.RoundTrip(req)
	}
	s.copies.Add(1)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(s.reply))}, nil
}

func TestPeerCopySurvivesLocalReadRetries(t *testing.T) {
	for _, tc := range []struct {
		reply      string
		inbound    uint64
		wantWrites int
	}{
		{"0", 1, 1}, {"1", 2, 1}, {"3", 2, 0}, {"null", 2, 0},
	} {
		synctest.Test(t, func(t *testing.T) {
			b := &busy{}
			b.written = make(chan uint64, 1)
			s := &acknowledged{incoming: incoming{feed: make(chan *io.PipeWriter, 1)}, reply: tc.reply}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go run(ctx, b, s, new(atomic.Bool))
			updates := json.NewEncoder(<-s.feed)
			synctest.Wait()
			// Begin reading a busy local clipboard, then queue the peer event
			// during a retry. Only discard it if the response covers its serial.
			time.Sleep(60 * time.Millisecond)
			synctest.Wait()
			if b.reads.Load() != 1 {
				t.Fatal("missing first attempt")
			}
			if err := updates.Encode(relay.Update{Serial: tc.inbound, Kind: relay.Text, Data: []byte("new")}); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			time.Sleep(240 * time.Millisecond)
			synctest.Wait()
			if b.reads.Load() != 5 || s.copies.Load() != 1 || len(b.written) != tc.wantWrites {
				t.Fatal("wrong clipboard decision for acknowledged serial", tc.reply)
			}
		})
	}
}
