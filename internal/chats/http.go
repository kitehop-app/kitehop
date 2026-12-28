package chats

import (
	"context"
	"encoding/json"
	"io"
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
	if p == "/chats" || id != "" && (p == "/" || p == "/name") {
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
		case "/add":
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
	if chat.retiring {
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

func (s *Server) manage(w http.ResponseWriter, r *http.Request, id string) (any, string) {
	if r.URL.RawQuery != "" {
		return nil, "input"
	}
	var name string
	var join bool
	switch {
	case r.Method == "GET" && id == "", r.Method == "DELETE" && r.URL.Path == "/":
	case r.Method == "POST" && (id == "" || r.URL.Path == "/name"):
		var code string
		name, join, code = readName(http.MaxBytesReader(w, r.Body, 1024), id == "")
		if code != "" {
			return nil, code
		}
	default:
		return nil, "not_found"
	}
	if r.Method == "GET" {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.ctx.Err() != nil {
			return nil, "busy"
		}
		var list List
		for _, c := range s.catalog.Entries {
			list.Chats = append(list.Chats, s.describe(c))
		}
		return list, ""
	}
	// A fresh membership must not appear between a joining device's
	// duplicate check and its final pairing decision.
	if id == "" && !join {
		if !s.joining.TryLock() {
			return nil, "busy"
		}
		defer s.joining.Unlock()
	}
	if !s.edit.TryLock() {
		return nil, "busy"
	}
	defer s.edit.Unlock()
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
		chat, err = s.create(ctx, name, join)
	} else {
		i := slices.IndexFunc(s.catalog.Entries, func(c location) bool { return c.ID == id })
		if i < 0 {
			return nil, "not_found"
		}
		if r.Method == "DELETE" {
			return s.drop(ctx, i)
		}
		chat, err = s.rename(ctx, i, name)
	}
	if err != nil {
		return nil, "storage"
	}
	return chat, ""
}

func readName(r io.Reader, create bool) (string, bool, string) {
	var name string
	var join, hasName, hasJoin bool
	d := json.NewDecoder(r)
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return "", false, "input"
	}
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return "", false, "input"
		}
		v, err := d.Token()
		if err != nil {
			return "", false, "input"
		}
		switch {
		case k == "name" && !hasName:
			name, hasName = v.(string)
		case k == "join" && create && !hasJoin:
			join, hasJoin = v.(bool)
		default:
			return "", false, "input"
		}
		if k == "name" && !hasName || k == "join" && !hasJoin {
			return "", false, "input"
		}
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return "", false, "input"
	}
	name = strings.TrimSpace(name)
	if !validName(name) {
		return "", false, "name"
	}
	return name, join, ""
}
