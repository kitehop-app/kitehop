package browser

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

var fileID = strings.Repeat("a", 64)
var deviceID = strings.Repeat("b", 64)
var fileURL = "/api/files/" + fileID
var actionBody = `{"device":"` + deviceID + `"}`

func fileService(t *testing.T) string {
	return localService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("X-KiteHop") != "" {
			t.Error("leaked window authorization")
		}
		if r.URL.Path == "/files" && r.Method == "POST" {
			if r.Header.Get("Content-Type") != "application/octet-stream" {
				t.Error("missing file type")
			}
			if n, err := io.Copy(io.Discard, r.Body); err != nil || n != 7<<20 {
				t.Error(n, err)
			}
			io.WriteString(w, `{"id":"sent"}`)
			return
		}
		if r.RequestURI != "/files/"+fileID+"/content?device="+deviceID {
			t.Error("unexpected file request")
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="../test.html"`)
		w.Header().Set("Content-Length", "3")
		w.Header().Set("Content-Type", "text/html")
		if r.Method == "GET" {
			io.WriteString(w, "abc")
		}
	})
}

func TestDownloadTickets(t *testing.T) {
	s := window(t, t.Context(), fileService(t))
	auth := login(t, s)
	perform(t, request(t, s, "POST", fileURL+"/export", actionBody, nil), 403)
	perform(t, request(t, s, "GET", fileURL+"/content", "", auth), 404)
	perform(t, request(t, s, "POST", fileURL+"/export", `{"path":"unsafe"}`, auth), 400)
	ticket := func() string {
		r := perform(t, request(t, s, "POST", fileURL+"/export", actionBody, auth), 200)
		var v struct{ URL string }
		if err := json.NewDecoder(r.Body).Decode(&v); err != nil || !strings.HasPrefix(v.URL, "/api/download/") {
			t.Fatal("bad download link")
		}
		return v.URL
	}
	path := ticket()
	perform(t, request(t, s, "GET", path, "", nil), 403)
	r := request(t, s, "GET", path, "", auth)
	r.Header.Set("Sec-Fetch-Site", "same-site")
	perform(t, r, 403)
	get := func() *http.Request {
		r := request(t, s, "GET", path, "", nil)
		r.AddCookie(auth.cookie)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		return r
	}
	resp := perform(t, get(), 200)
	b, err := io.ReadAll(resp.Body)
	if err != nil || string(b) != "abc" || resp.Header.Get("Content-Disposition") != "attachment; filename=test.html" || resp.Header.Get("Content-Type") != "application/octet-stream" {
		t.Fatal("unsafe content response", err)
	}
	perform(t, get(), 403)
	path = ticket()
	s.mu.Lock()
	s.expires = time.Now()
	s.mu.Unlock()
	perform(t, get(), 403)
}

func TestNativeExportAndStreamingUpload(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "save")
	s, err := StartWithSave(t.Context(), fileService(t), fstest.MapFS{"index.html": {}}, func(name string) (string, error) {
		if name != "test.html" {
			t.Errorf("unsafe name %q", name)
		}
		return dest, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	auth := login(t, s)
	r := request(t, s, "POST", "/api/files?name=file&device="+deviceID, strings.Repeat("x", 7<<20), auth)
	r.Header.Set("Content-Type", "application/octet-stream")
	perform(t, r, 200)
	export := func() *http.Request { return request(t, s, "POST", fileURL+"/export", actionBody, auth) }
	res := perform(t, export(), 200)
	if b, _ := io.ReadAll(res.Body); string(b) != "{}" {
		t.Error("leaked local path")
	}
	if b, err := io.ReadAll(perform(t, export(), 409).Body); err != nil || !strings.Contains(string(b), "file_exists") {
		t.Error("missing conflict warning", err)
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != "abc" {
		t.Fatal(err)
	}
}

func TestEarlyRejectionInterruptsUpload(t *testing.T) {
	dir := localService(t, func(w http.ResponseWriter, r *http.Request) {
		// Decline before consuming the request body.
		fail(w, 409, "expired")
	})
	s := window(t, t.Context(), dir)
	auth := login(t, s)
	c, err := net.Dial("tcp", s.host)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	_, err = fmt.Fprintf(c, "POST /api/files?name=slow&device=%s HTTP/1.1\r\nHost: %s\r\nOrigin: http://%s\r\nX-KiteHop: %s\r\nCookie: %s=%s\r\nContent-Type: application/octet-stream\r\nContent-Length: 8388608\r\n\r\npartial", deviceID, s.host, s.host, auth.key, auth.cookie.Name, auth.cookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 409 {
		t.Fatal("lost early response", res.StatusCode)
	}
	resp := perform(t, request(t, s, "POST", fileURL+"/export", actionBody, auth), 409)
	if data, _ := io.ReadAll(resp.Body); !strings.Contains(string(data), "expired") {
		t.Fatal("lost expiry")
	}
}

func TestCloseWhileChoosingDestination(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	s, err := StartWithSave(t.Context(), fileService(t), fstest.MapFS{"index.html": {}}, func(string) (string, error) {
		close(entered)
		<-release
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	req := request(t, s, "POST", fileURL+"/export", actionBody, login(t, s))
	done := make(chan struct{})
	go func() {
		defer close(done)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no save dialog")
	}
	stopped := make(chan error, 1)
	go func() { stopped <- s.Close() }()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("close waited for the dialog")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("window request remained open")
	}
}
