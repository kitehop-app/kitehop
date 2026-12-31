// Package browser gives one local window access to the running device.
package browser

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kitehop-app/kitehop/internal/clipboard"
	"github.com/kitehop-app/kitehop/internal/home"
)

type Server struct {
	host, token, cookie string
	expires             time.Time
	assets              fs.FS
	transport           *http.Transport
	stop                context.CancelFunc
	done                chan struct{}
	err                 error

	mu           sync.Mutex
	session, key string
	ready        atomic.Bool
	tickets      map[string]download
	media        map[string]*mediaTicket
	lifetime     context.Context
	documents    chan struct{}
	choose       SaveDialog
	openLink     OpenLink
	syncPanel    SyncWebPanel
	saving       atomic.Bool
	clipboard    *clipboard.Controller
	appLock      *AppLock
	capture      *CaptureBridge
	shot         *captureSession
	lastKey      time.Time
	pendingKey   time.Time
	pendingEpoch uint64
}

// Ready reports whether this window has authenticated and read device status.
func (s *Server) Ready() bool { return s.ready.Load() }

// Done closes on cancellation and on unexpected listener failure.
func (s *Server) Done() <-chan struct{} { return s.done }

// Start opens a new IPv4 loopback origin. It never starts or stops a device.
func Start(ctx context.Context, dir string, assets fs.FS) (*Server, error) {
	return StartWithSave(ctx, dir, assets, nil)
}

// SaveDialog lets a native window ask the user for a destination. An empty
// path cancels the export. Web content never sees the local path.
type SaveDialog func(name string) (string, error)

func StartWithSave(ctx context.Context, dir string, assets fs.FS, choose SaveDialog) (*Server, error) {
	return StartWithCapture(ctx, dir, assets, choose, nil)
}

func StartWithCapture(ctx context.Context, dir string, assets fs.FS, choose SaveDialog, capture *CaptureBridge) (*Server, error) {
	return StartDesktop(ctx, dir, assets, choose, capture, nil, nil, nil)
}

func StartDesktop(ctx context.Context, dir string, assets fs.FS, choose SaveDialog, capture *CaptureBridge, controller *clipboard.Controller, appLock *AppLock, web *WebActions) (*Server, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if assets == nil {
		return nil, errors.New("browser: missing assets")
	}
	if info, err := fs.Stat(assets, "index.html"); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("browser: missing index.html")
	}
	dir, err := home.DataDir(dir)
	if err != nil {
		return nil, err
	}
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &Server{
		capture: capture, clipboard: controller, appLock: appLock,
		choose: choose, tickets: make(map[string]download),
		media: make(map[string]*mediaTicket), lifetime: ctx, documents: make(chan struct{}, 2), host: ln.Addr().String(), token: rand.Text(), cookie: "kitehop-" + rand.Text(),
		expires: time.Now().Add(time.Minute), assets: assets, transport: LocalTransport(dir),
		stop: cancel, done: make(chan struct{}),
	}
	if web != nil {
		s.openLink = web.Open
		s.syncPanel = web.Panel
	}
	h := &http.Server{
		Handler: s, BaseContext: func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, IdleTimeout: time.Minute,
		MaxHeaderBytes: 32 << 10,
	}
	closed := make(chan struct{})
	context.AfterFunc(ctx, func() {
		s.stopCapture("")
		h.Close()
		s.transport.CloseIdleConnections()
		close(closed)
	})
	go func() {
		if err := h.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			s.err = err
		}
		cancel()
		<-closed
		close(s.done)
	}()
	return s, nil
}

// URL contains a one-use credential. Keep it out of request paths and logs.
func (s *Server) URL() string { return "http://" + s.host + "/#token=" + s.token }

// Close interrupts both the browser connections and the private API streams.
func (s *Server) Close() error {
	s.stop()
	<-s.done
	return s.err
}

const policy = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; font-src 'self'; connect-src 'self'; base-uri 'none'; " +
	"media-src 'self' blob:; worker-src 'self'; " +
	"form-action 'none'; frame-ancestors 'none'"

func fail(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": code})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", policy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("X-Frame-Options", "DENY")
	origins := r.Header.Values("Origin")
	read := r.Method == "GET" || r.Method == "HEAD"
	if r.Host != s.host || r.URL.IsAbs() || r.URL.Host != "" || r.URL.RawPath != "" ||
		(len(origins) != 0 || !read) && (len(origins) != 1 || origins[0] != "http://"+s.host) {
		fail(w, 403, "session")
		return
	}

	switch {
	case r.Method == "POST" && r.URL.Path == "/session" && r.URL.RawQuery == "":
		s.login(w, r)
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/download/"):
		s.download(w, r)
	case read && strings.HasPrefix(r.URL.Path, "/api/media/"):
		s.play(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/"):
		if !s.authorized(r) {
			fail(w, 403, "session")
			return
		}
		s.proxy(w, r)
	case read:
		s.asset(w, r)
	default:
		fail(w, 404, "not_found")
	}
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Token string `json:"token"`
	}
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if err != nil || kind != "application/json" || dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF {
		fail(w, 400, "input")
		return
	}
	s.mu.Lock()
	if s.session != "" || !time.Now().Before(s.expires) || subtle.ConstantTimeCompare([]byte(input.Token), []byte(s.token)) != 1 {
		s.mu.Unlock()
		fail(w, 403, "session")
		return
	}
	const lifetime = 24 * time.Hour
	s.session, s.key = rand.Text(), rand.Text()
	s.expires = time.Now().Add(lifetime)
	session, key := s.session, s.key
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: s.cookie, Value: session, Path: "/api/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: int(lifetime / time.Second)})
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"key": key, "webLinks": s.openLink != nil, "webPanel": s.syncPanel != nil,
		"capture": s.capture != nil, "captureKey": s.capture != nil && s.capture.Key != nil,
	})
}

func (s *Server) authorized(r *http.Request) bool {
	// Cookies can reach other ports. Only the window that consumed the
	// login token receives the independent header credential.
	keys := r.Header.Values("X-KiteHop")
	cookies := r.CookiesNamed(s.cookie)
	if len(cookies) != 1 || len(keys) != 1 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.session != "" && time.Now().Before(s.expires) &&
		subtle.ConstantTimeCompare([]byte(s.key), []byte(keys[0])) == 1 &&
		subtle.ConstantTimeCompare([]byte(s.session), []byte(cookies[0].Value)) == 1
}

var assetTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".css": "text/css; charset=utf-8",
	".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8",
	".png": "image/png", ".svg": "image/svg+xml", ".webp": "image/webp",
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".ico": "image/x-icon",
	".woff": "font/woff", ".woff2": "font/woff2",
}

func (s *Server) asset(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	kind := assetTypes[path.Ext(name)]
	if kind == "" || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:") {
		http.NotFound(w, r)
		return
	}
	f, err := s.assets.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	if r.Method == "GET" {
		io.Copy(w, f)
	}
}
