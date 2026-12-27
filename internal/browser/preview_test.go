package browser

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func previewWindow(t *testing.T, name string, data []byte) (*Server, *credentials, *atomic.Bool) {
	cleared := new(atomic.Bool)
	dir := localService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/files/"+fileID+"/content" || r.Header.Get("Cookie") != "" || r.Header.Get("X-KiteHop") != "" || r.Header.Get("Origin") != "" {
			t.Error("unexpected local request")
		}
		if r.URL.Query().Get("device") != deviceID {
			fail(w, 409, "expired")
			return
		}
		if cleared.Load() {
			fail(w, 400, "unavailable")
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		w.Header().Set("Content-Type", "text/html")
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	})
	s := window(t, t.Context(), dir)
	return s, login(t, s), cleared
}

func postPreview(t *testing.T, s *Server, auth *credentials, mode, extra string, code int) *http.Response {
	t.Helper()
	body := fmt.Sprintf(`{"device":%q,"mode":%q%s}`, deviceID, mode, extra)
	return perform(t, request(t, s, "POST", fileURL+"/preview", body, auth), code)
}

func TestInertPreview(t *testing.T) {
	data := []byte("<script>untrusted()</script>")
	s, auth, _ := previewWindow(t, "note.html", data)
	postPreview(t, s, nil, "bytes", "", 403)
	wrong := strings.Repeat("c", 64)
	perform(t, request(t, s, "POST", fileURL+"/preview", `{"device":"`+wrong+`","mode":"bytes"}`, auth), 409)
	perform(t, request(t, s, "GET", fileURL+"/preview", "", auth), 404)
	for _, extra := range []string{`,"limit":0`, `,"limit":-1`, `,"limit":null`, `,"limit":67108865`, `,"name":"x.mp4"`, `,"path":"/"`} {
		postPreview(t, s, auth, "bytes", extra, 400)
	}
	postPreview(t, s, auth, "media", "", 400)
	postPreview(t, s, auth, "markup", "", 400)
	postPreview(t, s, auth, "document", `,"limit":1`, 400)
	for _, test := range []struct {
		extra string
		want  []byte
	}{
		{"", data}, {`,"limit":4`, data[:4]}, {`,"limit":67108864`, data},
	} {
		r := postPreview(t, s, auth, "bytes", test.extra, 200)
		b, err := io.ReadAll(r.Body)
		h := r.Header
		if err != nil || !bytes.Equal(b, test.want) || h.Get("Content-Type") != "application/octet-stream" || h.Get("Content-Disposition") != "attachment" || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "no-store" {
			t.Fatalf("unsafe preview %v %v", h, err)
		}
	}
	s, auth, _ = previewWindow(t, "empty.txt", nil)
	if r := postPreview(t, s, auth, "bytes", `,"limit":4`, 200); r.ContentLength != 0 {
		t.Fatal("empty file not empty")
	}
}

func TestDocumentPreview(t *testing.T) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	if _, err := z.Create("report.txt"); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	s, auth, _ := previewWindow(t, "files.zip", buf.Bytes())
	r := postPreview(t, s, auth, "document", "", 200)
	var out struct{ Sections []struct{ Rows [][]string } }
	if json.NewDecoder(r.Body).Decode(&out) != nil || len(out.Sections) != 1 || len(out.Sections[0].Rows) != 1 || out.Sections[0].Rows[0][0] != "report.txt" {
		t.Fatal("missing zip listing")
	}
	s, auth, _ = previewWindow(t, "broken.zip", []byte("no zip"))
	r = postPreview(t, s, auth, "document", "", 400)
	if b, _ := io.ReadAll(r.Body); !strings.Contains(string(b), "invalid") {
		t.Fatal("wrong error")
	}
}

func TestPreviewLimitsBeforeReading(t *testing.T) {
	dir := localService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "HEAD" {
			t.Error("opened oversized file")
		}
		w.Header().Set("Content-Disposition", `attachment; filename="sample.zip"`)
		w.Header().Set("Content-Length", "67108865")
	})
	s := window(t, t.Context(), dir)
	auth := login(t, s)
	for _, mode := range []string{"bytes", "document"} {
		r := postPreview(t, s, auth, mode, "", 413)
		if b, _ := io.ReadAll(r.Body); !strings.Contains(string(b), "too_large") {
			t.Fatal("wrong error")
		}
	}
}

func mediaURL(t *testing.T, s *Server, auth *credentials) string {
	t.Helper()
	var out struct{ URL string }
	if err := json.NewDecoder(postPreview(t, s, auth, "media", "", 200).Body).Decode(&out); err != nil || !strings.HasPrefix(out.URL, "/api/media/") {
		t.Fatal("missing media ticket")
	}
	return out.URL
}

func TestMediaCapability(t *testing.T) {
	data := []byte("RIFF....WAVEheader and data")
	s, auth, cleared := previewWindow(t, "track.WAV", data)
	url := mediaURL(t, s, auth)
	play := func(method, site, dest string) *http.Request {
		req := request(t, s, method, url, "", nil)
		req.AddCookie(auth.cookie)
		if site != "" {
			req.Header.Set("Sec-Fetch-Site", site)
		}
		if dest != "" {
			req.Header.Set("Sec-Fetch-Dest", dest)
		}
		return req
	}
	perform(t, request(t, s, "GET", url, "", nil), 403)
	for _, from := range [][2]string{{"same-site", "audio"}, {"same-origin", "document"}, {"same-origin", "script"}, {"", ""}} {
		perform(t, play("GET", from[0], from[1]), 403)
	}
	r := play("GET", "same-origin", "audio")
	r.Header.Set("Range", "bytes=2-9")
	res := perform(t, r, 206)
	got, err := io.ReadAll(res.Body)
	if err != nil || !bytes.Equal(got, data[2:10]) || res.Header.Get("Content-Type") != "audio/wav" || res.Header.Get("Content-Range") != fmt.Sprintf("bytes 2-9/%d", len(data)) {
		t.Fatal("bad media range", res.Header)
	}
	if h := perform(t, play("HEAD", "same-origin", "audio"), 200); h.ContentLength != int64(len(data)) || h.Header.Get("Accept-Ranges") != "bytes" {
		t.Fatal("bad metadata")
	}
	r = play("GET", "", "")
	r.Header.Set("Origin", "http://"+s.host)
	perform(t, r, 200)
	r = play("GET", "same-origin", "audio")
	r.Header.Set("Range", "bytes=100-")
	perform(t, r, 416)
	perform(t, request(t, s, "DELETE", url, "", nil), 403)
	perform(t, request(t, s, "DELETE", url, "", auth), 204)
	perform(t, play("GET", "same-origin", "audio"), 403)
	url = mediaURL(t, s, auth)
	s.mu.Lock()
	s.media[strings.TrimPrefix(url, "/api/media/")].key.until = time.Now()
	s.mu.Unlock()
	perform(t, play("GET", "same-origin", "audio"), 403)
	url = mediaURL(t, s, auth)
	cleared.Store(true)
	perform(t, play("GET", "same-origin", "audio"), 409)
	postPreview(t, s, auth, "media", "", 409)
	cleared.Store(false)
	perform(t, play("GET", "same-origin", "audio"), 403)
}

func TestRevokeDuringMediaOpen(t *testing.T) {
	started := make(chan struct{})
	dir := localService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "bytes=4-9" {
			close(started)
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="track.wav"`)
		http.ServeContent(w, r, "track.wav", time.Time{}, strings.NewReader("RIFF....WAVEheader and data"))
	})
	s := window(t, t.Context(), dir)
	auth := login(t, s)
	url := mediaURL(t, s, auth)
	r := request(t, s, "GET", url, "", nil)
	r.AddCookie(auth.cookie)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("Sec-Fetch-Dest", "audio")
	r.Header.Set("Range", "bytes=4-9")
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-started:
		case <-t.Context().Done():
			return
		}
		s.revokeMedia(httptest.NewRecorder(), strings.TrimPrefix(url, "/api/media/"))
	}()
	perform(t, r, 403)
	<-done
}

func TestUntrustedMedia(t *testing.T) {
	for _, tc := range []struct{ name, head, want string }{
		{"bad.mp4", "<html><script>", ""},
		{"bad.mov", "#EXTM3U\nfile", ""},
		{"bad.mp3", "<svg", ""},
		{"bad.html", "RIFF....WAVE", ""},
		{"movie.mov", "\x00\x00\x00\x20ftypqt  ", "video/quicktime"},
		{"movie.mp4", "\x00\x00\x00\x14ftypisom", "video/mp4"},
		{"movie.webm", "\x1a\x45\xdf\xa3", "video/webm"},
		{"song.mp3", "ID3\x03", "audio/mpeg"},
		{"song.flac", "fLaC", "audio/flac"},
		{"song.ogg", "OggS", "audio/ogg"},
	} {
		if got := mediaType(tc.name, []byte(tc.head)); got != tc.want {
			t.Errorf("%s: %q", tc.name, got)
		}
	}
}

func TestMediaRenewalRequiresValidResponse(t *testing.T) {
	var corrupt atomic.Bool
	dir := localService(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="track.wav"`)
		if corrupt.Load() {
			io.WriteString(w, "bad")
			return
		}
		http.ServeContent(w, r, "track.wav", time.Time{}, strings.NewReader("RIFF....WAVEheader and data"))
	})
	s := window(t, t.Context(), dir)
	auth := login(t, s)
	url := mediaURL(t, s, auth)
	key := strings.TrimPrefix(url, "/api/media/")
	s.mu.Lock()
	ticket := s.media[key]
	until := ticket.key.until
	s.mu.Unlock()
	play := func(status int) {
		r := request(t, s, "GET", url, "", nil)
		r.AddCookie(auth.cookie)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Sec-Fetch-Dest", "audio")
		r.Header.Set("Range", "bytes=4-9")
		perform(t, r, status)
	}
	corrupt.Store(true)
	play(503)
	s.mu.Lock()
	if !ticket.key.until.Equal(until) {
		t.Error("invalid upstream renewed ticket")
	}
	s.expires = time.Now().Add(time.Minute)
	s.mu.Unlock()
	corrupt.Store(false)
	play(206)
	s.mu.Lock()
	defer s.mu.Unlock()
	if ticket.key.until.After(s.expires) {
		t.Error("ticket outlived window")
	}
	ticket.key.until = until
	if s.liveMedia(key, ticket, s.expires) || ticket.ctx.Err() == nil {
		t.Error("window expiry did not retire ticket")
	}
}
