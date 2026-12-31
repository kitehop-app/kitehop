package browser

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
)

func TestNativeAppLockRoute(t *testing.T) {
	path := "/api/app-lock"
	dir := t.TempDir()
	standalone := window(t, t.Context(), dir)
	perform(t, request(t, standalone, "GET", path, "", login(t, standalone)), 404)
	var locked, enabled atomic.Bool
	var calls atomic.Int32
	var result atomic.Pointer[error]
	bridge := &AppLock{Enabled: enabled.Load, Locked: locked.Load, Set: func(_ context.Context, on bool) error {
		calls.Add(1)
		if err := result.Load(); err != nil {
			return *err
		}
		enabled.Store(on)
		return nil
	}}
	s, err := StartDesktop(t.Context(), dir, fstest.MapFS{"index.html": {}}, nil, nil, nil, bridge, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	auth := login(t, s)
	const input = `{"enabled":true}`
	check := func(method, body string, want bool) {
		t.Helper()
		r := perform(t, request(t, s, method, path, body, auth), 200)
		var state map[string]bool
		if json.NewDecoder(r.Body).Decode(&state) != nil || len(state) != 1 || state["enabled"] != want {
			t.Fatal("unexpected app-lock state", state)
		}
	}
	check("GET", "", false)
	perform(t, request(t, s, "POST", path, input, nil), 403)
	other := request(t, s, "POST", path, input, auth)
	other.Header.Set("Origin", "http://localhost")
	perform(t, other, 403)
	for _, bad := range []string{"", "{}", `{"enabled":null}`, `{"enabled":1}`, `{"Enabled":true}`, `{"enabled":true,"enabled":false}`, input + "{}", `{"unlock":true}`} {
		perform(t, request(t, s, "POST", path, bad, auth), 400)
	}
	for _, bad := range []string{path + "?enabled=true", path + "/unlock", "/api/chats/" + strings.Repeat("a", 32) + "/app-lock"} {
		perform(t, request(t, s, "POST", bad, input, auth), 404)
	}
	if calls.Load() != 0 {
		t.Fatal("unexpected authentication attempt")
	}
	check("POST", input, true)
	locked.Store(true)
	for _, target := range []string{path, "/api/messages", "/api/capture", "/api/clipboard", "/api/capture/permission", "/api/chats/" + strings.Repeat("a", 32) + "/messages"} {
		perform(t, request(t, s, "POST", target, `{"enabled":false}`, auth), http.StatusLocked)
	}
	if calls.Load() != 1 || !enabled.Load() {
		t.Fatal("locked window changed policy")
	}
	locked.Store(false)
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{context.Canceled, 409, "lock_cancelled"},
		{ErrLockBusy, 409, "lock_busy"},
		{ErrLockStorage, 500, "lock_storage"},
		{errors.New("private native diagnostic"), 503, "lock_unavailable"},
	} {
		result.Store(&tc.err)
		resp := perform(t, request(t, s, "POST", path, `{"enabled":false}`, auth), tc.status)
		var failure map[string]string
		if json.NewDecoder(resp.Body).Decode(&failure) != nil || len(failure) != 1 || failure["error"] != tc.code {
			t.Fatal("unexpected failure", failure)
		}
		check("GET", "", true)
	}
	result.Store(nil)
	check("POST", `{"enabled":false}`, false)
}
