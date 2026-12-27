package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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
	call(t, c, "POST", "/connect", Input{Address: d.Addr()})
	enroll("/join", Input{})
	initial := status()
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
	nextEvent(t, watch, "ready")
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
	reject("/rejoin", in, "rejoin_state")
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
