package main

import (
	"context"
	"errors"
	"image"
	"runtime"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kitehop-app/kitehop/desktop/internal/capture"
	"github.com/wailsapp/wails/v3/pkg/application"
)

type shotWindow struct {
	application.Window
	visible, minimised, focused, fullscreen bool
	hides, shows, focuses                   int
	screen                                  *application.Screen
}

func (w *shotWindow) ordered() bool                           { return w.visible }
func (w *shotWindow) IsFullscreen() bool                      { return w.fullscreen }
func (w *shotWindow) IsVisible() bool                         { return w.visible }
func (w *shotWindow) IsMinimised() bool                       { return w.minimised }
func (w *shotWindow) IsFocused() bool                         { return w.focused }
func (w *shotWindow) Focus()                                  { w.focuses++; w.focused = true }
func (w *shotWindow) GetScreen() (*application.Screen, error) { return w.screen, nil }
func (w *shotWindow) Hide() application.Window {
	w.hides++
	w.visible = false
	w.focused = false
	return w
}
func (w *shotWindow) Show() application.Window {
	w.shows++
	w.visible = true
	return w
}

func shotFixture(t *testing.T) (shotHost, *shotWindow, capture.Display) {
	t.Helper()
	main := &application.Screen{ID: "main", Bounds: application.Rect{Width: 100, Height: 100}, PhysicalBounds: application.Rect{Width: 100, Height: 100}}
	other := &application.Screen{ID: "left", Bounds: application.Rect{X: -120, Y: -10, Width: 120, Height: 80}, PhysicalBounds: application.Rect{X: -240, Y: -20, Width: 240, Height: 160}}
	// The GTK window-specific display ID need not match the monitor ID.
	current := &application.Screen{ID: "window", Bounds: other.Bounds}
	w := &shotWindow{visible: true, focused: true, screen: current}
	want := capture.Display{ID: "left", Bounds: image.Rect(-120, -10, 0, 70), Physical: image.Rect(-240, -20, 0, 140)}
	return shotHost{
		dispatch: func(fn func()) { fn() },
		matches: func(win application.Window, shown bool) bool {
			return win.(interface{ ordered() bool }).ordered() == shown
		},
		worker:      &sync.Mutex{},
		preflight:   func() error { return nil },
		window:      func() application.Window { return w },
		screens:     func() []*application.Screen { return []*application.Screen{nil, main, {}, other} },
		prepareHide: func(application.Window) (func(), error) { return nil, nil },
		take: func(_ context.Context, displays []capture.Display, include bool) (*capture.Frame, error) {
			if w.visible != include || len(displays) != 2 || displays[0] != want || displays[1].ID != "main" {
				t.Error("wrong screen selection or window not hidden", displays)
				return nil, capture.ErrNoDisplay
			}
			return &capture.Frame{Display: displays[0]}, nil
		},
	}, w, want
}

func TestShotLifecycle(t *testing.T) {
	for _, result := range []string{"success", "permission", "canceled", "reopened", "replaced", "already-hidden", "no-monitor"} {
		t.Run(result, func(t *testing.T) {
			h, w, want := shotFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var errWant error
			var current application.Window = w
			replacement := &shotWindow{}
			h.window = func() application.Window { return current }
			called := false
			take := h.take
			h.take = func(ctx context.Context, displays []capture.Display, include bool) (*capture.Frame, error) {
				called = true
				f, err := take(ctx, displays, include)
				switch result {
				case "permission":
					return nil, capture.ErrPermission
				case "canceled":
					cancel()
				case "replaced":
					current = replacement
				case "reopened":
					w.Show()
				}
				return f, err
			}
			switch result {
			case "permission":
				errWant = capture.ErrPermission
			case "canceled", "replaced":
				errWant = context.Canceled
			case "reopened":
				errWant = capture.ErrUnavailable
			case "already-hidden":
				w.visible = false
				errWant = capture.ErrUnavailable
			case "no-monitor":
				h.screens = func() []*application.Screen { return nil }
				errWant = capture.ErrNoDisplay
			}
			f, err := h.snapshot(ctx, false)
			if !errors.Is(err, errWant) || (errWant == nil) != (f != nil) || (f != nil && f.Display != want) {
				t.Fatal(f, err)
			}
			if result == "already-hidden" || result == "no-monitor" {
				if called || w.shows != 0 || w.hides != 0 {
					t.Fatal("unexpected native action")
				}
				return
			}
			if !called || w.hides != 1 || replacement.shows != 0 || replacement.focuses != 0 {
				t.Fatal("wrong window changed")
			}
			if result == "replaced" {
				if w.shows != 0 {
					t.Fatal("resurrected old window")
				}
			} else if w.shows != 1 || !w.visible || (result != "reopened" && !w.focused) {
				t.Fatal("wrong restoration", w)
			}
		})
	}
}

func TestShotCloseCancelsCapture(t *testing.T) {
	h, w, _ := shotFixture(t)
	closed := make(chan struct{})
	h.closed = closed
	h.take = func(ctx context.Context, _ []capture.Display, _ bool) (*capture.Frame, error) {
		close(closed)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
			t.Error("capture not canceled")
			return nil, nil
		}
	}
	h.window = func() application.Window {
		select {
		case <-closed:
			return nil
		default:
			return w
		}
	}
	if f, err := h.snapshot(t.Context(), false); f != nil || !errors.Is(err, context.Canceled) || w.shows != 0 {
		t.Fatal(f, err, w.shows)
	}
}

func TestShotLateDispatch(t *testing.T) {
	h, w, _ := shotFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	queue := make(chan func(), 3)
	h.dispatch = func(fn func()) { queue <- fn }
	result := make(chan error, 1)
	go func() { _, err := h.snapshot(ctx, false); result <- err }()
	first := <-queue
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	(<-queue)() // process cleanup before the late callback
	first()
	if w.hides != 0 || w.shows != 0 {
		t.Fatal("late callback changed window")
	}
}

func TestShotEnterAndRestore(t *testing.T) {
	for _, mode := range []string{"done", "replaced", "partial-error", "canceled-during-enter", "detached"} {
		t.Run(mode, func(t *testing.T) {
			h, w, display := shotFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var current application.Window = w
			h.window = func() application.Window { return current }
			entered, restored := 0, 0
			h.present = func(win application.Window, d capture.Display) (func(), error) {
				if win != w || d != display {
					t.Fatal("wrong display")
				}
				entered++
				undo := func() { restored++ }
				if mode == "canceled-during-enter" {
					cancel()
				}
				if mode == "partial-error" {
					return undo, capture.ErrUnavailable
				}
				return undo, nil
			}
			if mode == "detached" {
				display.ID = "gone"
			}
			restore, err := h.enter(ctx, display, nil)
			cancel()
			switch mode {
			case "detached":
				if restore != nil || !errors.Is(err, capture.ErrNoDisplay) || entered != 0 {
					t.Fatal(err, entered)
				}
			case "partial-error", "canceled-during-enter":
				if restore != nil || err == nil || restored != 1 {
					t.Fatal(err, restored)
				}
			default:
				if err != nil || restore == nil || restored != 0 || entered != 1 {
					t.Fatal(err, entered, restored)
				}
				want := 1
				if mode == "replaced" {
					current = &shotWindow{}
					want = 0
				}
				restore()
				restore()
				if restored != want {
					t.Fatal(restored)
				}
			}
		})
	}
}

func TestFullscreenCaptureLeavesWindowIntact(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows preserves native placement")
	}
	h, w, screen := shotFixture(t)
	w.fullscreen = true
	if _, err := h.snapshot(t.Context(), false); !errors.Is(err, errFullscreen) || w.hides != 0 || w.shows != 0 || !w.visible {
		t.Fatal("fullscreen window changed", err)
	}
	if _, err := h.enter(t.Context(), screen, nil); !errors.Is(err, errFullscreen) {
		t.Fatal("fullscreen state changed after capturing", err)
	}
}

// Wails occlusion can lag both orderOut and orderFront.
type occludedShotWindow struct {
	*shotWindow
	occluded bool
}

func (w *occludedShotWindow) IsVisible() bool { return !w.occluded }

func TestShotWindowOrder(t *testing.T) {
	h, w, display := shotFixture(t)
	win := &occludedShotWindow{shotWindow: w}
	h.window = func() application.Window { return win }
	if f, err := h.snapshot(t.Context(), false); err != nil || f == nil || !w.visible || w.shows != 1 || !w.focused {
		t.Fatal("stale visible state prevented capture or restoration", err, w)
	}
	win.occluded = true
	h.present = func(application.Window, capture.Display) (func(), error) { return func() {}, nil }
	restore, err := h.enter(t.Context(), display, nil)
	if err != nil {
		t.Fatal("stale hidden state prevented presentation", err)
	}
	restore()
	h.take = func(context.Context, []capture.Display, bool) (*capture.Frame, error) {
		w.Show() // Reopened manually while occlusion still reports hidden.
		return &capture.Frame{}, nil
	}
	if f, err := h.snapshot(t.Context(), false); !errors.Is(err, capture.ErrUnavailable) || f != nil || w.hides != 2 || w.shows != 2 || w.focuses != 1 {
		t.Fatal("reopened window was shown or focused again", err, w)
	}
	h.take = func(context.Context, []capture.Display, bool) (*capture.Frame, error) {
		w.minimised = true
		return &capture.Frame{}, nil
	}
	if f, err := h.snapshot(t.Context(), false); !errors.Is(err, capture.ErrUnavailable) || f != nil || w.hides != 3 || w.shows != 2 {
		t.Fatal("minimised window was restored", err, w)
	}
}

func TestShotPermissionBeforeHide(t *testing.T) {
	h, w, _ := shotFixture(t)
	h.preflight = func() error { return capture.ErrPermission }
	if f, err := h.snapshot(t.Context(), false); !errors.Is(err, capture.ErrPermission) || f != nil || w.hides != 0 || w.shows != 0 {
		t.Fatal("window changed before permission was granted", err, w)
	}
}

func TestShotStoppedBeforePreflight(t *testing.T) {
	for _, mode := range []string{"canceled", "closed"} {
		t.Run(mode, func(t *testing.T) {
			h, w, _ := shotFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if mode == "closed" {
				closed := make(chan struct{})
				close(closed)
				h.closed = closed
			} else {
				cancel()
			}
			h.preflight = func() error {
				t.Error("preflight started after cancellation")
				return nil
			}
			// Cancellation must take precedence even while another call is busy.
			h.worker.Lock()
			_, err := h.snapshot(ctx, false)
			h.worker.Unlock()
			if !errors.Is(err, context.Canceled) {
				t.Fatal("reported a busy worker instead of cancellation", err)
			}
			if f, err := h.snapshot(ctx, false); f != nil || !errors.Is(err, context.Canceled) || w.hides != 0 {
				t.Fatal("stopped request changed window", err, w)
			}
			next, _, _ := shotFixture(t)
			next.worker = h.worker
			if f, err := next.snapshot(t.Context(), false); err != nil || f == nil {
				t.Fatal("stopped request blocked an immediate retry", err)
			}
		})
	}
}

func TestShotCanceledNativeResult(t *testing.T) {
	for _, mode := range []string{"cancel", "close"} {
		t.Run(mode, func(t *testing.T) {
			h, _, _ := shotFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			closed := make(chan struct{})
			h.closed = closed
			f, err := h.native(ctx, func() (*capture.Frame, error) {
				if mode == "cancel" {
					cancel()
				} else {
					close(closed)
				}
				return &capture.Frame{}, nil
			})
			if f != nil || !errors.Is(err, context.Canceled) {
				t.Fatal("canceled call delivered a frame", f, err)
			}
		})
	}
}

func TestShotBlockedNativeCall(t *testing.T) {
	for _, mode := range []string{"cancel", "timeout", "closed", "preflight", "preflight-timeout"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h, w, _ := shotFixture(t)
				next, fresh, _ := shotFixture(t)
				next.worker = h.worker
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				closed, resume := make(chan struct{}), make(chan struct{})
				unblock := sync.OnceFunc(func() { close(resume) })
				defer unblock()
				h.closed = closed
				var cleanup func()
				var current application.Window = w
				h.window = func() application.Window { return current }
				h.dispatch = func(fn func()) {
					select {
					case <-closed:
						cleanup = fn
					default:
						fn()
					}
				}
				timeout := mode == "timeout" || mode == "preflight-timeout"
				block := func() {
					if mode == "closed" {
						close(closed)
					} else if !timeout {
						cancel()
					}
					<-resume
				}
				preflight := mode == "preflight" || mode == "preflight-timeout"
				if preflight {
					h.preflight = func() error { block(); return nil }
				} else {
					h.take = func(context.Context, []capture.Display, bool) (*capture.Frame, error) {
						block()
						return &capture.Frame{}, nil
					}
				}
				want := context.Canceled
				if timeout {
					want = context.DeadlineExceeded
				}
				if f, err := h.snapshot(ctx, false); f != nil || !errors.Is(err, want) {
					t.Fatal("capture did not stop", err)
				}
				if mode == "closed" {
					if cleanup == nil {
						t.Fatal("missing queued cleanup")
					}
					current = fresh
					fresh.visible = false
					cleanup()
					if w.shows != 0 || w.focuses != 0 || fresh.visible || fresh.shows != 0 || fresh.focuses != 0 {
						t.Fatal("closed or replacement window changed", w, fresh)
					}
					fresh.visible = true
				} else if !w.visible || preflight && w.hides != 0 || !preflight && w.shows != 1 {
					t.Fatal("incorrect window restoration", w)
				}
				if f, err := next.snapshot(t.Context(), false); f != nil || !errors.Is(err, capture.ErrUnavailable) || fresh.hides != 0 {
					t.Fatal("retried during a blocked call", err)
				}
				unblock()
				synctest.Wait()
				if f, err := next.snapshot(t.Context(), false); err != nil || f == nil || fresh.shows != 1 {
					t.Fatal("retry failed after native return", err)
				}
			})
		})
	}
}

func TestCaptureVisibilityIsPerRequest(t *testing.T) {
	h, w, display := shotFixture(t)
	h.holdHidden = true
	preparations, restores := 0, 0
	h.prepareHide = func(application.Window) (func(), error) {
		if !w.visible {
			t.Fatal("effects suppressed after hide")
		}
		preparations++
		return func() { restores++ }, nil
	}
	h.present = func(win application.Window, d capture.Display) (func(), error) {
		if win != w || !w.visible || d != display {
			t.Fatal("wrong editor target")
		}
		return func() {}, nil
	}
	for _, include := range []bool{false, true, false} {
		start := w.hides
		s, err := h.snapshot(t.Context(), include)
		if err != nil {
			t.Fatal(err)
		}
		if w.visible != include || (s.hidden == nil) != include || w.shows != start {
			t.Fatalf("unexpected intermediate window, include=%v: %+v", include, w)
		}
		if include && preparations != start {
			t.Fatal("changed the visible window")
		}
		if !include && (w.hides != start+1 || preparations != start+1 || restores != start) {
			t.Fatal("did not hold hidden window")
		}
		end, err := h.enter(t.Context(), display, s.hidden)
		if err != nil {
			t.Fatal(err)
		}
		end()
		if s.hidden != nil {
			s.hidden.release()
		}
		if !w.visible || w.shows != w.hides || restores != preparations {
			t.Fatal("unbalanced window state")
		}
	}
	if w.hides != 2 || w.shows != 2 || w.focuses != 2 {
		t.Fatal("unexpected animation or focus changes")
	}
}

func TestCaptureAbandonedBeforePresentation(t *testing.T) {
	for _, mode := range []string{"effects", "failed", "abandon", "reopen", "replacement", "minimise", "hidden-include"} {
		t.Run(mode, func(t *testing.T) {
			h, w, d := shotFixture(t)
			h.holdHidden = true
			restores := 0
			h.prepareHide = func(application.Window) (func(), error) {
				if mode == "effects" {
					return nil, capture.ErrUnavailable
				}
				return func() { restores++ }, nil
			}
			h.present = func(application.Window, capture.Display) (func(), error) {
				t.Fatal("entered editor after invalidation")
				return nil, nil
			}
			if mode == "failed" || mode == "hidden-include" {
				h.take = func(context.Context, []capture.Display, bool) (*capture.Frame, error) {
					if mode == "failed" {
						return nil, capture.ErrUnavailable
					}
					w.Hide()
					return &capture.Frame{Display: d}, nil
				}
			}
			var current application.Window = w
			h.window = func() application.Window { return current }
			s, err := h.snapshot(t.Context(), mode == "hidden-include")
			switch mode {
			case "effects", "failed", "hidden-include":
				if !errors.Is(err, capture.ErrUnavailable) || s != nil {
					t.Fatal(err)
				}
				if mode == "failed" {
					if !w.visible || restores != 1 || w.shows != 1 {
						t.Fatal("not restored after native failure")
					}
				} else if w.shows != 0 || restores != 0 {
					t.Fatal("unexpected restoration")
				}
				return
			}
			if err != nil || s.hidden == nil || w.visible {
				t.Fatal("missing handoff", err)
			}
			fresh := &shotWindow{}
			switch mode {
			case "abandon":
				s.hidden.release()
			case "reopen":
				w.Show()
			case "replacement":
				current = fresh
			case "minimise":
				w.minimised = true
			}
			if _, err := h.enter(t.Context(), d, s.hidden); err == nil {
				t.Fatal("accepted a stale screenshot")
			}
			s.hidden.release()
			if mode == "replacement" {
				if fresh.shows != 0 || w.shows != 0 || restores != 0 {
					t.Fatal("touched a replacement")
				}
			} else if restores != 1 || mode == "minimise" && w.shows != 0 || mode != "minimise" && w.shows != 1 {
				t.Fatal("wrong restoration", w, restores)
			}
		})
	}
}
