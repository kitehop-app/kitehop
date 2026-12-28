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
	if b.Permission(t.Context()) {
		t.Fatal("stale view")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	app.current.Store(v)
	if b.Permission(ctx) {
		t.Fatal("canceled request")
	}
}

func TestShotPermissionGuide(t *testing.T) {
	for _, state := range []string{"denied", "granted", "canceled", "minimized", "closed"} {
		t.Run(state, func(t *testing.T) {
			h, w, _ := shotFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			shown := false
			closed := make(chan struct{})
			h.closed = closed
			ok := h.requestAccess(ctx, func() bool {
				switch state {
				case "canceled":
					cancel()
				case "closed":
					close(closed)
				case "minimized":
					w.minimised = true
				}
				return state == "granted"
			}, func(win application.Window) {
				if win != w || shown {
					t.Fatal("wrong guide owner")
				}
				shown = true
			})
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
