package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
)

// Preferences belong to this installation, including after re-pairing.
// Notification permission is a separate, explicit choice in the tray.
type Preferences struct {
	Language string `json:"language"`
	Preview  string `json:"preview"`
}

type preferences struct {
	mu    sync.Mutex
	path  string
	value Preferences
}

const maxPreferences = 1024

// Accept exactly one field in an update and both fields in a saved file.
// Reject duplicate keys, case aliases and null instead of letting a second
// value silently override a more restrictive choice.
func decodePreferences(r io.Reader, fields int) (Preferences, bool) {
	var p Preferences
	d := json.NewDecoder(r)
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return p, false
	}
	for range fields {
		k, err := d.Token()
		var value string
		if err != nil || d.Decode(&value) != nil {
			return p, false
		}
		switch k {
		case "language":
			if p.Language != "" || (value != "system" && value != "zh" && value != "en") {
				return p, false
			}
			p.Language = value
		case "preview":
			if p.Preview != "" || (value != "private" && value != "source" && value != "full") {
				return p, false
			}
			p.Preview = value
		default:
			return p, false
		}
	}
	end, err := d.Token()
	return p, err == nil && end == json.Delim('}') && d.Decode(new(any)) == io.EOF
}

func (p *preferences) load(dir string) {
	p.path = filepath.Join(dir, "local", "preferences.json")
	// Only a missing file defaults to showing the sender.
	p.value = Preferences{Language: "system", Preview: "private"}
	info, err := os.Lstat(p.path)
	if errors.Is(err, os.ErrNotExist) {
		p.value.Preview = "source"
		return
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxPreferences {
		return
	}
	f, err := os.Open(p.path)
	if err != nil {
		return
	}
	defer f.Close()
	if saved, ok := decodePreferences(io.LimitReader(f, maxPreferences), 2); ok {
		p.value = saved
	}
}

func (p *preferences) get() Preferences {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.value
}

func (p *preferences) update(ctx context.Context, change Preferences) (Preferences, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	next := p.value
	if change.Language != "" {
		next.Language = change.Language
	}
	if change.Preview != "" {
		next.Preview = change.Preview
	}
	f, err := os.CreateTemp(filepath.Dir(p.path), ".preferences-*")
	if err != nil {
		return p.value, err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(next); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = os.Rename(f.Name(), p.path)
	}
	if err != nil {
		return p.value, err
	}
	p.value = next
	// The rename is already visible. Keep memory consistent even if
	// persisting the directory entry fails.
	if runtime.GOOS != "windows" {
		dir, err := os.Open(filepath.Dir(p.path))
		if err != nil {
			return next, err
		}
		defer dir.Close()
		return next, dir.Sync()
	}
	return next, nil
}

func (s *Server) getPreferences(w http.ResponseWriter, r *http.Request) {
	write(w, s.prefs.get())
}

func (s *Server) setPreferences(w http.ResponseWriter, r *http.Request) {
	change, ok := decodePreferences(http.MaxBytesReader(w, r.Body, maxPreferences), 1)
	if !ok || r.URL.RawQuery != "" {
		fail(w, "input")
		return
	}
	next, err := s.prefs.update(r.Context(), change)
	// Refresh from the authoritative state even on a late I/O error.
	s.events.notify(Event{Type: "preferences"})
	if err != nil {
		fail(w, "storage")
		return
	}
	write(w, next)
}
