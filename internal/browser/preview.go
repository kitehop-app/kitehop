package browser

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/kitehop-app/kitehop/internal/preview"
)

const (
	maxPreviewBytes  = 64 << 20
	maxDocumentBytes = 32 << 20
)

// preview requires the secret header as well as the window cookie. Never
// expose the content endpoint or use a caller-provided path or media type.
func (s *Server) preview(w http.ResponseWriter, r *http.Request, id, scope string) {
	var in struct {
		Device string          `json:"device"`
		Mode   string          `json:"mode"`
		Limit  json.RawMessage `json:"limit"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
	dec.DisallowUnknownFields()
	var limit int64
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || !fullID(in.Device) ||
		in.Limit != nil && (in.Mode != "bytes" || json.Unmarshal(in.Limit, &limit) != nil || limit < 1 || limit > maxPreviewBytes) {
		fail(w, 400, "input")
		return
	}
	switch in.Mode {
	case "document":
		// Bound the combined memory cost of expanding several archives at once.
		select {
		case s.documents <- struct{}{}:
			defer func() { <-s.documents }()
		case <-r.Context().Done():
			return
		}
	case "media", "bytes":
	default:
		fail(w, 400, "input")
		return
	}
	d := download{id: id, device: in.Device, scope: scope}
	meta, name := s.open(w, r.Context(), "HEAD", d)
	if meta == nil {
		return
	}
	meta.Body.Close()
	size := meta.ContentLength
	if in.Mode == "media" {
		s.issueMedia(w, r, d, name, size)
		return
	}
	var span string
	if limit > 0 && size > limit {
		span = fmt.Sprintf("bytes=0-%d", limit-1)
		size = limit
	}
	if size > maxPreviewBytes || in.Mode == "document" && size > maxDocumentBytes {
		fail(w, 413, "too_large")
		return
	}
	f, filename := s.openRange(w, r.Context(), "GET", d, span)
	if f == nil {
		return
	}
	defer f.Body.Close()
	if f.ContentLength != size || name != filename {
		fail(w, 409, "unavailable")
		return
	}
	if in.Mode == "bytes" {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", "attachment")
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.WriteHeader(http.StatusOK)
		io.CopyN(w, f.Body, size)
		return
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(f.Body, data); err != nil {
		fail(w, 409, "unavailable")
		return
	}
	doc, err := preview.Read(r.Context(), name, data)
	switch {
	case errors.Is(err, preview.ErrUnsupported):
		fail(w, 400, "unsupported")
	case errors.Is(err, preview.ErrTooLarge):
		fail(w, 413, "too_large")
	case err != nil:
		fail(w, 400, "invalid")
	default:
		// The file could have been cleared or the device replaced while parsing.
		check, _ := s.open(w, r.Context(), "HEAD", d)
		if check == nil {
			return
		}
		check.Body.Close()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(doc)
	}
}
