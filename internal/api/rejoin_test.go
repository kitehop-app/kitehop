package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/discovery"
	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/pair"
)

func TestRejoinResult(t *testing.T) {
	for _, tc := range []struct {
		out  pair.Outcome
		err  error
		want Event
	}{
		{pair.Outcome{Status: pair.Joined, Name: "Desk"}, context.Canceled, Event{Type: "joined", Name: "Desk"}},
		{pair.Outcome{Status: pair.Waiting}, context.DeadlineExceeded, Event{Type: "error", Error: "rejoin_pending"}},
		{pair.Outcome{}, node.ErrRejoinPeer, Event{Type: "error", Error: "rejoin_peer"}},
		{pair.Outcome{}, home.ErrState, Event{Type: "error", Error: "rejoin_state"}},
		{pair.Outcome{}, context.Canceled, Event{Type: "error", Error: "rejoin_failed"}},
	} {
		if got := rejoinResult(tc.out, tc.err); got != tc.want {
			t.Fatalf("got %+v, want %+v", got, tc.want)
		}
	}
}

func TestRejoin(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	d, c := testServer(t, ctx), testServer(t, ctx)
	status := func() Status {
		t.Helper()
		var st Status
		if err := call(t, c, "GET", "/status", Input{}).Decode(&st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	reject := func(path string, in Input, want string) {
		t.Helper()
		b, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		c.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "POST", path, bytes.NewReader(b)))
		var result Result
		if w.Code < 400 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Error != want {
			t.Fatalf("%s: status %d, expected %s, got %s", path, w.Code, want, result.Error)
		}
	}
	enroll := func(path string, in Input) {
		t.Helper()
		add := openStream(t, ctx, d, "/add")
		stream := requestStream(t, ctx, c, "POST", path, in)
		nextEvent(t, stream, "waiting")
		code := nextEvent(t, stream, "code").Code
		reply := func(s *Server, prompt Event, answer string) {
			call(t, s, "POST", "/answer", Input{Prompt: prompt.Prompt, Answer: answer})
		}
		reply(d, nextEvent(t, add, "digits"), code)
		reply(d, nextEvent(t, add, "matched"), "displayed")
		reply(c, nextEvent(t, stream, "confirm"), "y")
		nextEvent(t, add, "added")
		if nextEvent(t, stream, "joined").Name != "Desk" {
			t.Fatal("missing trusted device name")
		}
		for _, dec := range []*json.Decoder{add, stream} {
			if err := dec.Decode(new(Event)); !errors.Is(err, io.EOF) {
				t.Fatalf("dialog did not end: %v", err)
			}
		}
	}
	call(t, d, "POST", "/init", Input{Name: "Desk"})
	enroll("/join", Input{Address: d.Addr()})
	prefs := preferenceRequest(t, c, `{"preview":"private"}`, 200)
	initial := status()
	originalRequest := c.n.Bind(ctx)
	if initial.Removed || initial.RejoinToken != "" {
		t.Fatal("active device offered re-pairing")
	}
	reject("/rejoin", Input{Prompt: "stale", Answer: "y"}, "rejoin_state")
	follow := requestStream(t, ctx, c, "GET", "/messages?follow=true", Input{})
	nextEvent(t, follow, "ready")
	call(t, d, "POST", "/messages", Input{Text: "before removal"})
	first := nextEvent(t, follow, "message").Message
	if first.Text != "before removal" {
		t.Fatal(first.Text)
	}
	// A client that missed setup must still see the existing identity
	// while an admission window is open.
	admission, closeAdmission := context.WithCancel(ctx)
	defer closeAdmission()
	openStream(t, admission, c, "/add")
	reject("/init", Input{}, "grouped")
	call(t, d, "DELETE", "/devices/"+initial.ID, Input{})
	removed := status()
	for !removed.Removed {
		select {
		case <-ctx.Done():
			t.Fatal("removal did not arrive")
		case <-time.After(10 * time.Millisecond):
			removed = status()
		}
	}
	if removed.RejoinToken == "" || removed.RejoinPending {
		t.Fatal("missing fresh re-pairing consent")
	}
	in := Input{Prompt: removed.RejoinToken, Answer: "y"}
	reject("/rejoin", in, "busy")
	closeAdmission()
	for c.old.current() != nil {
		select {
		case <-ctx.Done():
			t.Fatal("old admission window did not close")
		case <-time.After(10 * time.Millisecond):
		}
	}
	reject("/join", Input{}, "grouped")
	reject("/rejoin", Input{Prompt: in.Prompt, Answer: "n"}, "input")
	reject("/rejoin", Input{Answer: "y"}, "rejoin_state")
	reject("/rejoin/abandon", in, "rejoin_state")
	reject("/rejoin/abandon", Input{Prompt: "stale", Answer: "y"}, "rejoin_state")

	// D's admission window is closed. A failed attempt leaves the original
	// identity intact, but its old confirmation cannot start another one.
	failed := in
	failed.Address = d.Addr()
	stream := requestStream(t, ctx, c, "POST", "/rejoin", failed)
	nextEvent(t, stream, "waiting")
	if ev := nextEvent(t, stream, "error"); ev.Error != "rejoin_failed" {
		t.Fatalf("unexpected pairing error: %v", ev.Error)
	}
	if err := stream.Decode(new(Event)); !errors.Is(err, io.EOF) {
		t.Fatal("failed attempt did not end", err)
	}
	reject("/rejoin", in, "rejoin_state")
	updated := status()
	if updated.ID != removed.ID || !updated.Removed || updated.RejoinPending || updated.RejoinToken == "" {
		t.Fatal("failed attempt changed the original identity")
	}
	in.Prompt = updated.RejoinToken

	// No addresses are saved or advertised. Even a canceled search that
	// never dials anyone must not leave a reusable confirmation.
	search, stopSearch := context.WithCancel(ctx)
	defer stopSearch()
	searching := requestStream(t, search, c, "POST", "/rejoin", in)
	nextEvent(t, searching, "waiting")
	during := status().RejoinToken
	stopSearch()
	c.joining.Lock()
	c.joining.Unlock()
	reject("/rejoin", in, "rejoin_state")
	reject("/rejoin", Input{Prompt: during, Answer: "y"}, "rejoin_state")
	in.Prompt = status().RejoinToken

	// Start the request with the removed identity. Delay its last byte
	// until there is a valid identity that would accept the message.
	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()
	stop := context.AfterFunc(ctx, func() { pr.CloseWithError(ctx.Err()) })
	defer stop()
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/messages", pr)
	done := make(chan struct{})
	go func() { c.ServeHTTP(w, req); close(done) }()
	if _, err := io.WriteString(pw, `{"text":"stale"`); err != nil {
		t.Fatal(err)
	}
	watch := requestStream(t, ctx, c, "GET", "/events", Input{})
	if got := nextEvent(t, watch, "ready").ID; got != removed.ID {
		t.Fatalf("subscription belongs to %q, want %q", got, removed.ID)
	}
	// Try another conversation first. Its open window must not stop
	// discovery or cause C to display the wrong pairing code.
	other := testServer(t, ctx)
	call(t, other, "POST", "/init", Input{Name: "Other"})
	openStream(t, ctx, other, "/add")
	c.events.discovered(discovery.Event{Kind: discovery.Found, Instance: "two", Addresses: []netip.AddrPort{
		netip.MustParseAddrPort(other.Addr()), netip.MustParseAddrPort(d.Addr()),
	}})
	enroll("/rejoin", in)
	if _, err := io.WriteString(pw, "}"); err != nil {
		t.Fatal(err)
	}
	pw.Close()
	select {
	case <-done:
		if w.Code < 400 {
			t.Fatal("stale send reached replacement")
		}
	case <-ctx.Done():
		t.Fatal("stale send did not finish")
	}
	active := status()
	if active.ID == removed.ID || active.Removed || active.RejoinPending || active.RejoinToken != "" {
		t.Fatal("replacement not active")
	}
	// Simulate a request that passed its device check immediately before
	// the switch. The stale context cannot acquire the replacement store
	// even when a later ID lookup returns the new identity.
	upload := httptest.NewRequestWithContext(originalRequest, "POST", "/files?name=test&device="+active.ID, bytes.NewReader([]byte("retired")))
	upload.Header.Set("Content-Type", "application/octet-stream")
	result := httptest.NewRecorder()
	c.upload(result, upload)
	if result.Code != http.StatusConflict {
		t.Fatalf("stale attachment returned %d", result.Code)
	}
	if files, _, err := c.n.Files(ctx); err != nil || len(files) != 0 {
		t.Fatal("stale upload reached the new device", err)
	}
	// Even a replacement's valid device ID cannot rebind relay operations
	// whose request body started under the previous identity.
	for _, path := range []string{"/relay", "/relay/send", "/relay/take", "/relay/dismiss"} {
		body := map[string]string{"device": active.ID, "id": "00112233445566778899aabbccddeeff"}
		if path == "/relay/send" {
			body = map[string]string{"device": active.ID, "peer": id(d.n.ID()), "kind": "text", "data": "eA=="}
		}
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		res := httptest.NewRecorder()
		if path == "/relay" {
			c.relayList(res, httptest.NewRequestWithContext(originalRequest, "GET", path, nil))
		} else {
			c.relayAction(res, httptest.NewRequestWithContext(originalRequest, "POST", path, bytes.NewReader(b)))
		}
		var got Result
		if res.Code != http.StatusConflict || json.Unmarshal(res.Body.Bytes(), &got) != nil || got.Error != "relay_expired" {
			t.Fatalf("retired identity accepted for %s: %d", path, res.Code)
		}
	}
	if active.Preferences != prefs {
		t.Fatal("lost local preferences on re-pairing")
	}
	stale := httptest.NewRecorder()
	c.ServeHTTP(stale, httptest.NewRequest("GET", "/notification/"+first.ID+"?device="+initial.ID, nil))
	if stale.Code != http.StatusNoContent || stale.Body.Len() != 0 {
		t.Fatal("notification crossed identity change")
	}
	reject("/rejoin", in, "rejoin_state")
	// A request bound before the switch can reach the handler after it.
	// Read through HTTP framing to EOF, not just the first JSON object.
	retired := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.archives(w, r.WithContext(originalRequest))
	}))
	defer retired.Close()
	response, err := retired.Client().Get(retired.URL + "/archives")
	if err != nil {
		t.Fatal(err)
	}
	terminal, err := io.ReadAll(response.Body)
	response.Body.Close()
	var ended Event
	if err != nil || json.Unmarshal(terminal, &ended) != nil || ended.Type != "error" || ended.Error != "expired" {
		t.Fatalf("incomplete retired response: %v, %q", err, terminal)
	}
	call(t, c, "POST", "/messages", Input{Text: "after re-pairing"})
	for _, dec := range []*json.Decoder{follow, watch} {
		for {
			var ev Event
			err := dec.Decode(&ev)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil || ev.Type == "message" {
				t.Fatalf("old stream crossed identity change: %s %v", ev.Type, err)
			}
		}
	}
	archive := call(t, c, "GET", "/archives", Input{})
	if got := nextEvent(t, archive, "message").Message; *got != *first {
		t.Fatal("archived message changed")
	}
	nextEvent(t, archive, "done")
	for _, tc := range []struct{ method, path string }{{"GET", "/archives?follow=true"}, {"DELETE", "/archives/" + first.ID}, {"POST", "/archives"}} {
		w := httptest.NewRecorder()
		c.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code < 400 {
			t.Fatalf("unexpectedly accepted %s %s", tc.method, tc.path)
		}
	}

	// The reader stops consuming the first archive row. Closing the server
	// must interrupt the write, including while the archive is still in use.
	blocked := &blockedWriter{httptest.NewRecorder(), make(chan struct{}), make(chan struct{})}
	finished := make(chan struct{})
	go func() {
		c.ServeHTTP(blocked, httptest.NewRequestWithContext(ctx, "GET", "/archives", nil))
		close(finished)
	}()
	select {
	case <-blocked.started:
	case <-ctx.Done():
		t.Fatal("archive writer did not start")
	}
	c.stop()
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("archive writer blocked shutdown")
	}
}

type blockedWriter struct {
	*httptest.ResponseRecorder
	started, deadline chan struct{}
}

func (w *blockedWriter) Write([]byte) (int, error) {
	select {
	case <-w.started:
	default:
		close(w.started)
	}
	<-w.deadline
	return 0, context.Canceled
}

func (w *blockedWriter) SetWriteDeadline(d time.Time) error {
	// Only an immediate deadline should unblock a stalled writer at shutdown.
	if !d.After(time.Now()) {
		close(w.deadline)
	}
	return nil
}

type deadlineWriter struct {
	*httptest.ResponseRecorder
	deadlines chan time.Time
}

func (w *deadlineWriter) SetWriteDeadline(d time.Time) error {
	w.deadlines <- d
	return nil
}

func TestArchiveShutdownDuringGrace(t *testing.T) {
	stop := make(chan struct{})
	s := &Server{done: stop}
	changed := make(chan struct{})
	w := &deadlineWriter{httptest.NewRecorder(), make(chan time.Time, 2)}
	defer s.watchArchive(w, t.Context(), changed)()
	next := func() time.Time {
		t.Helper()
		select {
		case d := <-w.deadlines:
			return d
		case <-time.After(2 * time.Second):
			t.Fatal("missing write deadline")
			return time.Time{}
		}
	}
	before := time.Now()
	close(changed)
	if d := next(); d.Before(before.Add(time.Second)) {
		t.Fatal("retirement skipped the grace period")
	}
	close(stop)
	if d := next(); d.After(time.Now()) {
		t.Fatal("shutdown did not interrupt the write")
	}
}

func TestArchiveTerminalWriteInterrupted(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s := testServer(t, ctx)
	w := &blockedWriter{httptest.NewRecorder(), make(chan struct{}), make(chan struct{})}
	finished := make(chan struct{})
	go func() {
		s.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/archives", nil))
		close(finished)
	}()
	select {
	case <-w.started:
	case <-ctx.Done():
		t.Fatal("terminal write did not start")
	}
	s.stop()
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("terminal write blocked shutdown")
	}
}

func TestDiscardRetiredMessageEvents(t *testing.T) {
	e := events{listeners: make(map[chan Event]bool)}
	retired := make(chan struct{})
	close(retired)
	ch, cancel := e.subscribe()
	defer cancel()
	e.notifyUntil(Event{Type: "deleted", ID: "old"}, retired)
	e.notify(Event{Type: "refresh"})
	if ev := <-ch; ev.Type != "refresh" {
		t.Fatal("received retired event", ev)
	}
}

// Interrupt the second exchange after the sponsor commits but before it
// writes its reply. The HTTP client then has to resolve a real pending result.
type interruptReply struct {
	code   chan string
	cancel context.CancelFunc
}

func (p *interruptReply) Input(ctx context.Context) (string, error) {
	select {
	case v := <-p.code:
		return v, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
func (p *interruptReply) ShowCode(v string)                   { p.code <- v }
func (*interruptReply) Matched(context.Context) error         { return nil }
func (*interruptReply) Confirm(context.Context) (bool, error) { return true, nil }
func (p *interruptReply) Result(out pair.Outcome) {
	if out.Status == pair.Added && out.Name == "Recovery" {
		p.cancel()
	}
}

func TestPendingRejoin(t *testing.T) {
	for _, op := range []string{"resume", "abandon"} {
		t.Run(op, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			attempt, interrupt := context.WithCancel(ctx)
			defer interrupt()
			ui := &interruptReply{make(chan string, 1), interrupt}
			d, err := node.Start(ctx, node.Config{Dir: t.TempDir(), Keys: make(testKeys), NoDiscovery: true, Listen: "127.0.0.1:0", PairUI: ui})
			if err != nil {
				t.Fatal(err)
			}
			defer d.Stop()
			c := testServer(t, ctx)
			if _, err := d.CreateGroup(ctx, "Desk"); err != nil {
				t.Fatal(err)
			}
			if err := d.OpenWindow(ctx); err != nil {
				t.Fatal(err)
			}
			if err := c.n.Join(ctx, d.Addr(), "Original", ui); err != nil {
				t.Fatal(err)
			}
			original := c.n.ID()
			ch, unsubscribe := c.events.subscribe()
			defer unsubscribe()
			await := func(ready func() bool) {
				t.Helper()
				for !ready() {
					select {
					case <-ch:
					case <-ctx.Done():
						t.Fatal("membership event missing")
					}
				}
			}
			await(func() bool {
				for _, dev := range c.n.Devices() {
					if dev.ID == d.ID() && dev.Online {
						return true
					}
				}
				return false
			})
			call(t, c, "POST", "/messages", Input{Text: "original history"})
			if _, err := d.RemoveDevice(ctx, original); err != nil {
				t.Fatal(err)
			}
			await(func() bool { return c.n.RejoinToken() != "" })
			if err := d.OpenWindow(ctx); err != nil {
				t.Fatal(err)
			}
			if err := c.n.Rejoin(attempt, d.Addr(), "Recovery", ui); err == nil {
				t.Fatal("expected interrupted reply")
			}
			var st Status
			if err := call(t, c, "GET", "/status", Input{}).Decode(&st); err != nil || !st.Removed || !st.RejoinPending || st.RejoinToken == "" {
				t.Fatal("missing pending status", err)
			}
			in := Input{Answer: "y", Prompt: st.RejoinToken, Address: d.Addr()}
			checkFailure := func(ctx context.Context, path string, code int, want string) {
				t.Helper()
				b, err := json.Marshal(in)
				if err != nil {
					t.Fatal(err)
				}
				w := httptest.NewRecorder()
				c.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "POST", path, bytes.NewReader(b)))
				var got Result
				if w.Code != code || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Error != want {
					t.Fatalf("expected %d %s, got %d %s", code, want, w.Code, w.Body)
				}
			}
			checkFailure(ctx, "/rejoin", http.StatusConflict, "rejoin_pending")
			in.Address = ""
			if op == "abandon" {
				// A canceled storage transaction leaves the previous attempt
				// pending. It must not be reported as a new failed pairing.
				stopped, stop := context.WithCancel(ctx)
				stop()
				checkFailure(stopped, "/rejoin/abandon", http.StatusInternalServerError, "storage")
				if !c.n.RejoinPending() {
					t.Fatal("failed abandon changed the pending result")
				}
				in.Prompt = c.n.RejoinToken()
				call(t, c, "POST", "/rejoin/abandon", in)
				if c.n.ID() != original || c.n.RejoinPending() {
					t.Fatal("abandon changed the original identity or did not discard the candidate")
				}
				nextEvent(t, call(t, c, "GET", "/archives", Input{}), "done")
				old := nextEvent(t, call(t, c, "GET", "/messages", Input{}), "message")
				if old.Message.Text != "original history" {
					t.Fatal("abandon changed history")
				}
				return
			}
			result := requestStream(t, ctx, c, "POST", "/rejoin", in)
			nextEvent(t, result, "waiting")
			joined := nextEvent(t, result, "joined")
			if joined.Name != "Desk" || c.n.ID() == original || c.n.RejoinPending() || len(d.Devices()) != 3 {
				t.Fatal("resume did not activate the previously admitted identity")
			}
		})
	}
}
