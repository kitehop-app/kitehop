package browser

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
)

type mediaTicket struct {
	key    download
	kind   string
	ctx    context.Context
	cancel context.CancelFunc
}

const mediaIdle = 30 * time.Minute

// Only recognized binary containers are eligible for playback. In
// particular, never hand a playlist with external links to a media player.
func mediaType(name string, head []byte) string {
	if len(head) < 4 {
		return ""
	}
	ext := strings.ToLower(path.Ext(name))
	tag := string(head[:4])
	if len(head) >= 12 {
		switch string(head[4:8]) {
		case "ftyp", "moov", "mdat", "wide", "free":
			switch ext {
			case ".m4a", ".m4b", ".mp4a", ".m4r":
				return "audio/mp4"
			case ".mp4", ".m4v", ".mp4v":
				return "video/mp4"
			case ".mov", ".qt":
				return "video/quicktime"
			case ".3gp", ".3gpp":
				return "video/3gpp"
			case ".3g2":
				return "video/3gpp2"
			}
		}
		switch string(head[8:12]) {
		case "WAVE":
			if (tag == "RIFF" || tag == "RF64") && (ext == ".wav" || ext == ".wave") {
				return "audio/wav"
			}
		case "AVI ":
			if tag == "RIFF" && ext == ".avi" {
				return "video/x-msvideo"
			}
		case "AIFF", "AIFC":
			if tag == "FORM" && (ext == ".aif" || ext == ".aiff" || ext == ".aifc") {
				return "audio/aiff"
			}
		}
	}
	switch tag {
	case "OggS":
		switch ext {
		case ".ogg", ".oga", ".opus":
			return "audio/ogg"
		case ".ogv", ".ogm":
			return "video/ogg"
		}
	case "\x1a\x45\xdf\xa3":
		switch ext {
		case ".webm":
			return "video/webm"
		case ".weba":
			return "audio/webm"
		case ".mkv":
			return "video/x-matroska"
		case ".mka":
			return "audio/x-matroska"
		}
	case "fLaC":
		if ext == ".flac" {
			return "audio/flac"
		}
	case "caff":
		if ext == ".caf" {
			return "audio/x-caf"
		}
	case "\x00\x00\x01\xba", "\x00\x00\x01\xb3":
		if ext == ".mpeg" || ext == ".mpg" || ext == ".mpe" {
			return "video/mpeg"
		}
	}
	if tag[:3] == "ID3" || head[0] == 0xff && head[1]&0xe0 == 0xe0 {
		switch ext {
		case ".mp3", ".mp2", ".mpa":
			return "audio/mpeg"
		case ".aac", ".adts":
			return "audio/aac"
		}
	}
	return ""
}

func (s *Server) issueMedia(w http.ResponseWriter, r *http.Request, d download, name string, size int64) {
	if size < 4 {
		fail(w, 400, "invalid")
		return
	}
	head := make([]byte, min(size, 12))
	f, filename := s.openRange(w, r.Context(), "GET", d, "bytes=0-"+strconv.Itoa(len(head)-1))
	if f == nil {
		return
	}
	defer f.Body.Close()
	if _, err := io.ReadFull(f.Body, head); err != nil || filename != name {
		fail(w, 409, "unavailable")
		return
	}
	kind := mediaType(name, head)
	if kind == "" {
		fail(w, 400, "unsupported")
		return
	}
	token := rand.Text()
	now := time.Now()
	s.mu.Lock()
	for k, t := range s.media {
		if !now.Before(t.key.until) {
			t.cancel()
			delete(s.media, k)
		}
	}
	if len(s.media) >= 64 {
		s.mu.Unlock()
		fail(w, 409, "busy")
		return
	}
	ctx, cancel := context.WithDeadline(s.lifetime, s.expires)
	d.until = now.Add(mediaIdle)
	s.media[token] = &mediaTicket{d, kind, ctx, cancel}
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"url": "/api/media/" + token})
}

// caller holds s.mu. Expiry is checked synchronously even if the
// cancellation callback has not run yet.
func (s *Server) liveMedia(key string, t *mediaTicket, now time.Time) bool {
	if t == nil || s.media[key] != t {
		return false
	}
	if now.Before(t.key.until) && now.Before(s.expires) && t.ctx.Err() == nil {
		return true
	}
	t.cancel()
	delete(s.media, key)
	return false
}

func (s *Server) revokeMedia(w http.ResponseWriter, key string) {
	s.mu.Lock()
	if ticket, ok := s.media[key]; ok {
		ticket.cancel()
		delete(s.media, key)
	}
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// A media element cannot set the window secret. Require a capability
// issued to this session, its cookie, and same-origin media loading.
// Older WebViews can send the validated Origin without Fetch Metadata.
func (s *Server) play(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(r.URL.Path, "/api/media/")
	cookies := r.CookiesNamed(s.cookie)
	sites, dests := r.Header.Values("Sec-Fetch-Site"), r.Header.Values("Sec-Fetch-Dest")
	if r.URL.RawQuery != "" || len(cookies) != 1 || len(sites) > 1 || len(dests) > 1 ||
		len(sites) == 1 && sites[0] != "same-origin" ||
		len(dests) == 1 && dests[0] != "audio" && dests[0] != "video" ||
		(len(sites) == 0 || len(dests) == 0) && r.Header.Get("Origin") == "" {
		fail(w, 403, "session")
		return
	}
	now := time.Now()
	s.mu.Lock()
	t := s.media[key]
	if !s.liveMedia(key, t, now) || subtle.ConstantTimeCompare([]byte(cookies[0].Value), []byte(s.session)) != 1 {
		s.mu.Unlock()
		fail(w, 403, "session")
		return
	}
	d := t.key
	s.mu.Unlock()
	ranges := r.Header.Values("Range")
	if len(ranges) > 1 || len(ranges) == 1 && ranges[0] == "" {
		w.WriteHeader(416)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(t.ctx, cancel)
	defer stop()
	span := r.Header.Get("Range")
	resp, err := s.fetchRange(ctx, r.Method, d, span)
	s.mu.Lock()
	if !s.liveMedia(key, t, time.Now()) {
		s.mu.Unlock()
		if resp != nil {
			resp.Body.Close()
		}
		fail(w, 403, "session")
		return
	}
	if err == nil {
		switch resp.StatusCode {
		case 400, 404, 409:
			t.cancel()
			delete(s.media, key)
		}
	}
	s.mu.Unlock()
	f, _ := checkedRange(w, resp, err, span)
	if f == nil {
		return
	}
	defer f.Body.Close()
	if r.Context().Err() != nil {
		return
	}
	s.mu.Lock()
	now = time.Now()
	if !s.liveMedia(key, t, now) {
		s.mu.Unlock()
		fail(w, 403, "session")
		return
	}
	t.key.until = now.Add(mediaIdle)
	if t.key.until.After(s.expires) {
		t.key.until = s.expires
	}
	s.mu.Unlock()
	h := w.Header()
	h.Set("Content-Type", t.kind)
	h.Set("Accept-Ranges", "bytes")
	h.Set("Content-Length", strconv.FormatInt(f.ContentLength, 10))
	if f.StatusCode == http.StatusPartialContent {
		h.Set("Content-Range", f.Header.Get("Content-Range"))
	}
	w.WriteHeader(f.StatusCode)
	if r.Method == "GET" {
		io.CopyN(w, f.Body, f.ContentLength)
	}
}
