package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type keyRegistry struct {
	fn     func()
	reject bool
	stuck  bool
}

func (m *keyRegistry) Register(key string, fn func()) error {
	if key != "CmdOrCtrl+Shift+X" || m.reject || m.fn != nil {
		return errors.New("unavailable")
	}
	m.fn = fn
	return nil
}
func (m *keyRegistry) Unregister(key string) error {
	if key != captureShortcut || m.fn == nil {
		return errors.New("missing")
	}
	m.fn = nil
	if m.stuck {
		return errors.New("OS failed to release")
	}
	return nil
}

func TestCaptureKeyLifecycle(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "local"), 0700); err != nil {
		t.Fatal(err)
	}
	keys := new(keyRegistry)
	calls := 0
	open := func() *captureKey { return newCaptureKey(dir, keys, func() { calls++ }) }
	k := open()
	if !k.enabled || !k.Active() || keys.fn == nil || calls != 0 {
		t.Fatal("not bound on first launch")
	}
	delayed := keys.fn
	delayed()
	if err := k.Set(false); err != nil {
		t.Fatal(err)
	}
	delayed()
	if calls != 1 || k.Active() || keys.fn != nil {
		t.Fatal("disabled key fired")
	}
	k = open()
	if k.enabled || k.Active() || keys.fn != nil {
		t.Fatal("restart forgot opt out")
	}
	keys.reject = true
	if err := k.Set(true); err != nil || !k.enabled || k.Active() {
		t.Fatal("conflict must be visible")
	}
	if err := k.Set(false); err != nil {
		t.Fatal(err)
	}
	keys.reject = false
	if err := k.Set(true); err != nil || !k.Active() {
		t.Fatal("could not re-enable")
	}
	keys.fn()
	if calls != 2 {
		t.Fatal("callback lost")
	}
}

func TestCaptureKeyCannotOverwriteUnexpectedPreference(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "local", "capture-key-disabled")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	keys := new(keyRegistry)
	k := newCaptureKey(dir, keys, func() { t.Fatal("unexpected shortcut") })
	if k.Set(true) == nil || k.Active() || keys.fn != nil {
		t.Fatal("unsafe preference enabled key")
	}
}

func TestScreenshotRequestNeverMovesToNextWindow(t *testing.T) {
	w := &shell{requests: make(chan revealRequest, 1)}
	v := &view{}
	w.current.Store(v)
	w.request(revealRequest{owner: v})
	w.request(revealRequest{owner: v})
	w.current.Store(&view{})
	if len(w.requests) != 1 || w.reveal(t.Context(), <-w.requests) != nil {
		t.Fatal("stale request was not dropped")
	}
}

func TestActivationIndependentOfShortcut(t *testing.T) {
	w := &shell{requests: make(chan revealRequest, 1), activations: make(chan struct{}, 1)}
	old, current := &view{}, &view{}
	w.request(revealRequest{owner: old})
	w.show()
	w.show()
	w.request(revealRequest{owner: current})
	if len(w.activations) != 1 || len(w.requests) != 1 || (<-w.requests).owner != current {
		t.Fatal("one request displaced the other")
	}
}

func TestShortcutReleaseFailureAndDelayedCallback(t *testing.T) {
	keys := &keyRegistry{stuck: true}
	calls := 0
	k := newCaptureKey(t.TempDir(), keys, func() { calls++ })
	old := keys.fn
	if err := k.Set(false); err != nil {
		t.Fatal(err)
	}
	if on, problem := k.Status(); on || !problem || k.Active() {
		t.Fatal("missing OS release error")
	}
	if err := k.Set(true); err != nil {
		t.Fatal(err)
	}
	old()
	keys.fn()
	if calls != 1 {
		t.Fatal("stale callback fired after re-enable")
	}
	if err := os.WriteFile(k.path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	keys.stuck = false
	if err := k.Set(false); err != nil || k.Active() {
		t.Fatal("existing opt-out did not disable the key")
	}
}
