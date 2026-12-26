package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/discovery"
)

func TestDiscoveryAndSlowSubscriber(t *testing.T) {
	e := events{listeners: make(map[chan Event]bool), found: make(map[[2]string][]string)}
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
