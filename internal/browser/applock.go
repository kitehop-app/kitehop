package browser

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// AppLock is installed only on a native window. A page may request a
// preference change. Authentication and unlocking belong to the host.
type AppLock struct {
	Enabled func() bool
	Locked  func() bool
	Epoch   func() uint64
	Set     func(context.Context, bool) error
}

var (
	ErrLockBusy    = errors.New("app lock busy")
	ErrLockStorage = errors.New("app lock preference unavailable")
)

func backgroundRequest(method, path string) bool {
	switch method {
	case "GET":
		return true
	case "DELETE":
		return strings.HasPrefix(path, "/media/")
	case "POST":
		_, verb, ok := fileRoute(path)
		return path == "/capture/close" || path == "/capture/dismiss" || ok && verb == "preview"
	}
	return false
}

func (a *AppLock) setting(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		on, ok := switchChoice(w, r)
		if !ok {
			return
		}
		if a.Locked() {
			fail(w, http.StatusLocked, "lock_unavailable")
			return
		}
		if err := a.Set(r.Context(), on); err != nil {
			switch {
			case errors.Is(err, context.Canceled):
				fail(w, 409, "lock_cancelled")
			case errors.Is(err, ErrLockBusy):
				fail(w, 409, "lock_busy")
			case errors.Is(err, ErrLockStorage):
				fail(w, 500, "lock_storage")
			default:
				fail(w, 503, "lock_unavailable")
			}
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"enabled": a.Enabled()})
}
