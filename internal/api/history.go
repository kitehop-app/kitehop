package api

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/store"
)

type Page struct {
	Messages []Message `json:"messages"`
	More     bool      `json:"more"`
}

type filter struct {
	kind, query string
	from, to    int64
}

func (f filter) matches(m *Message) bool {
	if m.TimeMS < f.from || f.to != 0 && m.TimeMS >= f.to {
		return false
	}
	if f.query != "" && !strings.Contains(strings.ToLower(m.Text), f.query) && !strings.Contains(strings.ToLower(m.File), f.query) {
		return false
	}
	if f.kind == "" {
		return true
	}
	if f.kind == "link" {
		s := strings.ToLower(m.Text)
		return strings.Contains(s, "https://") || strings.Contains(s, "http://")
	}
	if m.File == "" {
		return false
	}
	ext := strings.TrimPrefix(strings.ToLower(path.Ext(m.File)), ".")
	media := "jpg jpeg jpe jfif pjpeg pjp png apng gif webp avif bmp ico cur heif heic tif tiff jxl mp4 m4v mp4v mov qt 3gp 3gpp 3g2 webm mkv ogv ogm avi mpeg mpg mpe"
	audio := "mp3 mp2 mpa m4a m4b mp4a m4r aac adts opus ogg oga wav wave flac weba mka aif aiff aifc caf"
	switch {
	case slices.Contains(strings.Fields(media), ext):
		return f.kind == "media"
	case slices.Contains(strings.Fields(audio), ext):
		return f.kind == "music"
	default:
		return f.kind == "file"
	}
}

func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(r.URL.RawQuery) > 8192 || !utf8.ValidString(q.Get("q")) {
		fail(w, "input")
		return
	}
	for key, values := range q {
		if len(values) != 1 || !slices.Contains([]string{"q", "kind", "from", "to", "limit", "before"}, key) {
			fail(w, "input")
			return
		}
	}
	f := filter{kind: q.Get("kind"), query: strings.ToLower(strings.TrimSpace(q.Get("q")))}
	if !slices.Contains([]string{"", "media", "music", "file", "link"}, f.kind) {
		fail(w, "input")
		return
	}
	for name, target := range map[string]*int64{"from": &f.from, "to": &f.to} {
		if q.Has(name) {
			*target, err = strconv.ParseInt(q.Get(name), 10, 64)
			if err != nil || *target < 0 {
				fail(w, "input")
				return
			}
		}
	}
	limit := 50
	if q.Has("limit") {
		limit, err = strconv.Atoi(q.Get("limit"))
		if err != nil || limit < 1 || limit > 100 {
			fail(w, "input")
			return
		}
	}
	var cursor *store.Cursor
	ctx := r.Context()
	if q.Has("before") {
		b, err := hex.DecodeString(q.Get("before"))
		if err != nil || len(b) != 32 {
			fail(w, "input")
			return
		}
		m, err := s.n.Message(ctx, node.ID(b))
		if err != nil {
			fail(w, problem(err))
			return
		}
		if m == nil {
			fail(w, "not_found")
			return
		}
		cursor = &m.Cursor
	}
	page := Page{Messages: []Message{}}
	size := 0
search:
	for {
		rows, err := s.n.Recent(ctx, cursor, min(16, limit+1))
		if err != nil {
			fail(w, problem(err))
			return
		}
		for _, m := range rows {
			if m.TimeMS < f.from {
				break search
			}
			msg := messageEvent(m).Message
			if !f.matches(msg) {
				continue
			}
			size += len(msg.Text) + len(msg.File)
			if len(page.Messages) >= limit || size > 2<<20 {
				page.More = true
				break search
			}
			page.Messages = append(page.Messages, *msg)
		}
		if len(rows) < min(16, limit+1) {
			break
		}
		cursor = &rows[len(rows)-1].Cursor
	}
	select {
	case <-s.n.Changed(ctx):
		fail(w, "expired")
		return
	default:
	}
	slices.Reverse(page.Messages)
	write(w, page)
}

// Latest returns a bounded excerpt for a local conversation list only.
func (s *Server) Latest(ctx context.Context) *Message {
	rows, err := s.n.Recent(ctx, nil, 1)
	if err != nil || len(rows) == 0 {
		return nil
	}
	m := messageEvent(rows[0]).Message
	if len(m.Text) > 256 {
		n := 256
		for !utf8.RuneStart(m.Text[n]) {
			n--
		}
		m.Text = m.Text[:n] + "…"
	}
	return m
}
