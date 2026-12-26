package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/discovery"
	"github.com/kitehop-app/kitehop/internal/pair"
	"github.com/kitehop-app/kitehop/internal/wire"
)

func TestDiscoveryAndSlowSubscriber(t *testing.T) {
	e := events{listeners: make(map[chan Event]bool)}
	slow, off := e.subscribe()
	defer off()
	fast, stop := e.subscribe()
	defer stop()
	addr := netip.MustParseAddrPort("192.0.2.1:45873")
	d := discovery.Event{Instance: "one", Host: "host", Kind: discovery.Published, Addresses: []netip.AddrPort{addr}}
	e.discovered(d)
	if len(e.candidates()) != 0 {
		t.Fatal("joining self")
	}
	d.Kind = discovery.Found
	for range cap(slow) + 1 {
		e.discovered(d)
		if (<-fast).Type != "addresses" {
			t.Fatal("missed discovery")
		}
	}
	if (<-slow).Type != "refresh" {
		t.Fatal("missing overflow signal")
	}
	if !slices.Equal(e.candidates(), []string{addr.String()}) {
		t.Fatal(e.candidates())
	}
	d.Kind = discovery.Lost
	e.discovered(d)
	if len(e.candidates()) != 0 {
		t.Fatal("kept lost address")
	}
	e.offlineSince = time.Now().Add(-9 * time.Second)
	if e.offline() {
		t.Fatal("early hint")
	}
	e.offlineSince = time.Now().Add(-11 * time.Second)
	if !e.offline() {
		t.Fatal("missing hint")
	}
}

func TestPromptIsSingleUseAndCanceledWithAttempt(t *testing.T) {
	s := new(Server)
	d := dialog{s, t.Context(), make(chan Event)}
	post := func(key string) int {
		b, _ := json.Marshal(Input{Prompt: key, Answer: "y"})
		w := httptest.NewRecorder()
		s.answer(w, httptest.NewRequest("POST", "/answer", strings.NewReader(string(b))))
		return w.Code
	}
	answers := make(chan string)
	ask := func(ctx context.Context) { v, _ := d.ask(ctx, "confirm"); answers <- v }
	ctx, cancel := context.WithCancel(t.Context())
	go ask(ctx)
	old := <-d.events
	cancel()
	if <-answers != "" {
		t.Fatal("confirmed canceled prompt")
	}
	go ask(t.Context())
	next := <-d.events
	if post(old.Prompt) != 409 || post(next.Prompt) != 200 || post(next.Prompt) != 409 || <-answers != "y" {
		t.Fatal("answer not bound to its prompt")
	}
}

func TestNewCandidatesBeforeOldDuplicates(t *testing.T) {
	var e events
	ip := netip.MustParseAddr("192.0.2.1")
	old := netip.AddrPortFrom(ip, 1)
	for i := range wire.MaxCandidates {
		e.discovered(discovery.Event{Kind: discovery.Found, Instance: strconv.Itoa(i),
			Addresses: []netip.AddrPort{old, netip.AddrPortFrom(ip, uint16(i+2))}})
	}
	latest := netip.AddrPortFrom(ip, 45873)
	e.discovered(discovery.Event{Kind: discovery.Found, Instance: "latest", Addresses: []netip.AddrPort{latest, latest}})
	got := e.candidates()
	if len(got) != wire.MaxCandidates || got[0] != latest.String() || got[1] != old.String() {
		t.Fatalf("wrong candidate count or order: %d", len(got))
	}
	slices.Sort(got)
	if len(slices.Compact(got)) != wire.MaxCandidates {
		t.Fatal("duplicate candidate")
	}
}

func TestJoinResultAtDeadline(t *testing.T) {
	for _, tc := range []struct {
		out  pair.Outcome
		want Event
	}{
		{pair.Outcome{Status: pair.Joined, Name: "Desk"}, Event{Type: "joined", Name: "Desk"}},
		{pair.Outcome{Status: pair.Waiting}, Event{Type: "error", Error: "pending"}},
		{pair.Outcome{}, Event{Type: "error", Error: "expired"}},
	} {
		if got := joinResult(tc.out, context.Canceled, context.DeadlineExceeded); got != tc.want {
			t.Fatalf("got %+v, want %+v", got, tc.want)
		}
	}
}
