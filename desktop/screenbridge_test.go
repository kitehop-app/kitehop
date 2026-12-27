package main

import (
	"context"
	"errors"
	"testing"

	"github.com/kitehop-app/kitehop/desktop/internal/capture"
	"github.com/kitehop-app/kitehop/internal/browser"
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
