package api

import (
	"encoding/hex"
	"net/http"
	"strings"
	"unicode"

	"github.com/kitehop-app/kitehop/internal/node"
)

// Notification is returned only over the local service socket. The event
// stream carries an ID, so queued events do not retain stale preview text.
type Notification struct {
	Preferences
	Source string `json:"source,omitempty"`
	Text   string `json:"text,omitempty"`
}

func (s *Server) notification(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("id")
	device, ok := strings.CutPrefix(r.URL.RawQuery, "device=")
	if !ok || len(key) != 64 || len(device) != 64 ||
		strings.Trim(key+device, "0123456789abcdef") != "" {
		fail(w, "input")
		return
	}
	self := s.n.ID()
	if id(self) != device {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	raw, _ := hex.DecodeString(key)
	m, err := s.n.Message(r.Context(), node.ID(raw))
	if err != nil || m == nil || m.Author == self || m.AuthorRemoved {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var active bool
	var source string
	for _, d := range s.n.Devices() {
		if !d.Current || d.Removed {
			continue
		}
		switch d.ID {
		case self:
			active = true
		case m.Author:
			source = d.Name
		}
	}
	if !active || source == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	n := notificationContent(s.prefs.get(), source, m)
	select {
	case <-s.n.Changed(r.Context()):
		w.WriteHeader(http.StatusNoContent)
	default:
		write(w, n)
	}
}

func notificationContent(p Preferences, source string, m *node.Message) Notification {
	n := Notification{Preferences: p}
	if p.Preview == "source" || p.Preview == "full" {
		n.Source = singleLine(source)
	}
	if n.Source == "" {
		n.Preview = "private"
	} else if p.Preview == "full" {
		n.Text = singleLine(m.Item.GetText())
		if n.Text == "" && m.Item.GetFileName() != "" {
			name := m.Item.GetFileName()
			n.Text = singleLine(name[strings.LastIndexAny(name, "/\\")+1:])
		}
		if n.Text == "" {
			n.Preview = "source"
		}
	}
	return n
}

// Keep the notification on one line. Strip direction overrides and other
// formatting controls, preserving joiners used by emoji and written scripts.
func singleLine(s string) string {
	const limit = 120
	out := make([]rune, 0, limit+1)
	space := false
	truncated := false
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			space = len(out) > 0
			continue
		}
		if unicode.Is(unicode.Cf, r) && r != '\u200d' && r != '\u200c' {
			continue
		}
		if space {
			out = append(out, ' ')
			space = false
		}
		out = append(out, r)
		if len(out) > limit {
			truncated = true
			out = out[:limit-1]
			break
		}
	}
	// Joiners and marks are valid inside names, but cannot identify a
	// sender by themselves. An ellipsis must not count as a visible name.
	for _, r := range out {
		if unicode.IsGraphic(r) && !unicode.IsSpace(r) && !unicode.IsMark(r) {
			if truncated {
				out = append(out, '…')
			}
			return string(out)
		}
	}
	return ""
}
