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
	dispatch     func(func())
	window       func() application.Window
	matches      func(application.Window, bool) bool
	worker       *sync.Mutex
	preflight    func() error
	screens      func() []*application.Screen
	closed       <-chan struct{}
	settle       time.Duration
	take         func(context.Context, []capture.Display, bool) (*capture.Frame, error)
	dismissGuide func(application.Window)
	prepareHide  func(application.Window) (func(), error)
	holdHidden   bool
	present      func(application.Window, capture.Display) (func(), error)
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
		matches: func(win application.Window, shown bool) bool {
			return !v.lock.Locked() && shotWindowMatches(win, shown)
		},
		worker:       &w.shotWorker,
		preflight:    capture.Preflight,
		closed:       v.closed,
		settle:       90 * time.Millisecond,
		take:         capture.Take,
		dismissGuide: dismissScreenGuide,
		prepareHide:  prepareCaptureHide,
		holdHidden:   runtime.GOOS == "windows",
		present:      presentOnDisplay,
	}
}

// On Windows the hidden window is handed to the editor without flashing
// the conversation between the screen grab and fullscreen presentation.
type snapshot struct {
	*capture.Frame
	hidden *shotLease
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

// Check both signals synchronously before reserving the shared native worker.
// A closed view must not delay a new window's first screenshot.
func (h shotHost) stopped(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-h.closed:
		return context.Canceled
	default:
		return nil
	}
}

// A system call may outlive cancellation. Only the request owns the window
// lease. A late worker can neither touch it nor overlap a retry in a new view.
func (h shotHost) native(ctx context.Context, call func() (*capture.Frame, error)) (*capture.Frame, error) {
	if err := h.stopped(ctx); err != nil {
		return nil, err
	}
	if !h.worker.TryLock() {
		return nil, capture.ErrUnavailable
	}
	type result struct {
		frame *capture.Frame
		err   error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		if r.err = h.stopped(ctx); r.err == nil {
			r.frame, r.err = call()
		}
		h.worker.Unlock()
		done <- r
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-h.closed:
		return nil, context.Canceled
	case r := <-done:
		if err := h.stopped(ctx); err != nil {
			return nil, err
		}
		return r.frame, r.err
	}
}

func (h shotHost) snapshot(ctx context.Context, includeApp bool) (*snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if _, err := h.native(ctx, func() (*capture.Frame, error) {
		return nil, h.preflight()
	}); err != nil {
		return nil, err
	}
	l := &shotLease{shotHost: h}
	transfer := false
	defer func() {
		if !transfer {
			l.release()
		}
	}()
	var displays []capture.Display
	err := l.onWindow(ctx, func(win application.Window) error {
		if !h.matches(win, true) || win.IsMinimised() {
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
		if h.dismissGuide != nil {
			h.dismissGuide(win)
		}
		if includeApp {
			return nil
		}
		restoreEffects, err := h.prepareHide(win)
		if err != nil {
			return err
		}
		focused := win.IsFocused()
		l.undo = func() {
			if restoreEffects != nil {
				defer restoreEffects()
			}
			if !h.matches(win, false) || win.IsMinimised() {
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
	// DWM synchronizes the Windows read in capture.Take. Other compositors
	// need time to unmap the hidden surface off the UI thread.
	if !includeApp && !h.holdHidden && h.settle > 0 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-h.closed:
			return nil, context.Canceled
		case <-time.After(h.settle):
		}
	}
	validate := func(win application.Window) error {
		if !h.matches(win, includeApp) || win.IsMinimised() {
			return capture.ErrUnavailable
		}
		return nil
	}
	if err := l.onWindow(ctx, validate); err != nil {
		return nil, err
	}
	f, err := h.native(ctx, func() (*capture.Frame, error) {
		return h.take(ctx, displays, includeApp)
	})
	if err != nil {
		return nil, err
	}
	// A tray reopen or a close/reopen during capture invalidates the frame.
	if err := l.onWindow(ctx, validate); err != nil {
		return nil, err
	}
	if f == nil {
		return nil, capture.ErrUnavailable
	}
	shot := &snapshot{Frame: f}
	if !includeApp && h.holdHidden {
		shot.hidden = l
		transfer = true
	}
	return shot, nil
}

func (h shotHost) enter(ctx context.Context, screen capture.Display, hidden *shotLease) (func(), error) {
	l := &shotLease{shotHost: h}
	err := l.onWindow(ctx, func(win application.Window) error {
		if hidden != nil {
			if hidden.released || hidden.owner != win || !h.matches(win, false) || win.IsMinimised() {
				return capture.ErrUnavailable
			}
			hidden.restore()
		}
		if !h.matches(win, true) || win.IsMinimised() {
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
