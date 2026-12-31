package browser

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/kitehop-app/kitehop/internal/transfer"
)

// CaptureBridge is available only in a native window. Raw images are not
// routed to the device API, staged as files, or retained for later downloads.
type CaptureBridge struct {
	Key interface {
		Status() (enabled, problem bool)
		Active() bool
		Set(bool) error
	}
	Take         func(ctx context.Context, includeApp bool) (*CapturedImage, error)
	Permission   func(context.Context) (bool, error)
	DismissGuide func()
}

type CapturedImage struct {
	// Release a pending hide even if encoding, delivery or presentation fails.
	// Called under Server.mu. Only enqueue cleanup, never wait for the UI
	// or call back into the server. Presentation may have restored it already.
	Release func()
	Image   *image.RGBA
	Windows []image.Rectangle
	Present func(context.Context) (func(), error)
}

var (
	ErrCaptureFullscreen = errors.New("exit fullscreen before capture")
	ErrCapturePermission = errors.New("capture permission required")
	ErrCaptureDisplay    = errors.New("capture display unavailable")
	ErrCaptureSize       = errors.New("capture size limit")
)

const captureHeader = "X-KiteHop-Capture"

// Server.mu protects ownership and stage transitions. Only the handler that
// entered fullscreen can release that slot, after it has requested restore.
type captureSession struct {
	token   string
	ctx     context.Context
	cancel  context.CancelFunc
	size    image.Point
	present func(context.Context) (func(), error)
	timer   *time.Timer // non-nil only during PNG delivery and editor startup
	release func()
	editing bool
	done    chan struct{}
}

// RequestScreenshot is called only by the native accelerator. A notification
// wakes the page, but cannot mint or replay a key press. Also covers a new
// window that has not authenticated yet. Nothing here reads the display.
func (s *Server) RequestScreenshot(at time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	epoch := s.lockEpoch()
	if !s.canUseKey(at) || at.Sub(s.lastKey) < 500*time.Millisecond {
		return false
	}
	s.lastKey, s.pendingKey, s.pendingEpoch = at, at, epoch
	return true
}

func (s *Server) lockEpoch() uint64 {
	if s.appLock != nil && s.appLock.Epoch != nil {
		return s.appLock.Epoch()
	}
	return 0
}

func (s *Server) canUseKey(at time.Time) bool {
	age := time.Since(at)
	return age >= 0 && age < 3*time.Second && s.lifetime.Err() == nil &&
		s.capture != nil && s.capture.Key != nil && s.capture.Key.Active() &&
		s.shot == nil && !s.saving.Load() && (s.appLock == nil || !s.appLock.Locked())
}

func (s *Server) takeKey() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := s.pendingKey
	s.pendingKey = time.Time{}
	if !s.canUseKey(at) || s.lockEpoch() != s.pendingEpoch {
		return 0
	}
	return at.UnixMilli()
}

func (s *Server) captureKeySetting(w http.ResponseWriter, r *http.Request) {
	if s.capture == nil || s.capture.Key == nil {
		fail(w, 404, "not_found")
		return
	}
	key := s.capture.Key
	if r.Method == "POST" {
		on, ok := switchChoice(w, r)
		if !ok {
			return
		}
		if r.Context().Err() != nil || s.lifetime.Err() != nil || key.Set(on) != nil {
			fail(w, 503, "shortcut_unavailable")
			return
		}
		if !on {
			s.takeKey()
		}
	}
	w.Header().Set("Content-Type", "application/json")
	enabled, problem := key.Status()
	json.NewEncoder(w).Encode(map[string]bool{"available": true, "enabled": enabled, "problem": problem})
}

func (s *Server) reserveCapture() *captureSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.shot != nil || s.saving.Load() {
		return nil
	}
	ctx, cancel := context.WithDeadline(context.Background(), s.expires)
	s.pendingKey = time.Time{}
	s.shot = &captureSession{token: rand.Text(), ctx: ctx, cancel: cancel, done: make(chan struct{})}
	return s.shot
}

func (s *Server) releaseCapture(c *captureSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.shot == c {
		s.clearCaptureLocked(c)
	}
}

func (s *Server) clearCaptureLocked(c *captureSession) {
	if c.timer != nil {
		c.timer.Stop()
	}
	c.cancel()
	// Queue restoration before waking a waiting close or admitting a retry.
	if c.release != nil {
		c.release()
		c.release = nil
	}
	close(c.done)
	s.shot = nil
}

func (s *Server) matchCaptureLocked(token string) *captureSession {
	if c := s.shot; c != nil && subtle.ConstantTimeCompare([]byte(token), []byte(c.token)) == 1 {
		return c
	}
	return nil
}

// An empty token is reserved for server shutdown. A capture waiting for
// presentation has no handler left to release it.
func (s *Server) stopCapture(token string) <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.shot
	if c == nil || token != "" && s.matchCaptureLocked(token) == nil {
		return nil
	}
	c.cancel()
	if c.timer != nil {
		s.clearCaptureLocked(c)
	}
	return c.done
}

func captureError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrCaptureFullscreen):
		fail(w, 409, "capture_fullscreen")
	case errors.Is(err, ErrCapturePermission):
		fail(w, 409, "capture_permission")
	case errors.Is(err, ErrCaptureDisplay):
		fail(w, 409, "capture_display")
	case errors.Is(err, ErrCaptureSize):
		fail(w, 413, "capture_size")
	default:
		fail(w, 503, "capture_unavailable")
	}
}

func (s *Server) captureRequest(w http.ResponseWriter, r *http.Request, path string) {
	b := s.capture
	if b == nil || b.Take == nil {
		fail(w, 503, "capture_unavailable")
		return
	}
	if path == "/capture/save" {
		s.saveCapture(w, r)
		return
	}
	tokenRequest := path == "/capture/present" || path == "/capture/close"
	if path != "/capture/shortcut" && path != "/capture" && path != "/capture/with-app" && path != "/capture/permission" && path != "/capture/dismiss" && !tokenRequest {
		fail(w, 404, "not_found")
		return
	}
	var payload map[string]string
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
	if err != nil || kind != "application/json" || d.Decode(&payload) != nil || payload == nil || d.Decode(new(any)) != io.EOF ||
		tokenRequest && (len(payload) != 1 || payload["token"] == "") || !tokenRequest && len(payload) != 0 {
		fail(w, 400, "input")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch path {
	case "/capture/shortcut":
		json.NewEncoder(w).Encode(map[string]int64{"at": s.takeKey()})
	case "/capture/dismiss":
		if b.DismissGuide != nil {
			b.DismissGuide()
		}
		io.WriteString(w, `{"ok":true}`)
	case "/capture/present":
		s.presentCapture(w, r, payload["token"])
	case "/capture/close":
		done := s.stopCapture(payload["token"])
		if done == nil {
			fail(w, 409, "capture_expired")
			return
		}
		select {
		case <-done:
			io.WriteString(w, `{"ok":true}`)
		case <-r.Context().Done():
		case <-time.After(4 * time.Second):
			fail(w, 409, "capture_busy")
		}
	default:
		c := s.reserveCapture()
		if c == nil {
			fail(w, 409, "capture_busy")
			return
		}
		if path == "/capture/permission" {
			defer s.releaseCapture(c)
			if b.Permission == nil {
				fail(w, 503, "capture_unavailable")
				return
			}
			granted, err := b.Permission(r.Context())
			if err != nil {
				captureError(w, err)
				return
			}
			json.NewEncoder(w).Encode(map[string]bool{"granted": granted})
			return
		}
		if !s.writeCapture(w, r, c, path == "/capture/with-app") {
			s.releaseCapture(c)
		}
	}
}

func (s *Server) writeCapture(w http.ResponseWriter, r *http.Request, c *captureSession, includeApp bool) bool {
	f, err := s.capture.Take(r.Context(), includeApp)
	// One deadline covers encoding, delivery and editor startup. A hidden
	// window has 10s of the 30s client budget after preparation (up to 5s)
	// and the native capture (up to 15s). Expiry releases the slot as well.
	until := time.Now().Add(30 * time.Second)
	if f != nil && f.Release != nil {
		until = time.Now().Add(10 * time.Second)
	}
	s.mu.Lock()
	if f != nil {
		c.release = f.Release
	}
	if c.ctx.Err() != nil || r.Context().Err() != nil {
		s.mu.Unlock()
		if r.Context().Err() == nil {
			fail(w, 409, "capture_expired")
		}
		return false
	}
	if s.expires.Before(until) {
		until = s.expires
	}
	c.timer = time.AfterFunc(time.Until(until), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.shot == c && c.timer != nil {
			s.clearCaptureLocked(c)
		}
	})
	s.mu.Unlock()
	if err != nil || f == nil || f.Image == nil || f.Present == nil {
		captureError(w, err)
		return false
	}
	bounds := f.Image.Bounds()
	if bounds.Empty() || bounds.Min != (image.Point{}) || bounds.Dx() > 32768 || bounds.Dy() > 32768 || bounds.Dx() > (40<<20)/bounds.Dy() {
		captureError(w, ErrCaptureSize)
		return false
	}
	rects := make([][4]int, 0, min(80, len(f.Windows)))
	for _, b := range f.Windows {
		b = b.Intersect(bounds)
		if !b.Empty() {
			rects = append(rects, [4]int{b.Min.X, b.Min.Y, b.Dx(), b.Dy()})
		}
		if len(rects) == 80 {
			break
		}
	}
	data, _ := json.Marshal(rects)
	w.Header().Set("X-KiteHop-Windows", string(data))
	w.Header().Set(captureHeader, c.token)
	w.Header().Set("Content-Type", "image/png")
	control := http.NewResponseController(w)
	control.SetWriteDeadline(until)
	defer control.SetWriteDeadline(time.Time{})
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if enc.Encode(w, f.Image) != nil || control.Flush() != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Context().Err() != nil || c.ctx.Err() != nil {
		return false
	}
	c.size = bounds.Size()
	c.present = f.Present
	return true
}

// An open response ties the fullscreen lease to the page even if pagehide
// never runs. Closing the reader or losing the window also cancels a save.
func (s *Server) presentCapture(w http.ResponseWriter, r *http.Request, token string) {
	s.mu.Lock()
	c := s.matchCaptureLocked(token)
	if c == nil || c.ctx.Err() != nil || c.present == nil || r.Context().Err() != nil {
		s.mu.Unlock()
		fail(w, 409, "capture_expired")
		return
	}
	show := c.present
	c.present = nil
	c.timer.Stop()
	c.timer = nil
	s.mu.Unlock()
	defer s.releaseCapture(c)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()
	if ctx.Err() != nil || c.ctx.Err() != nil {
		fail(w, 409, "capture_expired")
		return
	}
	restore, err := show(ctx)
	if restore != nil {
		defer restore()
	}
	// Closing the stream must retire every pending operation before
	// the window becomes usable again, including a pending save dialog.
	defer c.cancel()
	if err != nil {
		captureError(w, err)
		return
	}
	s.mu.Lock()
	c.editing = true
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/x-ndjson")
	control := http.NewResponseController(w)
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	line := "{\"presented\":true}\n"
	for ctx.Err() == nil {
		control.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_, err := io.WriteString(w, line)
		if err == nil {
			err = control.Flush()
		}
		control.SetWriteDeadline(time.Time{})
		if err != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			line = "{\"keepalive\":true}\n"
		}
	}
}

func (s *Server) saveCapture(w http.ResponseWriter, r *http.Request) {
	tokens := r.Header.Values(captureHeader)
	if len(tokens) != 1 || tokens[0] == "" || r.Header.Get("Content-Type") != "image/png" {
		fail(w, 400, "input")
		return
	}
	s.mu.Lock()
	c := s.matchCaptureLocked(tokens[0])
	if c == nil || !c.editing || c.ctx.Err() != nil {
		s.mu.Unlock()
		fail(w, 409, "capture_expired")
		return
	}
	s.mu.Unlock()
	if s.choose == nil {
		fail(w, 503, "capture_unavailable")
		return
	}
	if !s.saving.CompareAndSwap(false, true) {
		fail(w, 409, "capture_busy")
		return
	}
	defer s.saving.Store(false)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()
	// A canvas export cannot exceed the original screen in either dimension.
	limit := int64(c.size.X*c.size.Y)*4 + 1<<20
	if r.ContentLength > limit {
		fail(w, 413, "capture_size")
		return
	}
	var data bytes.Buffer
	if r.ContentLength > 0 {
		data.Grow(int(r.ContentLength))
	}
	_, readErr := io.Copy(&data, http.MaxBytesReader(w, r.Body, limit))
	var tooLarge *http.MaxBytesError
	if errors.As(readErr, &tooLarge) {
		fail(w, 413, "capture_size")
		return
	}
	if readErr != nil || !validCapturePNG(data.Bytes(), c.size) {
		fail(w, 400, "input")
		return
	}
	if ctx.Err() != nil || c.ctx.Err() != nil {
		fail(w, 409, "capture_expired")
		return
	}
	path, err := s.choose(time.Now().Format("KiteHop-20060102-150405.000.png"))
	if err != nil {
		fail(w, 500, "capture_save")
		return
	}
	if ctx.Err() != nil || c.ctx.Err() != nil {
		fail(w, 409, "capture_expired")
		return
	}
	if path != "" {
		if err := transfer.Save(ctx, path, &data, int64(data.Len())); err != nil {
			fail(w, 500, "capture_save")
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"saved": path != ""})
}

func validCapturePNG(data []byte, size image.Point) bool {
	conf, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || conf.Width > size.X || conf.Height > size.Y || data[24] > 8 {
		return false
	}
	src := bytes.NewReader(data)
	_, err = png.Decode(src)
	return err == nil && src.Len() == 0
}
