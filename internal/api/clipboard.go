package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/kitehop-app/kitehop/internal/relay"
)

// The native tray uses these two private socket routes directly. Neither
// is exposed by the window proxy. An open response is the entire lease.
func (s *Server) streamClipboard(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" || r.URL.RawQuery != "" {
		fail(w, "input")
		return
	}
	l, err := s.clipboard.Open(r.Context())
	if err != nil {
		fail(w, "busy")
		return
	}
	defer l.Close()
	w.Header().Set("KiteHop-Clipboard", l.ID)
	rc := http.NewResponseController(w)
	if rc.Flush() != nil {
		return
	}
	enc := json.NewEncoder(w)
	for {
		select {
		case <-s.done:
			return
		case <-r.Context().Done():
			return
		case <-l.Ready():
			if v := l.Take(); v != nil {
				if enc.Encode(v) != nil || rc.Flush() != nil {
					return
				}
			}
		}
	}
}

type ClipboardCopy struct {
	At   int64
	Kind relay.Kind
	Data []byte
}

func (s *Server) copyClipboard(w http.ResponseWriter, r *http.Request) {
	l := s.clipboard.Lookup(r.Header.Get("KiteHop-Clipboard"))
	if l == nil || r.URL.RawQuery != "" {
		fail(w, "input")
		return
	}
	var change ClipboardCopy
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxRelayBody))
	d.DisallowUnknownFields()
	if d.Decode(&change) != nil || d.Decode(new(any)) != io.EOF || r.Context().Err() != nil {
		fail(w, "input")
		return
	}
	serial, err := l.Copy(change.At, change.Kind, change.Data)
	if err != nil {
		relayError(w, err)
		return
	}
	write(w, serial)
}

// OpenClipboard gives the trusted native host the same short-lived lease
// as the desktop tray. It is never reachable from a browser request.
func (s *Server) OpenClipboard(ctx context.Context) (*relay.Lease, error) {
	return s.clipboard.Open(ctx)
}
