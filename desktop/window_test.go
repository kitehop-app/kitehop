package main

import (
	"context"
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/browser"
	"github.com/kitehop-app/kitehop/internal/store"
)

// Model an independently owned service. Track long-lived subscriptions over
// the real local socket rather than replacing browser.Server with a mock.
func device(t *testing.T, idle chan<- struct{}) (string, <-chan struct{}) {
	t.Helper()
	dir, err := os.MkdirTemp("", "kh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	lock, err := store.OpenLockFile(filepath.Join(dir, "local", "service.lock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	ln, err := net.Listen("unix", filepath.Join(dir, "local", "api.sock"))
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{}, 4)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"id":"device"}`) })
	var prefs atomic.Int32
	mux.HandleFunc("GET /preferences", func(w http.ResponseWriter, r *http.Request) {
		lang := "en"
		if prefs.Add(1) > 1 {
			lang = "zh"
		}
		fmt.Fprintf(w, `{"language":"%s","preview":"source"}`, lang)
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		fmt.Fprintln(w, `{"type":"ready"}`)
		if idle == nil {
			fmt.Fprintln(w, `{"type":"message","id":"opaque"}`)
			fmt.Fprintln(w, `{"type":"preferences"}`)
		}
		w.(http.Flusher).Flush()
		if idle != nil {
			close(idle)
		}
		<-r.Context().Done()
		ended <- struct{}{}
	})
	s := &http.Server{Handler: mux}
	go s.Serve(ln)
	t.Cleanup(func() { s.Close() })
	return dir, ended
}

func openView(t *testing.T, w *shell) *view {
	t.Helper()
	s, err := browser.Start(t.Context(), w.dir, fstest.MapFS{"index.html": {Data: []byte("ok")}})
	if err != nil {
		t.Fatal(err)
	}
	v := &view{server: s, closed: make(chan struct{})}
	w.current.Store(v)
	t.Cleanup(func() { w.close(v) })
	return v
}

func watchView(t *testing.T, v *view) {
	t.Helper()
	u, err := url.Parse(v.server.URL())
	if err != nil {
		t.Fatal("bad local address")
	}
	base := "http://" + u.Host
	client := http.Client{Transport: &http.Transport{}, Timeout: 6 * time.Second}
	t.Cleanup(client.CloseIdleConnections)
	body := fmt.Sprintf(`{"token":%q}`, strings.TrimPrefix(u.Fragment, "token="))
	req, err := http.NewRequestWithContext(t.Context(), "POST", base+"/session", strings.NewReader(body))
	if err != nil {
		t.Fatal("bad session request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", base)
	r, err := client.Do(req)
	if err != nil {
		t.Fatal("cannot authenticate")
	}
	var auth struct{ Key string }
	decodeErr := json.NewDecoder(r.Body).Decode(&auth)
	r.Body.Close()
	if r.StatusCode != 200 || len(r.Cookies()) != 1 || decodeErr != nil || auth.Key == "" {
		t.Fatal("login rejected")
	}
	req, err = http.NewRequestWithContext(t.Context(), "GET", base+"/api/events", nil)
	if err != nil {
		t.Fatal("bad stream request")
	}
	req.AddCookie(r.Cookies()[0])
	req.Header.Set("X-KiteHop", auth.Key)
	r, err = client.Do(req)
	if err != nil || r.StatusCode != 200 {
		t.Fatal("stream unavailable")
	}
	t.Cleanup(func() { r.Body.Close() })
}

func TestCloseReleasesWindowOnly(t *testing.T) {
	dir, ended := device(t, nil)
	w := &shell{dir: dir}
	v := openView(t, w)
	watchView(t, v)
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() { w.close(v) })
	}
	group.Wait()
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("browser stream still subscribed")
	}
	if w.current.Load() != nil || !running(t.Context(), dir) {
		t.Fatal("wrong lifecycle owner")
	}
	original, _ := url.Parse(v.server.URL())
	if c, err := net.DialTimeout("tcp", original.Host, time.Second); err == nil {
		c.Close()
		t.Fatal("old origin still listening")
	}
	next := openView(t, w)
	if next.server.URL() == v.server.URL() {
		t.Fatal("reused session")
	}
	w.close(v)
	if w.current.Load() != next {
		t.Fatal("late close released next window")
	}
	watchView(t, next)
	w.close(next)
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("second stream leaked")
	}
	if err := startService(t.Context(), dir, t.TempDir()); err != nil {
		t.Fatal("launched companion despite live service")
	}
}

func TestEventWatchIsIndependent(t *testing.T) {
	dir, ended := device(t, nil)
	client := browser.LocalTransport(dir)
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	n := 0
	listen(ctx, client, "", func(e api.Event, _ bool) {
		if e.Type == "message" {
			n++
			cancel()
		}
	})
	if n != 1 {
		t.Fatalf("got %d notifications", n)
	}
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("event stream leaked")
	}
}

func TestCancelIdleWatch(t *testing.T) {
	ready := make(chan struct{})
	dir, ended := device(t, ready)
	client := browser.LocalTransport(dir)
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		listen(ctx, client, "", func(e api.Event, _ bool) {
			if e.Type == "message" {
				t.Error("unexpected message")
			}
		})
	}()
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("no stream")
	}
	cancel()
	for _, ch := range []<-chan struct{}{done, ended} {
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatal("idle stream not released")
		}
	}
}

func TestQuitBeforeCreation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := new(shell)
	if w.reveal(ctx, revealRequest{}) != context.Canceled || w.current.Load() != nil {
		t.Fatal("window opened during shutdown")
	}
	if err := onMain(ctx, func() { t.Fatal("invoked after shutdown") }); err != context.Canceled {
		t.Fatal(err)
	}
	if until(ctx, func() bool { t.Fatal("poll after shutdown"); return false }) {
		t.Fatal("unexpected completion")
	}
}

func TestBootstrapRejectsUnknownBinary(t *testing.T) {
	bin := t.TempDir()
	path := filepath.Join(bin, "kitehop")
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	if err := os.WriteFile(path, []byte("invalid"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := companion(bin); err == nil {
		t.Fatal("unknown companion started")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dst, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(dst, f)
	if closeErr := dst.Close(); err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	if _, err := buildinfo.ReadFile(path); err != nil {
		t.Fatal(err)
	}
	if _, err := companion(bin); err == nil {
		t.Fatal("unrelated Go program accepted")
	}
	if runtime.GOOS != "windows" {
		for _, mode := range []os.FileMode{0775, 0777} {
			if err := os.Chmod(bin, mode); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(bin)
			if err != nil || trusted(info) {
				t.Fatal("unsafe directory", mode, err)
			}
		}
	}
}

func TestQuitDuringNotification(t *testing.T) {
	var calls notificationCalls
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	go func() {
		_ = calls.call(ctx, func() error {
			close(started)
			<-release // simulated authorization or delivery waiting for the main queue
			return nil
		})
	}()
	<-started
	cancel()
	closed, returned := make(chan struct{}), make(chan struct{})
	go func() {
		calls.close(func() { close(closed) })
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("quit blocked on a native callback")
	}
	select {
	case <-closed:
		t.Fatal("service shut down during a native call")
	default:
	}
	unblock()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("service was not released after callback")
	}
	if err := calls.call(ctx, func() error {
		t.Fatal("native call started during shutdown")
		return nil
	}); err != context.Canceled {
		t.Fatal("missing cancellation")
	}
}

func TestIdleNotificationShutdown(t *testing.T) {
	var calls notificationCalls
	closed := false
	calls.close(func() { closed = true })
	if !closed {
		t.Fatal("idle service must shut down before quit returns")
	}
}
