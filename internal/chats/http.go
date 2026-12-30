package chats

import (
	"context"
	"encoding/json"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/pair"
)

func jsonHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
}

func fail(w http.ResponseWriter, code string) {
	jsonHeaders(w)
	status := http.StatusConflict
	switch code {
	case "storage":
		status = http.StatusInternalServerError
	case "input", "name":
		status = http.StatusBadRequest
	case "not_found":
		status = http.StatusNotFound
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(api.Result{Error: code})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("KiteHop-Chats", "1")
	p := r.URL.Path
	// No aliases or ServeMux redirects across scope boundaries.
	if !strings.HasPrefix(p, "/") || path.Clean(p) != p || r.URL.EscapedPath() != p || strings.Contains(p, "\\") {
		fail(w, "input")
		return
	}
	id := ""
	if rest, ok := strings.CutPrefix(p, "/chats/"); ok {
		var suffix string
		id, suffix, _ = strings.Cut(rest, "/")
		if !validID(id) || suffix == "stop" || strings.HasPrefix(suffix, "clipboard-") || suffix == "chats" || strings.HasPrefix(suffix, "chats/") {
			fail(w, "not_found")
			return
		}
		p = "/" + suffix
		r = r.Clone(r.Context())
		r.URL.Path, r.URL.RawPath = p, ""
	}
	if p == "/chats" || id != "" && (p == "/" || p == "/name" || p == "/invite" || p == "/alias" || p == "/visibility" || p == "/restore" || isDeparture(p)) {
		reply, code := s.manage(w, r, id)
		if code != "" {
			fail(w, code)
			return
		}
		jsonHeaders(w)
		_ = json.NewEncoder(w).Encode(reply)
		return
	}
	write := r.Method != "GET" && r.Method != "HEAD"
	if write {
		switch p {
		case "/add", "/pair-device":
			if !s.adding.TryLock() {
				fail(w, "busy")
				return
			}
			defer s.adding.Unlock()
		case "/init", "/join", "/rejoin":
			// Serialize admissions across all slots from snapshot to the
			// durable terminal outcome, including unresolved attempts.
			if !s.joining.TryLock() {
				fail(w, "busy")
				return
			}
			defer s.joining.Unlock()
		}
	}
	chat, bindings, code := s.acquire(id, p, write)
	if code != "" {
		fail(w, code)
		return
	}
	if write {
		defer s.release(chat, p)
	}
	if len(bindings) != 0 {
		r = r.WithContext(pair.Excluding(r.Context(), bindings))
	}
	if p == "/status" {
		s.mu.Lock()
		for _, c := range s.catalog.Entries {
			if s.active[c.ID] == chat {
				r = r.WithContext(api.WithLabels(r.Context(), s.labels(c, chat.app)))
				break
			}
		}
		s.mu.Unlock()
	}
	chat.app.ServeHTTP(w, r)
}

// Resolve once, before reading the request body. A switch of the visible
// chat cannot redirect an in-flight upload, answer, or other mutation.
func (s *Server) acquire(id, p string, write bool) (*service, [][32]byte, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return nil, nil, "busy"
	}
	if id == "" {
		if write && len(s.active) > 1 && p != "/preferences" && p != "/clipboard-copy" && p != "/stop" {
			return nil, nil, "chat_required"
		}
		id = s.catalog.Entries[0].ID
	}
	chat := s.active[id]
	if chat == nil {
		return nil, nil, "not_found"
	}
	if write && (p == "/join" || p == "/init" || p == "/rejoin" || p == "/add" || p == "/pair-device") {
		for _, c := range s.catalog.Entries {
			if c.ID == id && c.Incoming != nil {
				return nil, nil, "busy"
			}
		}
	}
	if write && chat.access == readOnly {
		return nil, nil, "read_only"
	}
	if chat.access == erasing || write && chat.access == freezing {
		return nil, nil, "busy"
	}
	var bindings [][32]byte
	if write {
		chat.writes++
		if p == "/join" {
			for _, other := range s.active {
				if other == chat {
					continue
				}
				if binding, grouped, pending := other.app.PairContext(); grouped || pending {
					bindings = append(bindings, binding)
				}
			}
		}
	}
	return chat, bindings, ""
}

func (s *Server) release(chat *service, p string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	chat.writes--
	switch p {
	case "/init", "/join", "/rejoin":
		s.notify("chats", nil)
	case "/preferences":
		s.notify("preferences", chat.app)
	}
}

// Control messages and housekeeping are retryable. A user action may
// arrive after the new members are visible but before the final address
// update releases the catalog. Wait for that update, never for a competing
// local edit, an active pairing dialog, or an in-flight upload.
func (s *Server) beginControl() bool {
	select {
	case s.control <- struct{}{}:
		return true
	default:
		return false
	}
}

func (s *Server) endControl() { <-s.control }

func (s *Server) beginEdit(ctx context.Context, join bool) bool {
	select {
	case <-ctx.Done():
		return false
	case <-s.ctx.Done():
		return false
	case s.control <- struct{}{}:
	}
	defer s.endControl()
	if ctx.Err() != nil || s.ctx.Err() != nil || join && !s.joining.TryLock() {
		return false
	}
	if s.edit.TryLock() {
		return true
	}
	if join {
		s.joining.Unlock()
	}
	return false
}

func (s *Server) endEdit(join bool) {
	s.edit.Unlock()
	if join {
		s.joining.Unlock()
	}
}

func (s *Server) manage(w http.ResponseWriter, r *http.Request, id string) (any, string) {
	if r.URL.RawQuery != "" {
		return nil, "input"
	}
	if r.URL.Path == "/restore" {
		return s.restore(w, r, id)
	}
	var in change
	switch {
	case r.Method == "GET" && id == "":
		return s.Directory(r.Context(), false)
	case r.Method == "DELETE" && r.URL.Path == "/":
	case r.Method == "POST" && (id == "" || r.URL.Path == "/name" || r.URL.Path == "/invite" || r.URL.Path == "/alias" || r.URL.Path == "/visibility" || isDeparture(r.URL.Path)):
		var code string
		in, code = readChange(http.MaxBytesReader(w, r.Body, 32<<10), r.URL.Path)
		if code != "" {
			return nil, code
		}
	default:
		return nil, "not_found"
	}
	// A fresh membership must not appear between a joining device's
	// duplicate check and its final pairing decision.
	join := id == "" && !in.join || isDeparture(r.URL.Path)
	if !s.beginEdit(r.Context(), join) {
		return nil, "busy"
	}
	defer s.endEdit(join)
	if s.ctx.Err() != nil {
		return nil, "busy"
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	var chat Chat
	var err error
	if id == "" {
		if !s.validTargets(in.devices) {
			return nil, "input"
		}
		c := location{Name: in.name, Icon: in.icon, Invites: in.devices}
		if len(c.Invites) > 0 {
			c.Owner = deviceString(s.primary.DeviceID())
		}
		chat, err = s.create(ctx, c, in.join)
	} else {
		i := slices.IndexFunc(s.catalog.Entries, func(c location) bool { return c.ID == id })
		if i < 0 {
			return nil, "not_found"
		}
		if r.Method == "DELETE" {
			if s.catalog.Entries[i].Incoming != nil {
				return nil, "busy"
			}
			return s.drop(ctx, i)
		}
		if isDeparture(r.URL.Path) {
			return s.depart(ctx, i, in.device, r.URL.Path == "/dissolve")
		}
		if s.catalog.Entries[i].Dissolved && r.URL.Path != "/visibility" {
			return nil, "read_only"
		}
		return s.modify(ctx, i, r.URL.Path, in)
	}
	if err != nil {
		return nil, "storage"
	}
	return chat, ""
}
