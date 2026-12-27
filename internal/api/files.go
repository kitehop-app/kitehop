package api

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kitehop-app/kitehop/internal/manifest"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/transfer"
)

type File struct {
	ID       string   `json:"id"`
	Size     *uint64  `json:"size,omitempty"`
	Saved    uint64   `json:"saved"`
	Complete bool     `json:"complete"`
	Local    bool     `json:"local"`
	Cleared  bool     `json:"cleared"`
	Holders  []string `json:"holders"`
	State    string   `json:"state"`
}

type FileList struct {
	Device    string `json:"device"`
	Usage     uint64 `json:"usage"`
	Limit     uint64 `json:"limit"`
	AutoLimit uint64 `json:"auto_limit"`
	Files     []File `json:"files"`
}

func (s *Server) files(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		fail(w, "input")
		return
	}
	list := FileList{Device: id(s.n.ID()), Limit: transfer.Limit, AutoLimit: transfer.AutoLimit, Files: []File{}}
	rows, used, err := s.n.Files(r.Context())
	if err != nil {
		fail(w, problem(err))
		return
	}
	list.Usage = used
	for _, f := range rows {
		file := File{ID: id(f.ID), Saved: f.Saved, Complete: f.Complete, Local: f.Local, Cleared: f.Cleared, State: f.State, Holders: []string{}}
		if f.HasManifest || f.Cleared {
			file.Size = &f.Size
		}
		for _, holder := range f.Holders {
			file.Holders = append(file.Holders, id(holder))
		}
		list.Files = append(list.Files, file)
	}
	select {
	case <-s.n.Changed(r.Context()):
		fail(w, "expired")
	default:
		write(w, list)
	}
}

func fileError(w http.ResponseWriter, err error) {
	var tooBig *http.MaxBytesError
	switch {
	case errors.Is(err, net.ErrClosed):
		fail(w, "expired")
	case errors.Is(err, store.ErrFileUnavailable):
		fail(w, "unavailable")
	case errors.Is(err, store.ErrFileSpace):
		fail(w, "file_space")
	case errors.As(err, &tooBig), errors.Is(err, manifest.ErrLimit):
		fail(w, "input")
	default:
		fail(w, problem(err))
	}
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	name, caption := q.Get("name"), q.Get("caption")
	if err != nil || name == "" || len(name) > record.MaxFileNameSize || !utf8.ValidString(name) || len(caption) > 2048 || !utf8.ValidString(caption) ||
		len(q) != 2+len(q["caption"]) || len(q["device"]) != 1 || len(q["name"]) != 1 || len(q["caption"]) > 1 || r.ContentLength > int64(manifest.MaxSize) || r.Header.Get("Content-Type") != "application/octet-stream" {
		fail(w, "input")
		return
	}
	if q.Get("device") != id(s.n.ID()) {
		fail(w, "expired")
		return
	}
	body := http.MaxBytesReader(w, r.Body, int64(manifest.MaxSize))
	controller := http.NewResponseController(w)
	key, err := s.n.SendFile(r.Context(), body, name, caption, func() { controller.SetReadDeadline(time.Now()) })
	if err != nil {
		fileError(w, err)
		return
	}
	write(w, Result{ID: id(key)})
}

func (s *Server) target(w http.ResponseWriter, r *http.Request, device string) (node.ID, bool) {
	raw, err := hex.DecodeString(r.PathValue("id"))
	if err != nil || len(raw) != 32 {
		fail(w, "input")
		return node.ID{}, false
	}
	if device == "" {
		fail(w, "input")
		return node.ID{}, false
	}
	if device != id(s.n.ID()) {
		fail(w, "expired")
		return node.ID{}, false
	}
	return node.ID(raw), true
}

func (s *Server) fileAction(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Device string `json:"device"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256))
	d.DisallowUnknownFields()
	if r.URL.RawQuery != "" || d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF {
		fail(w, "input")
		return
	}
	key, ok := s.target(w, r, input.Device)
	if !ok {
		return
	}
	var err error
	if strings.HasSuffix(r.URL.Path, "/fetch") {
		err = s.n.FetchFile(r.Context(), key)
	} else {
		err = s.n.ClearFile(r.Context(), key)
	}
	pending := errors.Is(err, store.ErrCleanupPending)
	if err != nil && !pending {
		fileError(w, err)
		return
	}
	write(w, Result{Cleanup: pending})
}

// The content endpoint is private to the local service. The web bridge
// requires an explicit export action before it streams any plaintext.
func (s *Server) content(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q) != 1 || len(q["device"]) != 1 {
		fail(w, "input")
		return
	}
	key, ok := s.target(w, r, q.Get("device"))
	if !ok {
		return
	}
	msg, err := s.n.Message(ctx, key)
	if err != nil {
		fileError(w, err)
		return
	}
	if msg == nil || len(msg.Item.ManifestHash) != 32 {
		fail(w, "unavailable")
		return
	}
	data, err := s.n.FilePart(ctx, key, nil)
	if err != nil {
		fileError(w, err)
		return
	}
	m, err := manifest.Parse(data, manifest.Hash(msg.Item.ManifestHash))
	if err != nil {
		fail(w, "storage")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": transfer.Name(msg.Item.GetFileName())}))
	h.Set("Content-Length", strconv.FormatUint(m.Size(), 10))
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method == "HEAD" {
		return
	}
	for i := uint32(0); i < m.Blocks(); i++ {
		block, err := s.n.FilePart(ctx, key, &i)
		// Content-Length makes a deletion or disk error an incomplete download.
		if err != nil || m.VerifyBlock(i, block) != nil {
			return
		}
		if _, err = w.Write(block); err != nil {
			return
		}
	}
}
