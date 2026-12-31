package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/discovery"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/store"
)

// LocalTransport connects the window and tray to the same private service.
func LocalTransport(dir string) *http.Transport {
	socket := filepath.Join(dir, "local", "api.sock")
	return &http.Transport{
		DisableCompression:    true,
		ResponseHeaderTimeout: 20 * time.Second,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			info, err := os.Lstat(socket)
			if err != nil || info.Mode().Type() != os.ModeSocket {
				return nil, errors.New("browser: no local service socket")
			}
			// Use the same private-directory and ownership checks as the CLI,
			// including the protected directory ACL on Windows.
			f, err := store.OpenLockFile(filepath.Join(dir, "local", "service.lock"))
			if err != nil {
				return nil, err
			}
			f.Close()
			return new(net.Dialer).DialContext(ctx, "unix", socket)
		},
	}
}

func allowed(method, path string) bool {
	switch method + " " + path {
	case "GET /relay", "POST /relay/send", "POST /relay/take", "POST /relay/dismiss",
		"GET /files", "GET /status", "GET /addresses", "GET /events", "GET /messages", "GET /history", "GET /archives",
		"POST /init", "POST /pair-device", "POST /add", "POST /join", "POST /rejoin", "POST /rejoin/abandon",
		"POST /answer", "POST /connect", "POST /messages", "POST /preferences":
		return true
	}
	if method == "POST" {
		_, action, ok := fileRoute(path)
		return ok && (action == "fetch" || action == "clear")
	}
	if method != "DELETE" {
		return false
	}
	resource, id, ok := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	if !ok || len(id) > 64 || strings.Trim(id, "0123456789abcdefABCDEF") != "" {
		return false
	}
	return resource == "devices" && len(id) == 64 || resource == "messages" && len(id) >= 8
}

// splitScope returns either a catalog operation or a validated prefix and a
// local route. Only one conversation may be selected for any request.
func splitScope(method, path string) (prefix, local string, catalog bool) {
	if path == "/chats" && (method == "GET" || method == "POST") {
		return "", path, true
	}
	rest, scoped := strings.CutPrefix(path, "/chats/")
	if !scoped {
		return "", path, false
	}
	id, tail, hasPath := strings.Cut(rest, "/")
	if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" {
		return "", "", false
	}
	if !hasPath && method == "DELETE" {
		return "", path, true
	}
	if tail == "restore" && (method == "GET" || method == "POST") {
		return "", path, true
	}
	if method == "POST" {
		switch tail {
		case "name", "alias", "invite", "leave", "dissolve", "visibility":
			return "", path, true
		}
	}
	if !hasPath || tail == "" {
		return "", "", false
	}
	return "/chats/" + id, "/" + tail, false
}

func (s *Server) proxy(w http.ResponseWriter, r *http.Request) {
	scope, path, catalog := splitScope(r.Method, strings.TrimPrefix(r.URL.Path, "/api"))
	if s.appLock != nil {
		if scope == "" && path == "/app-lock" && r.URL.RawQuery == "" && (r.Method == "GET" || r.Method == "POST") {
			s.appLock.setting(w, r)
			return
		}
		// An inactive native view can still refresh history and thumbnails.
		// Do not run actions from queued events behind the lock screen.
		if s.appLock.Locked() && !backgroundRequest(r.Method, path) {
			fail(w, http.StatusLocked, "lock_unavailable")
			return
		}
	}
	if scope == "" && path == "/capture-key" && r.URL.RawQuery == "" && (r.Method == "GET" || r.Method == "POST") {
		s.captureKeySetting(w, r)
		return
	}
	if scope == "" && path == "/clipboard" && r.URL.RawQuery == "" && (r.Method == "GET" || r.Method == "POST") {
		s.clipboardSetting(w, r)
		return
	}
	if scope == "" && r.Method == "DELETE" && strings.HasPrefix(path, "/media/") && r.URL.RawQuery == "" {
		s.revokeMedia(w, strings.TrimPrefix(path, "/media/"))
		return
	}
	if r.Method == "POST" {
		if scope == "" && path == "/web-panel" && r.URL.RawQuery == "" && s.syncPanel != nil {
			s.websitePanel(w, r)
			return
		}
		if scope == "" && path == "/open-link" && r.URL.RawQuery == "" && s.openLink != nil {
			s.openWebsite(w, r)
			return
		}
		if scope == "" && r.URL.RawQuery == "" && (path == "/capture" || strings.HasPrefix(path, "/capture/")) {
			s.captureRequest(w, r, path)
			return
		}
		if path == "/files" {
			s.upload(w, r, scope)
			return
		}
		if id, action, ok := fileRoute(path); ok && r.URL.RawQuery == "" {
			switch action {
			case "preview":
				s.preview(w, r, id, scope)
				return
			case "export":
				s.export(w, r, id, scope)
				return
			}
		}
	}
	if !catalog && !allowed(r.Method, path) || r.URL.RawQuery != "" && (r.Method != "GET" || path != "/messages" && path != "/history") {
		fail(w, 404, "not_found")
		return
	}
	addresses := path == "/addresses"
	if addresses {
		path = "/status"
	}
	var body io.Reader
	if r.Method == "POST" && r.ContentLength != 0 {
		limit := int64(6*record.MaxTextSize + 4096)
		switch path {
		case "/relay/send":
			limit = api.MaxRelayBody
		case "/relay/take", "/relay/dismiss":
			limit = api.MaxRelayAction
		}
		if r.ContentLength > limit {
			fail(w, 413, "input")
			return
		}
		body = r.Body
		// A streaming endpoint can act before consuming its request.
		// Validate unknown lengths before forwarding any bytes to it.
		if r.ContentLength < 0 {
			data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
			if err != nil {
				fail(w, 400, "input")
				return
			}
			if int64(len(data)) > limit {
				fail(w, 413, "input")
				return
			}
			body = bytes.NewReader(data)
		}
	}
	// No host, cookies or authorization headers cross this boundary.
	req, err := http.NewRequestWithContext(r.Context(), r.Method, "http://localhost"+scope+path, body)
	if err != nil {
		fail(w, 400, "input")
		return
	}
	req.URL.RawQuery = r.URL.RawQuery
	if body != nil && r.ContentLength > 0 {
		req.ContentLength = r.ContentLength
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.transport.RoundTrip(req)
	if err != nil {
		fail(w, 503, "service")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 && resp.StatusCode < 400 {
		fail(w, 502, "service")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if path == "/status" && resp.Header.Get("KiteHop-Chats") == "1" {
		w.Header().Set("KiteHop-Chats", "1")
	}
	if addresses && resp.StatusCode == http.StatusOK {
		var status struct {
			Address string `json:"address"`
		}
		if json.NewDecoder(resp.Body).Decode(&status) != nil {
			fail(w, 502, "service")
			return
		}
		list := []string{}
		for _, addr := range discovery.JoinAddresses(status.Address) {
			list = append(list, addr.String())
		}
		json.NewEncoder(w).Encode(map[string][]string{"addresses": list})
		return
	}
	if kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); kind == "application/x-ndjson" {
		w.Header().Set("Content-Type", kind)
		w.WriteHeader(resp.StatusCode)
		if http.NewResponseController(w).Flush() == nil {
			io.Copy(immediate{w}, resp.Body)
		}
		return
	}
	w.WriteHeader(resp.StatusCode)
	if _, err := io.Copy(w, resp.Body); err == nil && path == "/status" && resp.StatusCode == http.StatusOK {
		s.ready.Store(true)
	}
}

type immediate struct{ w http.ResponseWriter }

func (d immediate) Write(b []byte) (int, error) {
	n, err := d.w.Write(b)
	if err == nil {
		err = http.NewResponseController(d.w).Flush()
	}
	return n, err
}

// Accept one boolean, rejecting duplicate fields and null values.
func switchChoice(w http.ResponseWriter, r *http.Request) (bool, bool) {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64))
	start, _ := d.Token()
	key, _ := d.Token()
	value, _ := d.Token()
	end, _ := d.Token()
	on, ok := value.(bool)
	if start != json.Delim('{') || key != "enabled" || !ok || end != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		fail(w, 400, "input")
		return false, false
	}
	return on, true
}

// This window can change its own device's switch, never open a clipboard
// stream or supply a payload.
func (s *Server) clipboardSetting(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		on, ok := switchChoice(w, r)
		if !ok {
			return
		}
		if r.Context().Err() != nil || s.lifetime.Err() != nil || s.clipboard.Set(on) != nil {
			fail(w, 503, "service")
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.clipboard.Status())
}
