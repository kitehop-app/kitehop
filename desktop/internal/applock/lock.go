// Package applock protects the native Mac window, independently of sync.
package applock

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"unsafe"

	"github.com/kitehop-app/kitehop/internal/browser"
)

type Preference struct {
	path    string
	enabled atomic.Bool
}

func Open(dir string) *Preference {
	if !supported {
		return nil
	}
	return load(filepath.Join(dir, "local", "app-lock-enabled"))
}

func load(path string) *Preference {
	p := &Preference{path: path}
	// Presence is the whole preference. Unreadable or malformed markers
	// must never turn a protected window into an unprotected one.
	_, err := os.Lstat(path)
	p.enabled.Store(!errors.Is(err, os.ErrNotExist))
	return p
}

func (p *Preference) Enabled() bool { return p != nil && p.enabled.Load() }

// Only called after a successful, current owner-authentication reply.
func (p *Preference) save(on bool) error {
	if on {
		f, err := os.OpenFile(p.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return browser.ErrLockStorage
		}
		// A zero-length marker is committed at creation; no payload to flush.
		_ = f.Close()
	} else {
		info, err := os.Lstat(p.path)
		if err != nil || !info.Mode().IsRegular() || os.Remove(p.path) != nil {
			return browser.ErrLockStorage
		}
	}
	p.enabled.Store(on)
	return nil
}

// A Window belongs to one native view, not to the tray or the next view.
type Window struct {
	p      *Preference
	locked atomic.Bool
	epoch  atomic.Uint64
}

func (p *Preference) Window() *Window {
	if p == nil {
		return nil
	}
	w := &Window{p: p}
	w.locked.Store(p.Enabled())
	return w
}

func (w *Window) Epoch() uint64 {
	if w == nil {
		return 0
	}
	return w.epoch.Load()
}

func (w *Window) Locked() bool { return w != nil && w.locked.Load() }

// A save panel must recheck the live owner on the AppKit thread immediately
// before presentation. A lock retires even a selection that arrives after a
// subsequent unlock. No path crosses the browser boundary.
func (w *Window) Choose(closed <-chan struct{}, dispatch func(func()), owner func() unsafe.Pointer, name string) string {
	return w.choose(closed, dispatch, owner, name, savePanel)
}

func (w *Window) choose(closed <-chan struct{}, dispatch func(func()), owner func() unsafe.Pointer, name string, show func(unsafe.Pointer, string, func(string))) string {
	epoch := w.epoch.Load()
	valid := func() bool {
		select {
		case <-closed:
			return false
		default:
			return !w.Locked() && w.epoch.Load() == epoch
		}
	}
	if !valid() {
		return ""
	}
	done := make(chan string, 1)
	dispatch(func() {
		win := owner()
		if win == nil || !valid() {
			done <- ""
			return
		}
		show(win, name, func(path string) {
			if owner() != win {
				path = ""
			}
			done <- path
		})
	})
	select {
	case path := <-done:
		if valid() {
			return path
		}
	case <-closed:
	}
	return ""
}

var errUnavailable = errors.New("authentication unavailable")

// A prompt runs asynchronously. Its result and cancellation are serialized
// with app/window notifications on the main thread. Only the HTTP worker waits.
type prompt func(on bool, complete func(error) bool) func()

func (w *Window) Bridge(dispatch func(func()), owner func() unsafe.Pointer, chinese func() bool) *browser.AppLock {
	if w == nil {
		return nil
	}
	return &browser.AppLock{
		Enabled: w.p.Enabled,
		Locked:  w.Locked,
		Epoch:   w.Epoch,
		Set: func(ctx context.Context, on bool) error {
			return w.set(ctx, on, dispatch, func() bool { return owner() != nil }, func(on bool, complete func(error) bool) func() {
				return change(owner, on, chinese(), complete)
			})
		},
	}
}

func (w *Window) set(ctx context.Context, on bool, dispatch func(func()), current func() bool, ask prompt) error {
	done := make(chan error, 1)
	var cancel func() // main thread only
	valid := func() bool { return ctx.Err() == nil && !w.Locked() && current() }
	dispatch(func() {
		if !valid() {
			done <- context.Canceled
			return
		}
		if on == w.p.Enabled() {
			done <- nil
			return
		}
		cancel = ask(on, func(err error) bool {
			if !valid() {
				err = context.Canceled
			}
			if err == nil {
				err = w.p.save(on)
			}
			done <- err
			return err == nil
		})
	})
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		dispatch(func() {
			if cancel != nil {
				cancel()
			}
		})
		return ctx.Err()
	}
}
