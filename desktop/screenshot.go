package main

import (
	"context"
	"errors"
	"image"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/kitehop-app/kitehop/desktop/internal/capture"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// A capture runs on a request worker. Window operations run only on the
// main thread, scoped to both the original view and the native window object.
var errFullscreen = errors.New("exit fullscreen before capture")

type shotHost struct {
	dispatch func(func())
	window   func() application.Window
	screens  func() []*application.Screen
	closed   <-chan struct{}
	settle   time.Duration
	take     func(context.Context, []capture.Display) (*capture.Frame, error)
	present  func(application.Window, capture.Display) (func(), error)
}

func (w *shell) shotHost(v *view) shotHost {
	return shotHost{
		dispatch: application.InvokeAsync,
		window: func() application.Window {
			win, ok := w.app.Window.GetByName(mainWindow)
			if !ok || w.current.Load() != v {
				return nil
			}
			return win
		},
		screens: w.app.Screen.GetAll,
		closed:  v.closed,
		settle:  90 * time.Millisecond,
		take:    capture.Take,
		present: presentOnDisplay,
	}
}

func (w *shell) screenshot(ctx context.Context, v *view) (*capture.Frame, error) {
	return w.shotHost(v).snapshot(ctx)
}

// After a successful handoff the editor, not the HTTP request, owns restore.
// Call it on every editor exit, including navigation and transport failure.
func (w *shell) presentCapture(ctx context.Context, v *view, screen capture.Display) (restore func(), err error) {
	return w.shotHost(v).enter(ctx, screen)
}

func shotDisplays(all []*application.Screen, current *application.Screen) []capture.Display {
	rect := func(r application.Rect) image.Rectangle {
		return image.Rect(r.X, r.Y, r.X+r.Width, r.Y+r.Height)
	}
	out := make([]capture.Display, 0, len(all))
	first := -1
	for _, s := range all {
		if s == nil || s.Bounds.Width <= 0 || s.Bounds.Height <= 0 || s.PhysicalBounds.Width <= 0 || s.PhysicalBounds.Height <= 0 {
			continue
		}
		// Some GTK backends use a window ID in GetScreen. Geometry is
		// authoritative there, while the manager supplies stable display IDs.
		if current != nil && s.Bounds == current.Bounds && (first < 0 || s.ID == current.ID) {
			first = len(out)
		}
		out = append(out, capture.Display{ID: s.ID, Bounds: rect(s.Bounds), Physical: rect(s.PhysicalBounds)})
	}
	if first > 0 {
		out[0], out[first] = out[first], out[0]
	}
	return out
}

// All three mutable fields are main-thread-only. A canceled request may
// return before a queued callback runs, or while a hide is in progress.
type shotLease struct {
	shotHost
	owner    application.Window
	undo     func()
	released bool
}

func (l *shotLease) onWindow(ctx context.Context, fn func(application.Window) error) error {
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	result := make(chan error, 1)
	l.dispatch(func() {
		if wait.Err() != nil || l.released {
			return
		}
		win := l.window()
		if win == nil || (l.owner != nil && win != l.owner) {
			result <- context.Canceled
			return
		}
		l.owner = win
		err := fn(win)
		if l.released {
			l.restore()
		}
		result <- err
	})
	select {
	case <-wait.Done():
		return wait.Err()
	case <-l.closed:
		return context.Canceled
	case err := <-result:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
}

func (l *shotLease) restore() {
	l.released = true
	undo := l.undo
	l.undo = nil
	if undo != nil && l.window() == l.owner {
		undo()
	}
}

func (l *shotLease) release() {
	// Cleanup must survive request cancellation. A dropped shutdown callback
	// must not keep a request or a closing native window waiting.
	l.dispatch(l.restore)
}

func (h shotHost) snapshot(ctx context.Context) (*capture.Frame, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-h.closed:
			cancel()
		case <-ctx.Done():
		}
	}()
	l := &shotLease{shotHost: h}
	defer l.release()
	var displays []capture.Display
	err := l.onWindow(ctx, func(win application.Window) error {
		if !win.IsVisible() || win.IsMinimised() {
			return capture.ErrUnavailable
		}
		// Hiding a fullscreen Space or GTK surface can asynchronously
		// move the user to another desktop and invalidate its geometry.
		if runtime.GOOS != "windows" && win.IsFullscreen() {
			return errFullscreen
		}
		current, _ := win.GetScreen()
		displays = shotDisplays(h.screens(), current)
		if len(displays) == 0 {
			return capture.ErrNoDisplay
		}
		focused := win.IsFocused()
		l.undo = func() {
			if win.IsVisible() || win.IsMinimised() {
				return
			}
			win.Show()
			if focused {
				win.Focus()
			}
		}
		win.Hide()
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Let the compositor remove the surface without blocking the UI loop.
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(h.settle):
	}
	hidden := func(win application.Window) error {
		if win.IsVisible() || win.IsMinimised() {
			return capture.ErrUnavailable
		}
		return nil
	}
	if err := l.onWindow(ctx, hidden); err != nil {
		return nil, err
	}
	f, err := h.take(ctx, displays)
	if err != nil {
		return nil, err
	}
	// A tray reopen or a close/reopen during capture invalidates the frame.
	if err := l.onWindow(ctx, func(win application.Window) error {
		err := hidden(win)
		l.restore()
		return err
	}); err != nil {
		return nil, err
	}
	return f, nil
}

func (h shotHost) enter(ctx context.Context, screen capture.Display) (func(), error) {
	l := &shotLease{shotHost: h}
	err := l.onWindow(ctx, func(win application.Window) error {
		if !win.IsVisible() || win.IsMinimised() {
			return capture.ErrUnavailable
		}
		if runtime.GOOS != "windows" && win.IsFullscreen() {
			return errFullscreen
		}
		if !slices.Contains(shotDisplays(h.screens(), nil), screen) {
			return capture.ErrNoDisplay
		}
		var err error
		l.undo, err = h.present(win, screen)
		return err
	})
	if err != nil {
		l.release()
		return nil, err
	}
	return sync.OnceFunc(l.release), nil
}
