package chats

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/clipboard"
	"github.com/kitehop-app/kitehop/internal/relay"
)

type testBoard struct {
	mu                    sync.Mutex
	changes               chan struct{}
	version               uint64
	data                  []byte
	kind                  relay.Kind
	reads, checks, writes int
}

func (b *testBoard) Changed() <-chan struct{} { return b.changes }
func (b *testBoard) Version() (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.checks++
	return b.version, nil
}
func (b *testBoard) Read(v uint64) (relay.Kind, []byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if v != b.version {
		return "", nil, relay.ErrBusy
	}
	b.reads++
	return b.kind, b.data, nil
}
func (b *testBoard) Write(v uint64, k relay.Kind, data []byte) (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if v != b.version {
		return 0, relay.ErrBusy
	}
	b.writes++
	b.put(k, data)
	return b.version, nil
}
func (b *testBoard) put(k relay.Kind, data []byte) {
	b.version++
	b.kind, b.data = k, data
	select {
	case b.changes <- struct{}{}:
	default:
	}
}
func (b *testBoard) copy(k relay.Kind, data []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.put(k, data)
}
func (b *testBoard) is(data []byte) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Equal(b.data, data)
}
func (b *testBoard) stats() (int, int, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.reads, b.checks, b.writes
}

// Keep the real installation router, node, TLS transport and clipboard
// client. Only the system clipboard and local service socket are replaced.
func TestClipboardAcrossChats(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	newDevice := func() (*Server, *testBoard, *clipboard.Controller, string) {
		cfg := config(t)
		s := start(t, cfg)
		host := httptest.NewServer(s)
		t.Cleanup(host.Close)
		tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "tcp", host.Listener.Addr().String())
		}}
		t.Cleanup(tr.CloseIdleConnections)
		board := &testBoard{version: 1, kind: relay.Text, data: []byte("existing"), changes: make(chan struct{}, 1)}
		c := clipboard.New(ctx, cfg.Dir, tr, func() clipboard.Board { return board })
		if c.Status().Enabled {
			t.Fatal("enabled without consent")
		}
		return s, board, c, cfg.Dir
	}
	a, left, x, adir := newDevice()
	b, right, y, bdir := newDevice()
	request(t, a, "POST", "/init", "{}", "")
	// Use a primary route on one side and a secondary on the other.
	call[Chat](t, a, "POST", "/chats", `{"name":"Unrelated"}`)
	aa := "/chats/" + list(t, a)[0].ID
	bb := "/chats/" + call[Chat](t, b, "POST", "/chats", `{"name":"Other","join":true}`).ID
	add := stream(t, ctx, a, "POST", aa+"/add", api.Input{})
	event(t, add, "waiting")
	join := stream(t, ctx, b, "POST", bb+"/join", api.Input{Address: a.Addr()})
	event(t, join, "waiting")
	answer := func(s *Server, path string, e api.Event, v string) {
		data, _ := json.Marshal(api.Input{Prompt: e.Prompt, Answer: v})
		request(t, s, "POST", path+"/answer", string(data), "")
	}
	answer(a, aa, event(t, add, "digits"), event(t, join, "code").Code)
	answer(a, aa, event(t, add, "matched"), "displayed")
	answer(b, bb, event(t, join, "confirm"), "y")
	event(t, add, "added")
	event(t, join, "joined")
	wait := func(reason string, ok func() bool) {
		t.Helper()
		for !ok() {
			select {
			case <-ctx.Done():
				t.Fatalf("timeout: %s (%+v %+v)", reason, x.Status(), y.Status())
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
	set := func(c *clipboard.Controller, on bool) {
		t.Helper()
		if err := c.Set(on); err != nil {
			t.Fatal(err)
		}
	}
	set(x, true)
	wait("watch enabled", func() bool { _, n, _ := left.stats(); return n >= 2 })
	if reads, _, _ := left.stats(); reads != 0 {
		t.Fatal("read initial clipboard")
	}
	left.copy(relay.Text, []byte("one-sided"))
	wait("local copy", func() bool { n, _, _ := left.stats(); return n == 1 })
	if _, n, _ := right.stats(); n != 0 {
		t.Fatal("disabled clipboard accessed")
	}
	set(y, true)
	wait("second watcher", func() bool { _, n, _ := right.stats(); return n >= 2 })
	if reads, _, writes := right.stats(); reads != 0 || writes != 0 {
		t.Fatal("backfilled clipboard")
	}
	// Pairing and negotiating the live link are asynchronous. Send new
	// barrier copies until the first round trip, then copy each sample once.
	barrier := []byte("ready")
	last := time.Time{}
	wait("negotiation", func() bool {
		if right.is(barrier) {
			return true
		}
		if time.Since(last) > 100*time.Millisecond {
			left.copy(relay.Text, barrier)
			last = time.Now()
		}
		return false
	})
	text := []byte("sample clipboard only – 最新一条")
	right.copy(relay.Text, text)
	wait("reverse text", func() bool { return left.is(text) })
	if !left.is(text) || !left.is(text) {
		t.Fatal("paste consumed value")
	}
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 3, 4))); err != nil {
		t.Fatal(err)
	}
	left.copy(relay.PNG, img.Bytes())
	wait("image", func() bool { return right.is(img.Bytes()) })
	_, checks, writes := right.stats()
	left.copy(relay.PNG, img.Bytes())
	wait("repeat identical image", func() bool { _, n, w := right.stats(); return w == writes+1 && n > checks+2 })
	if reads, _, _ := right.stats(); reads != 1 {
		t.Fatal("remote write broadcast back")
	}
	set(y, false)
	_, _, total := right.stats()
	readsBefore, checksBefore, _ := left.stats()
	left.copy(relay.Text, []byte("off"))
	wait("publish while disabled", func() bool {
		n, checks, _ := left.stats()
		return n > readsBefore && checks >= checksBefore+3
	})
	_, before, _ := right.stats()
	set(y, true)
	wait("new session baseline", func() bool { _, checks, _ := right.stats(); return checks > before+2 })
	set(y, false)
	set(x, false)
	if _, _, w := right.stats(); w != total || !right.is(img.Bytes()) {
		t.Fatal("remote write while disabled")
	}
	for s, scope := range map[*Server]string{a: aa, b: bb} {
		event(t, request(t, s, "GET", scope+"/messages", "", ""), "done")
		if v := call[api.RelayList](t, s, "GET", scope+"/relay", ""); len(v.Pending) != 0 {
			t.Fatal("manual history")
		}
		request(t, s, "GET", scope+"/clipboard-stream", "", "not_found")
	}
	for _, dir := range []string{adir, bdir} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			// Windows locks the first byte of an empty home.lock. Check
			// the open handle, since directory entries can have stale sizes.
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil || info.Size() == 0 {
				return err
			}
			data, err := io.ReadAll(f)
			if bytes.Contains(data, text) || bytes.Contains(data, img.Bytes()) {
				t.Fatal("clipboard content on disk")
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
