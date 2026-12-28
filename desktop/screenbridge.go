package main

import (
	"context"
	"errors"
	"time"

	"github.com/kitehop-app/kitehop/desktop/internal/capture"
	"github.com/kitehop-app/kitehop/internal/browser"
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

func (w *shell) screenBridge(v *view) *browser.CaptureBridge {
	return &browser.CaptureBridge{
		Permission: func(ctx context.Context) bool {
			return ctx.Err() == nil && w.current.Load() == v && capture.RequestPermission()
		},
		Take: func(ctx context.Context, includeApp bool) (*browser.CapturedImage, error) {
			h := w.shotHost(v)
			frame, err := h.snapshot(ctx, includeApp)
			if err != nil {
				return nil, screenError(err)
			}
			// Keep only the display geometry, never the original image, in
			// the callback retained between capture and presentation.
			display, hidden := frame.Display, frame.hidden
			var release func()
			if hidden != nil {
				// A frozen or suspended renderer must never strand the user.
				timer := time.AfterFunc(5*time.Second, hidden.release)
				release = func() { timer.Stop(); hidden.release() }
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
