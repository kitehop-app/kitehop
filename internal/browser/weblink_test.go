package browser

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
)

func TestWebLinkAddress(t *testing.T) {
	for _, address := range []string{
		"https://example.org/" + strings.Repeat("a", maxLinkSize-len("https://example.org/")),
		"https://example.org", "http://[::1]:8080/a#b", "https://xn--fsq.org/%CE%B4?q=1+2&x=a%2Fb",
	} {
		if !ValidWebLink(address) {
			t.Errorf("refused %q", address)
		}
	}
	for _, address := range []string{
		"", "//example.org", "/relative", "https:opaque", "http://", "https://:443",
		"file:///path", "javascript:void(0)", "data:text/html,sample", "mailto:user@example.org",
		"https://a:b@example.org", "https://@example.org", "https://example.org:abc", "http://example.org:65536",
		"http://example.org:", "http://example.org:0", "http://[not-ip]/", "https://a]b:999999/",
		"http://[fe80::1%25en0]/", "https://example.org/a b", "https://example.org/\x00", "https://example.org/\n", "https://example.org/\\x",
		"https://example.org/\"x", "https://example.org/" + strings.Repeat("a", maxLinkSize),
	} {
		if ValidWebLink(address) {
			t.Error("unexpectedly accepted an invalid web address")
		}
	}
}

func TestOpenLinkRoute(t *testing.T) {
	const path = "/api/open-link"
	const address = "https://example.org/search?q=a+b&v=%E4%B8%AD&v=%2B#here"
	const body = `{"url":"` + address + `"}`
	dir := t.TempDir()
	plain := window(t, t.Context(), dir)
	perform(t, request(t, plain, "POST", path, body, login(t, plain)), 404)

	var locked, unavailable, relock atomic.Bool
	var calls atomic.Int32
	lock := &AppLock{Locked: locked.Load, Epoch: func() uint64 { return 7 }}
	open := func(ctx context.Context, target string, epoch uint64) bool {
		calls.Add(1)
		if ctx.Err() != nil || target != address || epoch != 7 {
			t.Error("unexpected web window request")
		}
		if relock.Load() {
			locked.Store(true)
			return false
		}
		return !unavailable.Load()
	}
	s, err := StartDesktop(t.Context(), dir, fstest.MapFS{"index.html": {}}, nil, nil, nil, lock, &WebActions{Open: open})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	auth := login(t, s)
	post := func(input string) *http.Request { return request(t, s, "POST", path, input, auth) }
	perform(t, request(t, s, "POST", path, body, nil), 403)
	other := post(body)
	other.Header.Set("Origin", "https://example.org")
	perform(t, other, 403)
	wrongType := post(body)
	wrongType.Header.Set("Content-Type", "text/plain")
	perform(t, wrongType, 400)
	perform(t, request(t, s, "GET", path, "", auth), 404)
	for _, bad := range []string{path + "?url=x", "/api/chats/" + strings.Repeat("a", 32) + "/open-link"} {
		perform(t, request(t, s, "POST", bad, body, auth), 404)
	}
	for _, bad := range []string{"", "{}", `{"url":null}`, `{"url":"file:///a"}`, `{"url":"https://example.org","url":"https://example.org"}`, body + "{}", `{"URL":"https://example.org"}`, `{"url":"https://example.org","foo":1}`} {
		perform(t, post(bad), 400)
	}
	locked.Store(true)
	perform(t, post(body), http.StatusLocked)
	locked.Store(false)
	if calls.Load() != 0 {
		t.Fatal("unexpected window")
	}
	resp := perform(t, post(body), 200)
	var result map[string]bool
	if json.NewDecoder(resp.Body).Decode(&result) != nil || !result["ok"] || calls.Load() != 1 {
		t.Fatal("did not present the requested link once")
	}
	unavailable.Store(true)
	b, err := io.ReadAll(perform(t, post(body), 503).Body)
	if err != nil || strings.Contains(string(b), "example.org") || !strings.Contains(string(b), "open_link") || calls.Load() != 2 {
		t.Fatal("unexpected failure response")
	}
	relock.Store(true)
	perform(t, post(body), http.StatusLocked)
}

func TestLinkCannotSurviveRelock(t *testing.T) {
	// Simulate a window locking and unlocking during the request.
	checks := 0
	lock := &AppLock{Locked: func() bool { return false }, Epoch: func() uint64 {
		checks++
		return uint64(checks)
	}}
	s := &Server{appLock: lock, lifetime: t.Context(), openLink: func(context.Context, string, uint64) bool {
		t.Fatal("opened a stale link")
		return false
	}}
	r := httptest.NewRequest(http.MethodPost, "/api/open-link", strings.NewReader(`{"url":"https://example.org/"}`))
	r.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	s.proxy(resp, r)
	if resp.Code != http.StatusLocked {
		t.Fatalf("status %d", resp.Code)
	}
}
