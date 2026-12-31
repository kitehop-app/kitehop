package browser

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
)

// WebActions are per-window capabilities. Only an explicit toolbar action
// uses Open. Panel never hands a website to the privileged chat webview.
type WebActions struct {
	Open  OpenLink
	Panel SyncWebPanel
}

// WebPanel describes all retained web tabs and the content bounds of the
// selected tab, relative to the host webview. A blank active ID hides them.
type WebPanel struct {
	Seq    uint64     `json:"seq"`
	Pages  []string   `json:"pages"`
	Active string     `json:"active"`
	URL    string     `json:"url"`
	Bounds [4]float64 `json:"bounds"`
	Action string     `json:"action"`
}

// WebStatus is the state of the native page. The host owns the toolbar.
type WebStatus struct {
	URL     string `json:"url"`
	Back    bool   `json:"back"`
	Forward bool   `json:"forward"`
	Loading bool   `json:"loading"`
	Error   string `json:"error,omitempty"`
	Close   bool   `json:"close"`
}

type SyncWebPanel func(ctx context.Context, panel WebPanel, epoch uint64) WebStatus

// Decode one complete snapshot. A truncated list must never be interpreted
// as a request to drop the other tabs.
func decodePanel(r io.Reader) (WebPanel, bool) {
	var p WebPanel
	var bounds []*float64
	fields := map[string]any{
		"seq": &p.Seq, "pages": &p.Pages, "active": &p.Active,
		"url": &p.URL, "bounds": &bounds, "action": &p.Action,
	}
	d := json.NewDecoder(r)
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return p, false
	}
	for d.More() {
		key, err := d.Token()
		name, _ := key.(string)
		field := fields[name]
		if err != nil || field == nil || d.Decode(&field) != nil || field == nil {
			return p, false
		}
		delete(fields, name)
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') || len(fields) != 0 || d.Decode(new(any)) != io.EOF {
		return p, false
	}
	if p.Seq == 0 || p.Seq > 1<<53-1 || p.Pages == nil || len(p.Pages) > 8 || len(bounds) != 4 {
		return p, false
	}
	for i, v := range bounds {
		if v == nil || *v < 0 || *v > 1 {
			return p, false
		}
		p.Bounds[i] = *v
	}
	ids := make(map[string]bool, len(p.Pages))
	for _, id := range p.Pages {
		if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" || ids[id] {
			return p, false
		}
		ids[id] = true
	}
	if p.Active == "" {
		return p, p.Action == "" && p.URL == "" && p.Bounds == [4]float64{}
	}
	if !ids[p.Active] || !ValidWebLink(p.URL) {
		return p, false
	}
	switch p.Action {
	case "", "back", "forward", "stop", "reload":
	default:
		return p, false
	}
	x, y, width, height := p.Bounds[0], p.Bounds[1], p.Bounds[2], p.Bounds[3]
	// Allow subpixel rounding at the right and bottom edges.
	return p, width > 0 && height > 0 && y > 0 && x+width <= 1.000001 && y+height <= 1.000001
}

// Keep the real origin visible after a redirect even if its full path
// cannot be used as a toolbar action (for example, an oversized query).
func panelAddress(raw string) string {
	if ValidWebLink(raw) {
		return raw
	}
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return ""
	}
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		rest = rest[:end]
	}
	origin := scheme + "://" + rest + "/"
	if ValidWebLink(origin) {
		return origin
	}
	return ""
}

func (s *Server) websitePanel(w http.ResponseWriter, r *http.Request) {
	epoch := s.lockEpoch()
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	p, ok := decodePanel(http.MaxBytesReader(w, r.Body, maxLinkSize*6+1024))
	if err != nil || kind != "application/json" || !ok {
		fail(w, http.StatusBadRequest, "input")
		return
	}
	if s.appLock != nil && (s.appLock.Locked() || s.lockEpoch() != epoch) {
		fail(w, http.StatusLocked, "lock_unavailable")
		return
	}
	if r.Context().Err() != nil || s.lifetime.Err() != nil {
		return
	}
	result := s.syncPanel(r.Context(), p, epoch)
	if s.appLock != nil && (s.appLock.Locked() || s.lockEpoch() != epoch) {
		fail(w, http.StatusLocked, "lock_unavailable")
		return
	}
	if result.Error == "stale" {
		fail(w, http.StatusConflict, "stale")
		return
	}
	result.URL = panelAddress(result.URL)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}
