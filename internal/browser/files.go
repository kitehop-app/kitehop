package browser

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kitehop-app/kitehop/internal/manifest"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/transfer"
)

func fullID(s string) bool { return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == "" }

func fileRoute(path string) (string, string, bool) {
	tail, ok := strings.CutPrefix(path, "/files/")
	id, action, found := strings.Cut(tail, "/")
	return id, action, ok && found && fullID(id)
}

// A private service can reject a request before the transport finishes
// sending it. Stop and join any browser read before using the response
// writer or returning it to net/http. Late transport reads fail.
type uploadBody struct {
	src                        io.Reader
	control                    *http.ResponseController
	mu                         sync.Mutex
	active                     sync.WaitGroup
	reading, stopped, tooLarge bool
}

func (b *uploadBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	if b.stopped {
		b.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	b.control.SetReadDeadline(time.Now().Add(30 * time.Second))
	b.reading = true
	b.active.Add(1)
	b.mu.Unlock()
	n, err := b.src.Read(p)
	b.mu.Lock()
	b.reading = false
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		b.tooLarge = true
	}
	b.mu.Unlock()
	b.active.Done()
	return n, err
}

func (b *uploadBody) stop() {
	b.mu.Lock()
	b.stopped = true
	if b.reading {
		b.control.SetReadDeadline(time.Now())
	}
	b.mu.Unlock()
	b.active.Wait()
}

// Stream the upload all the way to the staging store. Only a clean EOF
// within the size limit can publish a message.
func (s *Server) upload(w http.ResponseWriter, r *http.Request, scope string) {
	if r.ContentLength > int64(manifest.MaxSize) || r.Header.Get("Content-Type") != "application/octet-stream" {
		fail(w, 400, "input")
		return
	}
	var body io.Reader
	upload := &uploadBody{src: http.MaxBytesReader(w, r.Body, int64(manifest.MaxSize)), control: http.NewResponseController(w)}
	if r.ContentLength != 0 {
		body = upload
	}
	req, err := http.NewRequestWithContext(r.Context(), "POST", "http://localhost"+scope+"/files", body)
	if err != nil {
		fail(w, 400, "input")
		return
	}
	req.ContentLength = r.ContentLength
	req.URL.RawQuery = r.URL.RawQuery
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := s.transport.RoundTrip(req)
	upload.stop()
	if upload.tooLarge {
		if resp != nil {
			resp.Body.Close()
		}
		fail(w, 400, "input")
		return
	}
	if err != nil {
		fail(w, 503, "service")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 && resp.StatusCode < 400 {
		fail(w, 502, "service")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

type download struct {
	id, device, scope string
	until             time.Time
}

func (s *Server) open(w http.ResponseWriter, ctx context.Context, method string, d download) (*http.Response, string) {
	return s.openRange(w, ctx, method, d, "")
}

func (s *Server) openRange(w http.ResponseWriter, ctx context.Context, method string, d download, span string) (*http.Response, string) {
	resp, err := s.fetchRange(ctx, method, d, span)
	return checkedRange(w, resp, err, span)
}

func (s *Server) fetchRange(ctx context.Context, method string, d download, span string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+d.scope+"/files/"+d.id+"/content?device="+d.device, nil)
	if err != nil {
		return nil, err
	}
	if span != "" {
		req.Header.Set("Range", span)
	}
	return s.transport.RoundTrip(req)
}

func checkedRange(w http.ResponseWriter, resp *http.Response, err error, span string) (*http.Response, string) {
	if err != nil {
		fail(w, 503, "service")
		return nil, ""
	}
	want := http.StatusOK
	if span != "" {
		want = http.StatusPartialContent
	}
	if resp.StatusCode != want {
		resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusRequestedRangeNotSatisfiable:
			w.Header().Set("Content-Range", resp.Header.Get("Content-Range"))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		case 409:
			fail(w, 409, "expired")
		case 400, 404:
			fail(w, 409, "unavailable")
		case 500:
			fail(w, 500, "storage")
		default:
			fail(w, 503, "service")
		}
		return nil, ""
	}
	kind, args, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
	if err != nil || kind != "attachment" || resp.ContentLength < 0 || resp.ContentLength > int64(manifest.MaxSize) {
		resp.Body.Close()
		fail(w, 503, "service")
		return nil, ""
	}
	return resp, transfer.Name(args["filename"])
}

func (s *Server) export(w http.ResponseWriter, r *http.Request, id, scope string) {
	var in struct {
		Device string `json:"device"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || !fullID(in.Device) {
		fail(w, 400, "input")
		return
	}
	d := download{id: id, device: in.Device, scope: scope, until: time.Now().Add(time.Minute)}
	meta, name := s.open(w, r.Context(), "HEAD", d)
	if meta == nil {
		return
	}
	meta.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	if s.choose != nil {
		s.mu.Lock()
		free := s.shot == nil && s.saving.CompareAndSwap(false, true)
		s.mu.Unlock()
		if !free {
			fail(w, 409, "busy")
			return
		}
		defer s.saving.Store(false)
		path, err := s.choose(name)
		if err != nil {
			fail(w, 500, "storage")
			return
		}
		if path == "" || r.Context().Err() != nil {
			fail(w, 409, "canceled")
			return
		}
		f, _ := s.open(w, r.Context(), "GET", d)
		if f == nil {
			return
		}
		defer f.Body.Close()
		if err := transfer.Save(r.Context(), path, f.Body, f.ContentLength); err != nil {
			switch {
			case errors.Is(err, os.ErrExist):
				fail(w, 409, "file_exists")
			case store.IsSpaceError(err):
				fail(w, 500, "file_space")
			default:
				fail(w, 500, "storage")
			}
			return
		}
		io.WriteString(w, "{}")
		return
	}
	key := rand.Text()
	s.mu.Lock()
	for k, t := range s.tickets {
		if !time.Now().Before(t.until) {
			delete(s.tickets, k)
		}
	}
	if len(s.tickets) >= 16 {
		s.mu.Unlock()
		fail(w, 409, "busy")
		return
	}
	s.tickets[key] = d
	s.mu.Unlock()
	json.NewEncoder(w).Encode(map[string]string{"url": "/api/download/" + key})
}

// A browser download cannot set the per-window header. It needs both a
// single-use ticket from the authenticated POST and the session cookie.
func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(r.URL.Path, "/api/download/")
	cookies := r.CookiesNamed(s.cookie)
	sites := r.Header.Values("Sec-Fetch-Site")
	s.mu.Lock()
	d, ok := s.tickets[key]
	if !ok || r.URL.RawQuery != "" || len(sites) > 1 || len(sites) == 1 && sites[0] != "same-origin" || !time.Now().Before(d.until) || !time.Now().Before(s.expires) ||
		len(cookies) != 1 || subtle.ConstantTimeCompare([]byte(cookies[0].Value), []byte(s.session)) != 1 {
		s.mu.Unlock()
		fail(w, 403, "session")
		return
	}
	delete(s.tickets, key)
	s.mu.Unlock()
	f, name := s.open(w, r.Context(), "GET", d)
	if f == nil {
		return
	}
	defer f.Body.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Length", strconv.FormatInt(f.ContentLength, 10))
	w.WriteHeader(200)
	io.Copy(w, f.Body)
}
