package main

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/kitehop-app/kitehop/desktop/internal/capture"
	"github.com/kitehop-app/kitehop/desktop/internal/screenguide"
	"github.com/kitehop-app/kitehop/internal/browser"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func screenError(err error) error {
	switch {
	case errors.Is(err, errFullscreen):
		return browser.ErrCaptureFullscreen
	case errors.Is(err, capture.ErrPermission):
		return browser.ErrCapturePermission
	case errors.Is(err, capture.ErrNoDisplay):
		return browser.ErrCaptureDisplay
	case errors.Is(err, capture.ErrTooLarge):
		return browser.ErrCaptureSize
	default:
		return err
	}
}

// Only an explicit permission action can prompt or open System Settings.
// The OS may wait on the user. Never block the UI thread or follow a stale
// permission request into a different window.
func (h shotHost) requestAccess(ctx context.Context, prompt func() bool, guide func(application.Window) bool) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	_, err := h.native(ctx, func() (*capture.Frame, error) {
		if !prompt() {
			return nil, capture.ErrPermission
		}
		return nil, nil
	})
	if !errors.Is(err, capture.ErrPermission) {
		return err == nil, err
	}
	l := &shotLease{shotHost: h}
	err = l.onWindow(ctx, func(win application.Window) error {
		if !h.matches(win, true) || win.IsMinimised() || !guide(win) {
			return capture.ErrUnavailable
		}
		return nil
	})
	return false, err
}

func (w *shell) screenBridge(v *view) *browser.CaptureBridge {
	bridge := w.captureBridge(v, func() shotHost { return w.shotHost(v) }, capture.RequestPermission, func(win application.Window) bool {
		return screenguide.Open(win.NativeWindow(), zh.Load())
	})
	if w.key != nil {
		bridge.Key = w.key
	}
	return bridge
}

func (w *shell) captureBridge(v *view, host func() shotHost, prompt func() bool, open func(application.Window) bool) *browser.CaptureBridge {
	// Cancel can arrive while macOS is prompting, before the guide has
	// attached to Settings. Retire the pending request as well as the panel.
	var generation atomic.Uint64
	return &browser.CaptureBridge{
		Permission: func(ctx context.Context) (bool, error) {
			id := generation.Add(1)
			if ctx.Err() != nil || w.current.Load() != v || v.lock.Locked() {
				return false, context.Canceled
			}
			return host().requestAccess(ctx, prompt, func(win application.Window) bool {
				return generation.Load() == id && !v.lock.Locked() && open(win)
			})
		},
		DismissGuide: func() {
			id := generation.Add(1)
			h := host()
			h.dispatch(func() {
				if win := h.window(); win != nil && id == generation.Load() {
					h.dismissGuide(win)
				}
			})
		},
		Take: func(ctx context.Context, includeApp bool) (*browser.CapturedImage, error) {
			h := host()
			frame, err := h.snapshot(ctx, includeApp)
			if err != nil {
				return nil, screenError(err)
			}
			// Keep only the display geometry, never the original image, in
			// the callback retained between capture and presentation.
			display, hidden := frame.Display, frame.hidden
			var release func()
			if hidden != nil {
				release = hidden.release
			}
			return &browser.CapturedImage{
				Release: release,
				Image:   frame.Image,
				Windows: frame.Windows,
				Present: func(ctx context.Context) (func(), error) {
					restore, err := h.enter(ctx, display, hidden)
					return restore, screenError(err)
				},
			}, nil
		},
	}
}
