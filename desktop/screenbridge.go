package main

import (
	"context"
	"errors"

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
		Take: func(ctx context.Context) (*browser.CapturedImage, error) {
			frame, err := w.screenshot(ctx, v)
			if err != nil {
				return nil, screenError(err)
			}
			// Keep only the display geometry, never the original image, in
			// the callback retained between capture and presentation.
			display := frame.Display
			return &browser.CapturedImage{
				Image:   frame.Image,
				Windows: frame.Windows,
				Present: func(ctx context.Context) (func(), error) {
					restore, err := w.presentCapture(ctx, v, display)
					return restore, screenError(err)
				},
			}, nil
		},
	}
}
