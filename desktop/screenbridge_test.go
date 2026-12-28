package main

import (
	"context"
	"errors"
	"testing"

	"github.com/kitehop-app/kitehop/desktop/internal/capture"
	"github.com/kitehop-app/kitehop/internal/browser"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestScreenBridge(t *testing.T) {
	for native, expected := range map[error]error{
		capture.ErrPermission:  browser.ErrCapturePermission,
		capture.ErrNoDisplay:   browser.ErrCaptureDisplay,
		capture.ErrTooLarge:    browser.ErrCaptureSize,
		context.Canceled:       context.Canceled,
		capture.ErrUnavailable: capture.ErrUnavailable,
	} {
		if !errors.Is(screenError(native), expected) {
			t.Fatal(native)
		}
	}
	// Neither test is allowed to present a real system prompt.
	app := &shell{}
	v := &view{}
	b := app.screenBridge(v)
	if ok, err := b.Permission(t.Context()); ok || err == nil {
		t.Fatal("stale view")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	app.current.Store(v)
	if ok, err := b.Permission(ctx); ok || err == nil {
		t.Fatal("canceled request")
	}
}

func TestShotPermissionGuide(t *testing.T) {
	for _, state := range []string{"denied", "granted", "canceled", "minimized", "closed", "busy", "failed"} {
		t.Run(state, func(t *testing.T) {
			h, w, _ := shotFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			shown := false
			closed := make(chan struct{})
			h.closed = closed
			if state == "busy" {
				h.worker.Lock()
				defer h.worker.Unlock()
			}
			ok, err := h.requestAccess(ctx, func() bool {
				switch state {
				case "canceled":
					cancel()
				case "closed":
					close(closed)
				case "minimized":
					w.minimised = true
				}
				return state == "granted"
			}, func(win application.Window) bool {
				if win != w || shown {
					t.Fatal("wrong guide owner")
				}
				if state == "failed" {
					return false
				}
				shown = true
				return true
			})
			if (err == nil) != (state == "granted" || state == "denied") {
				t.Fatal("unexpected guide result", err)
			}
			if ok != (state == "granted") || shown != (state == "denied") || w.hides != 0 {
				t.Fatalf("granted=%v guide=%v hides=%d", ok, shown, w.hides)
			}
		})
	}
}

func TestShotClosesGuideBeforeBothCaptureModes(t *testing.T) {
	for _, include := range []bool{false, true} {
		h, w, _ := shotFixture(t)
		closed := false
		h.dismissGuide = func(win application.Window) {
			if win != w || !w.visible || closed {
				t.Fatal("guide hidden too late or for the wrong window")
			}
			closed = true
		}
		take := h.take
		h.take = func(ctx context.Context, displays []capture.Display, mode bool) (*capture.Frame, error) {
			if !closed {
				t.Error("capturing guide")
			}
			return take(ctx, displays, mode)
		}
		if _, err := h.snapshot(t.Context(), include); err != nil {
			t.Fatal(err)
		}
	}
}

func TestShotPermissionOwnership(t *testing.T) {
	h, w, _ := shotFixture(t)
	app, v := &shell{}, &view{}
	app.current.Store(v)
	var queued []func()
	hold := false
	h.dispatch = func(fn func()) {
		if hold {
			queued = append(queued, fn)
		} else {
			fn()
		}
	}
	open, closed := 0, 0
	h.dismissGuide = func(win application.Window) {
		if win != w {
			t.Fatal("wrong owner")
		}
		closed++
	}
	var bridge *browser.CaptureBridge
	cancelDuringPrompt := true
	bridge = app.captureBridge(v, func() shotHost { return h }, func() bool {
		if cancelDuringPrompt {
			bridge.DismissGuide()
		}
		return false
	}, func(win application.Window) bool { open++; return true })
	if _, err := bridge.Permission(t.Context()); err == nil || open != 0 || closed != 1 {
		t.Fatal("canceled guide opened")
	}
	cancelDuringPrompt = false
	if _, err := bridge.Permission(t.Context()); err != nil {
		t.Fatal(err)
	}
	bridge.DismissGuide()
	if open != 1 || closed != 2 {
		t.Fatal("did not dismiss open guide")
	}
	hold = true
	bridge.DismissGuide()
	hold = false
	if _, err := bridge.Permission(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(queued) != 1 {
		t.Fatal("expected a queued dismissal")
	}
	queued[0]()
	if open != 2 || closed != 2 {
		t.Fatal("late dismissal closed the replacement")
	}
}
