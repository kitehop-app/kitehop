package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const captureShortcut = "CmdOrCtrl+Shift+X"

type shortcutRegistry interface {
	Register(string, func()) error
	Unregister(string) error
}

// The shortcut belongs to the tray process, not to one chat or WebView.
// A marker opts this computer out, including after closing the window.
type captureKey struct {
	mu            sync.Mutex
	path          string
	keys          shortcutRegistry
	fire          func()
	enabled       bool
	releaseFailed bool
	active        atomic.Pointer[bool] // unique registration identity, never reused while callbacks refer to it
}

func (w *shell) startCaptureKey() {
	// Wayland can prompt for portal consent. Don't cause a system prompt
	// on startup; the in-window shortcut works independently.
	if runtime.GOOS == "linux" && (os.Getenv("WAYLAND_DISPLAY") != "" || strings.EqualFold(os.Getenv("XDG_SESSION_TYPE"), "wayland")) {
		return
	}
	w.key = newCaptureKey(w.dir, w.app.GlobalShortcut, func() {
		v := w.current.Load()
		req := revealRequest{at: time.Now(), owner: v}
		if v != nil {
			req.epoch = v.lock.Epoch()
			if v.lock.Locked() {
				w.show()
				return
			}
		}
		w.request(req)
	})
}

func newCaptureKey(dir string, keys shortcutRegistry, fire func()) *captureKey {
	k := &captureKey{path: filepath.Join(dir, "local", "capture-key-disabled"), keys: keys, fire: fire}
	if _, err := os.Lstat(k.path); errors.Is(err, os.ErrNotExist) {
		k.bind()
	}
	return k
}

func (k *captureKey) bind() {
	k.enabled = true
	id := new(bool)
	err := k.keys.Register(captureShortcut, func() {
		if k.active.Load() == id {
			k.fire()
		}
	})
	if err == nil {
		k.releaseFailed = false
		k.active.Store(id)
	}
}

func (k *captureKey) Active() bool { return k.active.Load() != nil }

// Read settings under the writer's lock, never on the UI thread.
func (k *captureKey) Status() (enabled, problem bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.enabled, k.releaseFailed || (k.enabled && !k.Active())
}

// Wails waits for the UI thread when registering a key. The UI thread
// only reads atomics and never waits for this settings writer.
func (k *captureKey) Set(on bool) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if on {
		if k.Active() {
			return nil
		}
		if info, err := os.Lstat(k.path); err == nil {
			if !info.Mode().IsRegular() {
				return errors.New("invalid shortcut preference")
			}
			if err := os.Remove(k.path); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		k.bind()
		return nil
	}
	if !k.enabled {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(k.path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(k.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		if info, e := os.Lstat(k.path); e != nil || !info.Mode().IsRegular() {
			return err
		}
	} else if err != nil {
		return err
	} else {
		_ = f.Close()
	}
	k.enabled = false
	if k.active.Swap(nil) != nil {
		// Wails removes the callback before asking the OS to release
		// the key. Keep the opt-out and report a stuck OS reservation.
		k.releaseFailed = k.keys.Unregister(captureShortcut) != nil
	}
	return nil
}
