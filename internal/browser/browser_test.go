package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/store"
)

func window(t *testing.T, ctx context.Context, dir string) *Server {
	t.Helper()
	s, err := Start(ctx, dir, fstest.MapFS{
		"index.html":    {Data: []byte(`<script src="/assets/app.js"></script>`)},
		"assets/app.js": {Data: []byte("main()")},
		"font.woff2":    {Data: []byte("font")},
		"favicon.ico":   {Data: []byte("ico")},
	})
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

type credentials struct {
	cookie *http.Cookie
	key    string
}

func request(t *testing.T, s *Server, method, path, body string, auth *credentials) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, "http://"+s.host+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if method != "GET" {
		req.Header.Set("Origin", "http://"+s.host)
	}
	if auth != nil {
		req.AddCookie(auth.cookie)
		req.Header.Set("X-KiteHop", auth.key)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	return req
}

func perform(t *testing.T, r *http.Request, want int) *http.Response {
	t.Helper()
	c := http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != want || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("%s %s: status %d, want %d, no cross-origin access", r.Method, r.URL.Path, resp.StatusCode, want)
	}
	return resp
}

func login(t *testing.T, s *Server) *credentials {
	t.Helper()
	u, err := url.Parse(s.URL())
	if err != nil || u.Hostname() != "127.0.0.1" || u.Path != "/" || u.RawQuery != "" || !strings.HasPrefix(u.Fragment, "token=") {
		t.Fatal("invalid window URL")
	}
	body := fmt.Sprintf(`{"token":%q}`, strings.TrimPrefix(u.Fragment, "token="))
	resp := perform(t, request(t, s, "POST", "/session", body, nil), 200)
	cookies := resp.Cookies()
	if len(cookies) != 1 || cookies[0].Value == "" || cookies[0].Value == s.token || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Path != "/api/" || cookies[0].Domain != "" {
		t.Fatal("invalid window cookie")
	}
	c := cookies[0]
	var result struct {
		Key      string
		WebLinks *bool
		WebPanel *bool
	}
	if c.MaxAge <= 0 || c.MaxAge > 86400 || json.NewDecoder(resp.Body).Decode(&result) != nil ||
		result.WebPanel == nil || *result.WebPanel != (s.syncPanel != nil) ||
		result.WebLinks == nil || *result.WebLinks != (s.openLink != nil) ||
		len(result.Key) < 20 || result.Key == c.Value || result.Key == s.token {
		t.Fatal("missing window-specific key or cookie lifetime")
	}
	return &credentials{cookie: c, key: result.Key}
}

func TestWindowAdmission(t *testing.T) {
	dir := t.TempDir()
	s := window(t, t.Context(), dir)
	page := perform(t, request(t, s, "GET", "/", "", nil), 200)
	b, err := io.ReadAll(page.Body)
	if err != nil || strings.Contains(string(b), s.token) || page.Header.Get("Cache-Control") != "no-store" || page.Header.Get("Referrer-Policy") != "no-referrer" || page.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("unsafe bootstrap page")
	}
	for _, rule := range []string{"default-src 'none'", "script-src 'self';", "style-src 'self' 'unsafe-inline'", "frame-ancestors 'none'", "connect-src 'self'"} {
		if !strings.Contains(page.Header.Get("Content-Security-Policy"), rule) {
			t.Errorf("missing %q", rule)
		}
	}
	perform(t, request(t, s, "GET", "/assets/app.js", "", nil), 200)
	for _, tc := range []struct {
		path, kind string
		size       int64
	}{
		{"/font.woff2", "font/woff2", 4}, {"/favicon.ico", "image/x-icon", 3}, {"/assets/app.js", "text/javascript; charset=utf-8", 6},
	} {
		res := perform(t, request(t, s, "HEAD", tc.path, "", nil), 200)
		b, err := io.ReadAll(res.Body)
		if err != nil || len(b) != 0 || res.Header.Get("Content-Type") != tc.kind || res.ContentLength != tc.size {
			t.Errorf("unexpected static headers for %s", tc.path)
		}
	}
	perform(t, request(t, s, "GET", "/assets/", "", nil), 404)
	perform(t, request(t, s, "GET", "/../index.html", "", nil), 404)
	other := window(t, t.Context(), dir)
	if s.host == other.host || s.token == other.token {
		t.Fatal("shared window")
	}
	body := fmt.Sprintf(`{"token":%q}`, s.token)
	for _, origin := range []string{"", "null", "http://" + other.host} {
		r := request(t, s, "POST", "/session", body, nil)
		r.Header.Del("Origin")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		perform(t, r, 403)
	}
	r := request(t, s, "POST", "/session", body, nil)
	r.Host = "localhost:" + r.URL.Port()
	perform(t, r, 403)
	perform(t, request(t, other, "POST", "/session", body, nil), 403)
	perform(t, request(t, s, "POST", "/session", body+"{}", nil), 400)
	cookie := login(t, s)
	second := login(t, other)
	for _, key := range []string{"1", cookie.cookie.Value, second.key} {
		perform(t, request(t, s, "GET", "/api/status", "", &credentials{cookie.cookie, key}), 403)
	}
	perform(t, request(t, s, "GET", "/api/status", "", &credentials{second.cookie, cookie.key}), 403)
	perform(t, request(t, s, "POST", "/session", body, nil), 403)
	perform(t, request(t, other, "GET", "/api/status", "", cookie), 403)
	perform(t, request(t, s, "GET", "/api/status", "", nil), 403)
	r = request(t, s, "GET", "/api/status", "", cookie)
	r.Header.Del("X-KiteHop")
	perform(t, r, 403)
	r = request(t, s, "GET", "/api/status", "", cookie)
	r.Header.Set("Origin", "http://"+other.host)
	perform(t, r, 403)
	r = request(t, s, "POST", "/api/add", "{}", cookie)
	r.Header.Del("Origin")
	perform(t, r, 403)
	r = request(t, s, "DELETE", "/api/messages/12345678", "", cookie)
	r.Header.Add("Origin", "http://"+other.host)
	perform(t, r, 403)
	r = request(t, s, "OPTIONS", "/api/messages", "", nil)
	r.Header.Set("Origin", "http://"+other.host)
	perform(t, r, 403)
	perform(t, request(t, s, "GET", "/api/status", "", cookie), 503)
	s.mu.Lock()
	s.expires = time.Now()
	s.mu.Unlock()
	perform(t, request(t, s, "GET", "/api/status", "", cookie), 403)
	if _, err := os.Stat(filepath.Join(dir, "local")); !os.IsNotExist(err) {
		t.Fatal("missing service created local state")
	}
}

func TestAtomicLoginAndExpiry(t *testing.T) {
	s := window(t, t.Context(), t.TempDir())
	body := fmt.Sprintf(`{"token":%q}`, s.token)
	r := request(t, s, "POST", "/session", body, nil)
	s.mu.Lock()
	s.expires = time.Now()
	s.mu.Unlock()
	perform(t, r, 403)
	s = window(t, t.Context(), t.TempDir())
	body = fmt.Sprintf(`{"token":%q}`, s.token)
	var wins atomic.Int32
	var wg sync.WaitGroup
	client := &http.Client{Timeout: 8 * time.Second}
	for range 8 {
		r := request(t, s, "POST", "/session", body, nil)
		wg.Go(func() {
			res, err := client.Do(r)
			if err != nil {
				t.Error(err)
				return
			}
			res.Body.Close()
			if res.StatusCode == 200 {
				wins.Add(1)
			} else if res.StatusCode != 403 {
				t.Errorf("unexpected login result %d", res.StatusCode)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("expected one session, got %d", wins.Load())
	}
}

func TestAPIRoutes(t *testing.T) {
	for _, route := range []string{
		"GET /status", "GET /events", "GET /messages", "GET /archives", "GET /addresses",
		"POST /init", "POST /add", "POST /join", "POST /answer", "POST /rejoin", "POST /rejoin/abandon",
		"POST /connect", "POST /messages", "POST /preferences", "DELETE /messages/01234567", "DELETE /devices/" + strings.Repeat("a", 64),
	} {
		m, p, _ := strings.Cut(route, " ")
		if !allowed(m, p) {
			t.Errorf("missing %s", route)
		}
	}
	for _, route := range []string{"POST /stop", "GET /add", "GET //status", "POST /rejoin/../stop", "DELETE /devices/01234567", "DELETE /messages/zzzzzzzz", "DELETE /messages/12345678/", "DELETE /archives/12345678", "POST /archives"} {
		m, p, _ := strings.Cut(route, " ")
		if allowed(m, p) {
			t.Errorf("allowed %s", route)
		}
	}
}

func localService(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "kh-web-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	local := filepath.Join(dir, "local")
	f, err := store.OpenLockFile(filepath.Join(local, "service.lock"))
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	l, err := net.Listen("unix", filepath.Join(local, "api.sock"))
	if err != nil {
		t.Fatal(err)
	}
	s := &http.Server{Handler: handler}
	go s.Serve(l)
	t.Cleanup(func() { s.Close() })
	return dir
}

func TestLocalServiceAndStream(t *testing.T) {
	ended := make(chan struct{})
	dir := localService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "localhost" || r.Header.Get("Cookie") != "" || r.Header.Get("X-KiteHop") != "" || r.Header.Get("Origin") != "" || r.Header.Get("Authorization") != "" {
			t.Error("browser headers reached private service")
		}
		w.Header().Set("Set-Cookie", "unexpected=value")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		switch r.Method + " " + r.RequestURI {
		case "GET /status":
			io.WriteString(w, `{"address":"127.0.0.1:45873","id":"test"}`)
		case "POST /messages":
			b, err := io.ReadAll(r.Body)
			if err != nil || string(b) != `{"text":"hello"}` {
				t.Error("changed request body")
			}
			io.WriteString(w, `{"id":"sent"}`)
		case "POST /preferences":
			b, err := io.ReadAll(r.Body)
			if err != nil || string(b) != `{"preview":"private"}` {
				t.Error("changed preferences update")
			}
			io.WriteString(w, `{"language":"system","preview":"private"}`)
		case "GET /messages?follow=true&limit=0":
			w.Header().Set("Content-Type", "application/x-ndjson")
			fmt.Fprintln(w, `{"type":"ready"}`)
			http.NewResponseController(w).Flush()
			<-r.Context().Done()
			close(ended)
		case "POST /add":
			http.Redirect(w, r, "/stop", http.StatusFound)
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := window(t, ctx, dir)
	cookie := login(t, s)
	if s.Ready() {
		t.Fatal("reported readiness before status")
	}
	perform(t, request(t, s, "GET", "/", "", nil), 200)
	perform(t, request(t, s, "POST", "/api/preferences", `{"preview":"full"}`, nil), 403)
	perform(t, request(t, s, "GET", "/api/preferences", "", cookie), 404)
	notification := "/api/notification/" + strings.Repeat("a", 64)
	perform(t, request(t, s, "GET", notification, "", cookie), 404)
	perform(t, request(t, s, "GET", notification+"?device="+strings.Repeat("b", 64), "", cookie), 404)
	for _, tc := range []struct{ method, path, body, want string }{
		{"POST", "/api/preferences", `{"preview":"private"}`, "preview"},
		{"GET", "/api/status", "", "id"}, {"GET", "/api/addresses", "", "addresses"}, {"POST", "/api/messages", `{"text":"hello"}`, "id"},
	} {
		req := request(t, s, tc.method, tc.path, tc.body, cookie)
		req.Header.Set("Authorization", "browser-only")
		resp := perform(t, req, 200)
		var decoded map[string]any
		if json.NewDecoder(resp.Body).Decode(&decoded) != nil || decoded[tc.want] == nil || resp.Header.Get("Set-Cookie") != "" {
			t.Fatalf("invalid response from %s", tc.path)
		}
	}
	if !s.Ready() {
		t.Fatal("did not report readiness after status")
	}
	perform(t, request(t, s, "POST", "/api/stop", "{}", cookie), 404)
	perform(t, request(t, s, "POST", "/api/add", "{}", cookie), 502)
	perform(t, request(t, s, "GET", "/api/%73tatus", "", cookie), 403)
	resp := perform(t, request(t, s, "GET", "/api/messages?follow=true&limit=0", "", cookie), 200)
	var ready struct{ Type string }
	if err := json.NewDecoder(resp.Body).Decode(&ready); err != nil || ready.Type != "ready" {
		t.Fatal("missing streamed event", err)
	}
	cancel()
	select {
	case <-s.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("browser did not exit on cancellation")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("private stream still running")
	}
}

func TestRejectUntrustedServicePath(t *testing.T) {
	dir := localService(t, func(http.ResponseWriter, *http.Request) { t.Error("reached an unverified service") })
	// A listener alone isn't sufficient. Both the private directory and
	// the service ownership file must pass the device client's checks.
	lock := filepath.Join(dir, "local", "service.lock")
	if err := os.Rename(lock, lock+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(lock, 0700); err != nil {
		t.Fatal(err)
	}
	s := window(t, t.Context(), dir)
	resp := perform(t, request(t, s, "GET", "/api/status", "", login(t, s)), 503)
	data, err := io.ReadAll(resp.Body)
	if err != nil || strings.TrimSpace(string(data)) != `{"error":"service"}` {
		t.Fatal("leaked service diagnostics")
	}
}

func TestIdleStreamAndRequestLimit(t *testing.T) {
	ended := make(chan struct{})
	dir := localService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/events" {
			t.Error("forwarded oversized request")
			return
		}
		w.Header().Set("Content-Type", "Application/X-NDJSON; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		http.NewResponseController(w).Flush()
		<-r.Context().Done()
		close(ended)
	})
	s := window(t, t.Context(), dir)
	auth := login(t, s)
	large := strings.Repeat("a", 6*record.MaxTextSize+4097)
	for _, chunked := range []bool{false, true} {
		r := request(t, s, "POST", "/api/messages", large, auth)
		if chunked {
			r.ContentLength = -1
		} else {
			// Let the server reject the header before any upload starts.
			r.Header.Set("Expect", "100-continue")
		}
		resp := perform(t, r, 413)
		data, err := io.ReadAll(resp.Body)
		if err != nil || strings.TrimSpace(string(data)) != `{"error":"input"}` {
			t.Fatal("wrong size diagnostic")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := request(t, s, "GET", "/api/events", "", auth)
	resp := perform(t, r.WithContext(ctx), 200)
	if resp.Header.Get("Content-Type") != "application/x-ndjson" {
		t.Fatal("stream type lost")
	}
	cancel()
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("idle stream survived browser cancellation")
	}
}
