package browser

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// OpenLink presents a website outside the authenticated webview. The host
// must check the window and lock epoch again at the point of presentation.
type OpenLink func(ctx context.Context, address string, epoch uint64) bool

const maxLinkSize = 16 << 10

// ValidWebLink checks an absolute, serialized HTTP(S) destination.
func ValidWebLink(address string) bool {
	// The client serializes a URL first (including IDNs and non-ASCII text).
	// Pass it verbatim so query ordering, signed parameters and fragments survive.
	if len(address) > maxLinkSize || (!strings.HasPrefix(address, "https://") && !strings.HasPrefix(address, "http://")) {
		return false
	}
	for _, c := range address {
		if c <= ' ' || c >= 0x7f || c == '\\' || c == '"' {
			return false
		}
	}
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.Contains(u.Host, "%") {
		return false
	}
	if strings.HasPrefix(u.Host, "[") {
		if addr, err := netip.ParseAddr(u.Hostname()); err != nil || !addr.Is6() {
			return false
		}
	} else if strings.ContainsAny(u.Hostname(), "[]:<>") {
		return false
	}
	if strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return false
		}
	}
	return true
}

// This is a window action only. Neither the sync service nor this server
// fetches a page, stores the destination or returns it in an error.
func (s *Server) openWebsite(w http.ResponseWriter, r *http.Request) {
	epoch := s.lockEpoch()
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxLinkSize*6+32))
	start, _ := d.Token()
	key, _ := d.Token()
	value, _ := d.Token()
	end, _ := d.Token()
	address, _ := value.(string)
	if err != nil || kind != "application/json" || start != json.Delim('{') || key != "url" ||
		end != json.Delim('}') || d.Decode(new(any)) != io.EOF || !ValidWebLink(address) {
		fail(w, http.StatusBadRequest, "input")
		return
	}
	retired := func() bool {
		return s.appLock != nil && (s.appLock.Locked() || s.lockEpoch() != epoch)
	}
	if retired() {
		fail(w, http.StatusLocked, "lock_unavailable")
		return
	}
	if r.Context().Err() != nil || s.lifetime.Err() != nil || !s.openLink(r.Context(), address, epoch) {
		if retired() {
			fail(w, http.StatusLocked, "lock_unavailable")
			return
		}
		fail(w, http.StatusServiceUnavailable, "open_link")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}
