package browser

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type testShotKey struct{ enabled bool }

func (k *testShotKey) Active() bool         { return k.enabled }
func (k *testShotKey) Status() (bool, bool) { return k.enabled, false }
func (k *testShotKey) Set(on bool) error    { k.enabled = on; return nil }

func TestCaptureKeyFreshAndSingleUse(t *testing.T) {
	key := &testShotKey{true}
	f := newCaptureFixture(t, nil, func(b *CaptureBridge) { b.Key = key })
	take := func() int64 {
		res := f.post(t, "/shortcut", "{}", 200)
		defer res.Body.Close()
		var got struct{ At int64 }
		if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		return got.At
	}
	if take() != 0 || f.RequestScreenshot(time.Now().Add(-4*time.Second)) {
		t.Fatal("stale trigger")
	}
	at := time.Now()
	if !f.RequestScreenshot(at) || f.RequestScreenshot(at) || take() != at.UnixMilli() || take() != 0 {
		t.Fatal("must consume only once")
	}
	s := f.reserveCapture()
	if s == nil || f.RequestScreenshot(time.Now().Add(-time.Second)) {
		t.Fatal("editor interrupted")
	}
	f.releaseCapture(s)
	if f.takes.Load() != 0 {
		t.Fatal("a queued key must not capture without the UI")
	}
}

func TestCaptureKeyRequiresNativeDesktopScope(t *testing.T) {
	key := &testShotKey{true}
	f := newCaptureFixture(t, nil, func(b *CaptureBridge) { b.Key = key })
	control := func(method, path, payload string, auth *credentials, code int) {
		res := perform(t, request(t, f.Server, method, "/api/"+path, payload, auth), code)
		res.Body.Close()
	}
	control("GET", "capture-key", "", f.auth, 200)
	control("POST", "capture-key", `{"enabled":false}`, nil, 403)
	control("POST", "capture-key", `{"enabled":true,"enabled":false}`, f.auth, 400)
	control("POST", "chats/"+strings.Repeat("b", 32)+"/capture-key", `{"enabled":false}`, f.auth, 404)
	if !key.enabled || !f.RequestScreenshot(time.Now()) {
		t.Fatal("unexpected write")
	}
	control("POST", "capture-key", `{"enabled":false}`, f.auth, http.StatusOK)
	if key.enabled || f.takeKey() != 0 {
		t.Fatal("disabled key still pending")
	}
}

func TestCaptureKeyDropsWhileBusyAndOnExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Server{lifetime: t.Context(), capture: &CaptureBridge{Key: &testShotKey{true}}}
		s.saving.Store(true)
		if s.RequestScreenshot(time.Now()) {
			t.Fatal("save interrupted")
		}
		s.saving.Store(false)
		if !s.RequestScreenshot(time.Now()) {
			t.Fatal("initial key lost")
		}
		time.Sleep(3 * time.Second)
		if s.takeKey() != 0 {
			t.Fatal("stale key fired")
		}
		s.shot = &captureSession{}
		if s.RequestScreenshot(time.Now()) {
			t.Fatal("another screenshot already active")
		}
	})
}

func TestShortcutExpiresOnRelock(t *testing.T) {
	var epoch uint64
	s := &Server{lifetime: t.Context(), capture: &CaptureBridge{Key: &testShotKey{true}},
		appLock: &AppLock{Locked: func() bool { return false }, Epoch: func() uint64 { return epoch }}}
	if !s.RequestScreenshot(time.Now()) {
		t.Fatal("gesture not recorded")
	}
	epoch++
	if s.takeKey() != 0 {
		t.Fatal("gesture survived a lock and unlock")
	}
}
