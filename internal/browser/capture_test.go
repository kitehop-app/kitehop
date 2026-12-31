package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"
)

const shotPath = "/api/capture"

type captureFixture struct {
	*Server
	auth                                *credentials
	permissions, takes, shows, restores atomic.Int32
	restore                             chan struct{}
}

func newCaptureFixture(t *testing.T, choose SaveDialog, change func(*CaptureBridge)) *captureFixture {
	t.Helper()
	f := &captureFixture{restore: make(chan struct{}, 4)}
	bridge := &CaptureBridge{
		Permission: func(context.Context) (bool, error) { f.permissions.Add(1); return true, nil },
		Take: func(context.Context, bool) (*CapturedImage, error) {
			f.takes.Add(1)
			img := image.NewRGBA(image.Rect(0, 0, 32, 24))
			img.SetRGBA(31, 23, color.RGBA{10, 20, 30, 255})
			regions := []image.Rectangle{image.Rect(-8, -5, 10, 9), image.Rect(5, 3, 8, 10)}
			for range 100 {
				regions = append(regions, image.Rect(2, 8, 40, 18))
			}
			return &CapturedImage{Image: img, Windows: regions, Present: func(context.Context) (func(), error) {
				f.shows.Add(1)
				return func() { f.restores.Add(1); f.restore <- struct{}{} }, nil
			}}, nil
		},
	}
	if change != nil {
		change(bridge)
	}
	s, err := StartWithCapture(t.Context(), t.TempDir(), fstest.MapFS{"index.html": {}}, choose, bridge)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	f.Server = s
	res := perform(t, request(t, s, "POST", "/session", fmt.Sprintf(`{"token":%q}`, s.token), nil), 200)
	var cfg struct {
		Key     string
		Capture bool
	}
	if json.NewDecoder(res.Body).Decode(&cfg) != nil || !cfg.Capture || cfg.Key == "" {
		t.Fatal("missing native capability")
	}
	f.auth = &credentials{cookie: res.Cookies()[0], key: cfg.Key}
	return f
}

func (f *captureFixture) post(t *testing.T, path, body string, status int) *http.Response {
	t.Helper()
	return perform(t, request(t, f.Server, "POST", shotPath+path, body, f.auth), status)
}

func (f *captureFixture) captureFrame(t *testing.T) string {
	t.Helper()
	response := f.post(t, "", "{}", 200)
	defer response.Body.Close()
	token := response.Header.Get(captureHeader)
	if token == "" || response.Header.Get("Content-Type") != "image/png" || response.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("incorrect capture headers")
	}
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil || img.Bounds() != image.Rect(0, 0, 32, 24) || color.RGBAModel.Convert(img.At(31, 23)) != (color.RGBA{10, 20, 30, 255}) {
		t.Fatal("invalid pixels", err)
	}
	var windows [][4]int
	if json.Unmarshal([]byte(response.Header.Get("X-KiteHop-Windows")), &windows) != nil || len(windows) != 80 ||
		windows[0] != ([4]int{0, 0, 10, 9}) || windows[1] != ([4]int{5, 3, 3, 7}) || windows[79] != ([4]int{2, 8, 30, 10}) {
		t.Fatal("wrong geometry or stacking")
	}
	return token
}

func tokenBody(token string) string { return fmt.Sprintf(`{"token":%q}`, token) }

func (f *captureFixture) begin(t *testing.T, token string) *http.Response {
	t.Helper()
	res := f.post(t, "/present", tokenBody(token), 200)
	var start struct{ Presented bool }
	if res.Header.Get("Content-Type") != "application/x-ndjson" || json.NewDecoder(res.Body).Decode(&start) != nil || !start.Presented {
		t.Fatal("missing presentation confirmation")
	}
	return res
}

func (f *captureFixture) waitRestore(t *testing.T) {
	t.Helper()
	select {
	case <-f.restore:
	case <-time.After(2 * time.Second):
		t.Fatal("editor did not restore window")
	}
}

func TestCaptureIncludeAppIsExplicitAndOneShot(t *testing.T) {
	modes := make(chan bool, 4)
	released := make(chan struct{}, 4)
	f := newCaptureFixture(t, nil, func(b *CaptureBridge) {
		take := b.Take
		b.Take = func(ctx context.Context, includeApp bool) (*CapturedImage, error) {
			modes <- includeApp
			frame, err := take(ctx, includeApp)
			frame.Release = func() { released <- struct{}{} }
			return frame, err
		}
	})
	perform(t, request(t, f.Server, "POST", shotPath+"/with-app", "{}", nil), 403)
	f.post(t, "/with-app", `{"token":"other"}`, 400)
	f.post(t, "", `{"includeApp":true}`, 400)
	f.post(t, "/with-app?repeat=true", "{}", 404)
	for _, path := range []string{"", "/with-app", ""} {
		res := f.post(t, path, "{}", 200)
		token := res.Header.Get(captureHeader)
		res.Body.Close()
		if got := <-modes; got != (path == "/with-app") {
			t.Fatalf("capture %q included app: %v", path, got)
		}
		f.post(t, "/with-app", "{}", 409)
		f.post(t, "/close", tokenBody(token), 200)
		select {
		case <-released:
		default:
			t.Fatal("close acknowledged before the window restore was queued")
		}
	}
	if f.takes.Load() != 3 {
		t.Fatal("capture started without an explicit request")
	}
}

func TestCaptureHandoffRetiresBeforeReuse(t *testing.T) {
	for _, action := range []string{"close", "expired", "shutdown", "delivery", "presentation"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				released := 0
				server := &Server{expires: time.Now().Add(time.Hour), capture: &CaptureBridge{
					Take: func(context.Context, bool) (*CapturedImage, error) {
						f := &CapturedImage{
							Image:   image.NewRGBA(image.Rect(0, 0, 2, 2)),
							Release: func() { released++ },
							Present: func(context.Context) (func(), error) { return nil, ErrCaptureDisplay },
						}
						if action == "delivery" {
							f.Image = nil
						}
						return f, nil
					},
				}}
				call := func(path, body string) int {
					r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
					r.Header.Set("Content-Type", "application/json")
					w := httptest.NewRecorder()
					server.captureRequest(w, r, path)
					return w.Code
				}
				status := call("/capture", "{}")
				if action == "delivery" {
					if status != 503 {
						t.Fatal(status)
					}
				} else {
					if status != 200 {
						t.Fatal(status)
					}
					server.mu.Lock()
					c := server.shot
					server.mu.Unlock()
					switch action {
					case "close":
						if call("/capture/close", tokenBody(c.token)) != 200 {
							t.Fatal("close failed")
						}
					case "expired":
						time.Sleep(6 * time.Second)
						server.mu.Lock()
						early := released != 0 || server.shot != c
						server.mu.Unlock()
						if early {
							t.Fatal("early hidden window timeout")
						}
						time.Sleep(5 * time.Second)
						synctest.Wait()
					case "shutdown":
						server.stopCapture("")
					case "presentation":
						if call("/capture/present", tokenBody(c.token)) != 409 {
							t.Fatal("presentation not rejected")
						}
					}
					select {
					case <-c.done:
					default:
						t.Fatal("capture still busy")
					}
				}
				if released != 1 {
					t.Fatalf("restore queued %d times before retry", released)
				}
				next := server.reserveCapture()
				if next == nil {
					t.Fatal("immediate retry failed")
				}
				time.Sleep(time.Minute)
				synctest.Wait()
				if released != 1 || server.shot != next {
					t.Fatal("old timer touched a new session")
				}
				server.releaseCapture(next)
			})
		})
	}
}

func TestCaptureExpiresWhileTakingFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		released := 0
		server := &Server{expires: time.Now().Add(time.Second), capture: &CaptureBridge{
			Take: func(context.Context, bool) (*CapturedImage, error) {
				time.Sleep(2 * time.Second)
				return &CapturedImage{
					Image:   image.NewRGBA(image.Rect(0, 0, 2, 2)),
					Release: func() { released++ },
					Present: func(context.Context) (func(), error) { t.Fatal("presented expired frame"); return nil, nil },
				}, nil
			},
		}}
		r := httptest.NewRequest(http.MethodPost, "/capture", strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		server.captureRequest(w, r, "/capture")
		if w.Code != 409 || !strings.Contains(w.Body.String(), "capture_expired") || w.Header().Get(captureHeader) != "" || released != 1 || server.shot != nil {
			t.Fatal("expired capture not retired", w.Code, released)
		}
	})
}

func TestPermissionDismissDuringPrompt(t *testing.T) {
	started := make(chan struct{})
	done := make(chan struct{})
	var dismissed atomic.Int32
	f := newCaptureFixture(t, nil, func(b *CaptureBridge) {
		b.Permission = func(ctx context.Context) (bool, error) {
			close(started)
			select {
			case <-done:
			case <-ctx.Done():
			}
			return false, errors.New("platform unavailable")
		}
		b.DismissGuide = func() {
			if dismissed.Add(1) == 1 {
				close(done)
			}
		}
	})
	perform(t, request(t, f.Server, "POST", shotPath+"/dismiss", "{}", nil), 403)
	f.post(t, "/dismiss", `{"extra":"field"}`, 400)
	if dismissed.Load() != 0 {
		t.Fatal("dismissed without a valid request")
	}
	req := request(t, f.Server, "POST", shotPath+"/permission", "{}", f.auth)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	finished := make(chan int, 1)
	go func() {
		res, err := http.DefaultClient.Do(req.WithContext(ctx))
		if err != nil {
			finished <- 0
			return
		}
		res.Body.Close()
		finished <- res.StatusCode
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("prompt did not start")
	}
	f.post(t, "/dismiss", "{}", 200)
	if <-finished != 503 || dismissed.Load() != 1 || f.takes.Load() != 0 {
		t.Fatal("unexpected permission result")
	}
}

func TestCaptureAuthorizationAndIsolation(t *testing.T) {
	f := newCaptureFixture(t, nil, nil)
	ordinary := window(t, t.Context(), t.TempDir())
	perform(t, request(t, ordinary, "POST", shotPath, "{}", login(t, ordinary)), 503)
	perform(t, request(t, f.Server, "POST", shotPath, "{}", nil), 403)
	perform(t, request(t, f.Server, "POST", shotPath+"/permission", "{}", nil), 403)
	perform(t, request(t, f.Server, "GET", shotPath, "", f.auth), 404)
	forged := request(t, f.Server, "POST", shotPath, "{}", f.auth)
	forged.Header.Del("X-KiteHop")
	perform(t, forged, 403)
	forged = request(t, f.Server, "POST", shotPath, "{}", f.auth)
	forged.Header.Del("Cookie")
	perform(t, forged, 403)
	forged = request(t, f.Server, "POST", shotPath, "{}", f.auth)
	forged.Header.Set("Origin", "http://127.0.0.1:1")
	perform(t, forged, 403)
	// Capture belongs to a native window, never to a single chat.
	for _, suffix := range []string{"", "/with-app", "/permission", "/dismiss", "/present", "/save", "/close"} {
		path := "/api/chats/" + strings.Repeat("c", 32) + "/capture" + suffix
		perform(t, request(t, f.Server, "POST", path, "{}", f.auth), 404)
	}
	f.post(t, "?extra=true", "{}", 404)
	f.post(t, "/permission", `{"prompt":true}`, 400)
	f.post(t, "", "null", 400)
	f.post(t, "/present", "{}", 400)
	f.post(t, "/close", `{"token":""}`, 400)
	if f.takes.Load() != 0 || f.permissions.Load() != 0 {
		t.Fatal("unexpected native operation")
	}
	token := f.captureFrame(t)
	f.post(t, "", "{}", 409)
	f.post(t, "/permission", "{}", 409)
	f.post(t, "/close", tokenBody("wrong"), 409)
	f.post(t, "/present", tokenBody("wrong"), 409)
	other := newCaptureFixture(t, nil, nil)
	other.post(t, "/present", tokenBody(token), 409)
	other.post(t, "/close", tokenBody(token), 409)
	f.post(t, "/close", tokenBody(token), 200)
	f.post(t, "/present", tokenBody(token), 409)
	if f.permissions.Load() != 0 || f.shows.Load() != 0 || f.takes.Load() != 1 {
		t.Fatal("unexpected native access")
	}
	f.post(t, "/permission", "{}", 200)
	if f.permissions.Load() != 1 || f.takes.Load() != 1 {
		t.Fatal("permission and screenshot must be separate")
	}
}

func TestCaptureDisconnectAndShutdown(t *testing.T) {
	for _, mode := range []string{"explicit", "disconnect", "shutdown"} {
		t.Run(mode, func(t *testing.T) {
			f := newCaptureFixture(t, nil, nil)
			token := f.captureFrame(t)
			res := f.begin(t, token)
			f.post(t, "/present", tokenBody(token), 409)
			f.post(t, "", "{}", 409)
			f.post(t, "/close", tokenBody("stale"), 409)
			if f.restores.Load() != 0 {
				t.Fatal("stale request changed current editor")
			}
			switch mode {
			case "explicit":
				f.post(t, "/close", tokenBody(token), 200)
			case "disconnect":
				res.Body.Close()
			case "shutdown":
				f.Close()
			}
			f.waitRestore(t)
			if f.shows.Load() != 1 || f.restores.Load() != 1 {
				t.Fatal("wrong restoration count")
			}
			if mode == "explicit" {
				if _, err := io.ReadAll(res.Body); err != nil {
					t.Fatal("truncated presentation", err)
				}
				again := f.captureFrame(t)
				if again == token {
					t.Fatal("reused capture token")
				}
				f.post(t, "/close", tokenBody(token), 409)
				f.post(t, "/close", tokenBody(again), 200)
			}
		})
	}
}

func TestCaptureErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{ErrCaptureDisplay, 409, "capture_display"}, {ErrCapturePermission, 409, "capture_permission"},
		{ErrCaptureSize, 413, "capture_size"}, {errors.New("do not disclose internal errors"), 503, "capture_unavailable"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			f := newCaptureFixture(t, nil, func(b *CaptureBridge) {
				b.Take = func(context.Context, bool) (*CapturedImage, error) { return nil, tc.err }
			})
			res := f.post(t, "", "{}", tc.status)
			data, _ := io.ReadAll(res.Body)
			if strings.TrimSpace(string(data)) != fmt.Sprintf(`{"error":%q}`, tc.code) || f.permissions.Load() != 0 {
				t.Fatal("wrong error or permission prompt")
			}
			f.post(t, "", "{}", tc.status)
		})
	}
	var restored atomic.Bool
	f := newCaptureFixture(t, nil, func(b *CaptureBridge) {
		capture := b.Take
		b.Take = func(ctx context.Context, includeApp bool) (*CapturedImage, error) {
			frame, err := capture(ctx, includeApp)
			frame.Present = func(context.Context) (func(), error) { return func() { restored.Store(true) }, ErrCaptureDisplay }
			return frame, err
		}
	})
	first := f.captureFrame(t)
	f.post(t, "/present", tokenBody(first), 409)
	if !restored.Load() {
		t.Fatal("partially entered editor not restored")
	}
	f.post(t, "/close", tokenBody(f.captureFrame(t)), 200)
}

func croppedPNG(t *testing.T, width, height int) string {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func (f *captureFixture) save(t *testing.T, token, data string) *http.Request {
	t.Helper()
	r := request(t, f.Server, "POST", shotPath+"/save", data, f.auth)
	r.Header.Set("Content-Type", "image/png")
	r.Header.Set(captureHeader, token)
	return r
}

func TestCaptureSaveOnlyValidatedEdits(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "output.png")
	var prompts atomic.Int32
	f := newCaptureFixture(t, func(name string) (string, error) {
		if _, err := time.Parse("KiteHop-20060102-150405.000.png", name); err != nil {
			t.Error("unexpected filename")
		}
		if prompts.Add(1) == 1 {
			return "", nil
		}
		return dst, nil
	}, nil)
	token := f.captureFrame(t)
	data := croppedPNG(t, 10, 9)
	perform(t, f.save(t, token, data), 409)
	f.begin(t, token)
	perform(t, f.save(t, "wrong", data), 409)
	perform(t, f.save(t, token, "bad png"), 400)
	perform(t, f.save(t, token, data+"tail"), 400)
	perform(t, f.save(t, token, data[:len(data)-6]), 400)
	perform(t, f.save(t, token, croppedPNG(t, 35, 8)), 400)
	oversize := strings.Repeat("x", 2<<20)
	perform(t, f.save(t, token, oversize), 413)
	chunked := f.save(t, token, oversize)
	chunked.ContentLength = -1
	perform(t, chunked, 413)
	duplicate := f.save(t, token, data)
	duplicate.Header.Add(captureHeader, token)
	perform(t, duplicate, 400)
	if prompts.Load() != 0 {
		t.Fatal("dialog appeared for an invalid request")
	}
	for _, saved := range []bool{false, true} {
		response := perform(t, f.save(t, token, data), 200)
		b, _ := io.ReadAll(response.Body)
		if strings.TrimSpace(string(b)) != fmt.Sprintf(`{"saved":%t}`, saved) {
			t.Fatal("unexpected save response or leaked path")
		}
	}
	perform(t, f.save(t, token, croppedPNG(t, 2, 2)), 500)
	if got, err := os.ReadFile(dst); err != nil || string(got) != data {
		t.Fatal("wrong file or overwritten output", err)
	}
	f.post(t, "/close", tokenBody(token), 200)
	perform(t, f.save(t, token, data), 409)
	if prompts.Load() != 3 {
		t.Fatal(prompts.Load())
	}
}

func TestCaptureCanceledSaveNeverPublishes(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "output.png")
	entered, release := make(chan struct{}), make(chan struct{})
	f := newCaptureFixture(t, func(string) (string, error) {
		close(entered)
		select {
		case <-release:
		case <-time.After(3 * time.Second):
		}
		return dst, nil
	}, nil)
	token := f.captureFrame(t)
	stream := f.begin(t, token)
	data := croppedPNG(t, 2, 2)
	save := f.save(t, token, data)
	result := make(chan int, 1)
	go func() {
		c := http.Client{Timeout: 5 * time.Second}
		res, err := c.Do(save)
		if err != nil {
			result <- 0
			return
		}
		res.Body.Close()
		result <- res.StatusCode
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("dialog did not open")
	}
	perform(t, f.save(t, token, data), 409)
	stream.Body.Close()
	f.waitRestore(t)
	f.mu.Lock()
	if f.shot != nil && f.shot.ctx.Err() == nil {
		t.Error("restored the window before retiring its capture session")
	}
	f.mu.Unlock()
	close(release)
	if status := <-result; status != 409 {
		t.Fatal("expected expired save", status)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrote file after cancel")
	}
}
