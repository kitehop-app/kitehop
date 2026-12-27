package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/keystore"
	"github.com/kitehop-app/kitehop/internal/node"
)

type testKeys map[string][]byte

func (k testKeys) Get(name string) ([]byte, error) {
	if v, ok := k[name]; ok {
		return bytes.Clone(v), nil
	}
	return nil, keystore.ErrNotFound
}
func (k testKeys) Set(name string, b []byte) error { k[name] = bytes.Clone(b); return nil }
func (k testKeys) Delete(name string) error        { delete(k, name); return nil }
func (testKeys) IsFallback() bool                  { return false }

func testServer(t *testing.T, ctx context.Context) *Server {
	t.Helper()
	cfg := node.Config{Dir: t.TempDir(), Keys: make(testKeys), Listen: "127.0.0.1:0", NoDiscovery: true}
	s, err := Start(ctx, cfg, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func call(t *testing.T, s *Server, method, path string, in Input) *json.Decoder {
	t.Helper()
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
	}
	return json.NewDecoder(w.Body)
}

func nextEvent(t *testing.T, dec *json.Decoder, want string) Event {
	t.Helper()
	var e Event
	if err := dec.Decode(&e); err != nil {
		t.Fatalf("waiting for %s: %v", want, err)
	}
	if e.Type != want {
		t.Fatalf("got %s (%s), want %s", e.Type, e.Error, want)
	}
	return e
}

func TestMessageTailAndDeletion(t *testing.T) {
	s := testServer(t, t.Context())
	call(t, s, "POST", "/init", Input{Name: "Desk"})
	for _, text := range []string{"first", "second", "third"} {
		call(t, s, "POST", "/messages", Input{Text: text})
	}
	history := call(t, s, "GET", "/messages", Input{})
	var ids []string
	for range 3 {
		ids = append(ids, nextEvent(t, history, "message").Message.ID)
	}
	nextEvent(t, history, "done")
	last := func() string {
		d := call(t, s, "GET", "/messages?text=true&limit=1", Input{})
		msg := nextEvent(t, d, "message").Message
		nextEvent(t, d, "done")
		return msg.ID
	}
	if last() != ids[2] {
		t.Fatal("wrong latest message")
	}
	call(t, s, "DELETE", "/messages/"+ids[2][:12], Input{})
	if last() != ids[1] {
		t.Fatal("deleted message still visible")
	}
}

func TestJoinNoticesNewAddressAfterStaleTarget(t *testing.T) {
	old, fresh := testServer(t, t.Context()), testServer(t, t.Context())
	call(t, old, "POST", "/init", Input{Name: "Desk"})
	stale, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer stale.Close()
	call(t, fresh, "POST", "/connect", Input{Address: stale.Addr().String()})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	add := openStream(t, ctx, old, "/add")
	join := openStream(t, ctx, fresh, "/join")
	// Supply the correct address while the first handshake is pending.
	deadline, _ := ctx.Deadline()
	if err := stale.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	conn, err := stale.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	call(t, fresh, "POST", "/connect", Input{Address: old.Addr()})
	conn.Close()
	code := nextEvent(t, join, "code").Code
	answer := func(s *Server, e Event, value string) {
		call(t, s, "POST", "/answer", Input{Prompt: e.Prompt, Answer: value})
	}
	answer(old, nextEvent(t, add, "digits"), code)
	answer(old, nextEvent(t, add, "matched"), "displayed")
	answer(fresh, nextEvent(t, join, "confirm"), "y")
	nextEvent(t, add, "added")
	nextEvent(t, join, "joined")
	if _, ok := fresh.n.Group(); !ok {
		t.Fatal("pairing not saved")
	}
}

func openStream(t *testing.T, ctx context.Context, s *Server, path string) *json.Decoder {
	t.Helper()
	dec := requestStream(t, ctx, s, "POST", path, Input{})
	nextEvent(t, dec, "waiting")
	return dec
}

func requestStream(t *testing.T, ctx context.Context, s *Server, method, path string, in Input) *json.Decoder {
	t.Helper()
	host := httptest.NewServer(s)
	t.Cleanup(host.Close)
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, method, host.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	res, err := host.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%s: %d", path, res.StatusCode)
	}
	return json.NewDecoder(res.Body)
}

func TestCancelDuringMatch(t *testing.T) {
	parent, stop := context.WithCancel(t.Context())
	defer stop()
	old, fresh := testServer(t, parent), testServer(t, t.Context())
	call(t, old, "POST", "/init", Input{Name: "Desk"})
	call(t, fresh, "POST", "/connect", Input{Address: old.Addr()})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	add := openStream(t, ctx, old, "/add")
	join := openStream(t, ctx, fresh, "/join")
	code := nextEvent(t, join, "code").Code
	prompt := nextEvent(t, add, "digits").Prompt
	call(t, old, "POST", "/answer", Input{Prompt: prompt, Answer: code})
	nextEvent(t, add, "matched")
	// Keep both streams open, but withhold the display acknowledgment.
	stop()
	select {
	case <-old.Done():
	case <-time.After(time.Second):
		t.Fatal("service did not observe parent cancellation")
	}
	// Done signals the start of shutdown. Close joins the node and its
	// callbacks while the HTTP client is still withholding the receipt.
	closed := make(chan error, 1)
	go func() { closed <- old.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("service still waiting for a display acknowledgment")
	}
	if e := nextEvent(t, join, "error"); e.Error != "join" {
		t.Fatal(e.Error)
	}
	if _, ok := fresh.n.Group(); ok {
		t.Fatal("canceled pairing committed")
	}
}

func TestNewDeviceInputs(t *testing.T) {
	s := testServer(t, t.Context())
	var st Status
	if err := call(t, s, "GET", "/status", Input{}).Decode(&st); err != nil || st.Saved == nil || len(st.Saved) != 0 {
		t.Fatal("expected an empty address list", err)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("POST", "/join", bytes.NewBufferString(`{"name":"Laptop"}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatal(w.Code)
	}
}
