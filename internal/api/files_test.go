package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestAttachmentRoundTrip(t *testing.T) {
	ctx := t.Context()
	s := testServer(t, ctx)
	call(t, s, "POST", "/init", Input{Name: "test"})
	device := id(s.n.ID())
	do := func(method, path, body string, code int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/octet-stream")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("status %d, want %d", w.Code, code)
		}
		return w
	}
	path := "/files?name=" + url.QueryEscape("../untrusted\\evil\n.html") + "&device="
	do("POST", path+"old", "test", 409)
	do("POST", path+device+"&caption="+strings.Repeat("a", 2049), "test", 400)
	for _, body := range []string{"", "<html>unsafe</html>"} {
		w := do("POST", path+device+"&caption=test", body, 200)
		var result Result
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.ID) != 64 {
			t.Fatal(err)
		}
		key := "/files/" + result.ID
		content := key + "/content?device=" + device
		do("GET", key+"/content?device=retired", "", 409)
		w = do("GET", content, "", 200)
		if w.Body.String() != body || w.Header().Get("Content-Type") != "application/octet-stream" || w.Header().Get("Content-Disposition") != "attachment; filename=evil.html" {
			t.Fatal("unsafe attachment", w.Header())
		}
		var list FileList
		if err := json.Unmarshal(do("GET", "/files", "", 200).Body.Bytes(), &list); err != nil || len(list.Files) != 1 || list.Device != device || list.Usage != 0 {
			t.Fatal(list, err)
		}
		f := list.Files[0]
		if !f.Complete || !f.Local || *f.Size != uint64(len(body)) || f.State != "ready" {
			t.Fatal(f)
		}
		do("POST", key+"/clear", `{"device":"old"}`, 409)
		do("GET", content, "", 200)
		do("POST", key+"/clear", `{"device":"`+device+`"}`, 200)
		do("GET", content, "", 400)
		do("POST", key+"/fetch", `{"device":"`+device+`"}`, 200)
		do("DELETE", "/messages/"+result.ID, "", 200)
		do("POST", key+"/fetch", `{"device":"`+device+`"}`, 400)
	}
}

func TestShutdownInterruptsStagedUpload(t *testing.T) {
	s := testServer(t, t.Context())
	call(t, s, "POST", "/init", Input{Name: "test"})
	device := id(s.n.ID())
	entered := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = &observedBody{r.Body, entered}
		s.ServeHTTP(w, r)
	}))
	defer server.Close()
	pr, pw := io.Pipe()
	defer pw.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		res, err := server.Client().Post(server.URL+"/files?name=a&device="+device, "application/octet-stream", pr)
		if err == nil {
			res.Body.Close()
		}
	}()
	if _, err := pw.Write(bytes.Repeat([]byte("a"), 100)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("upload did not start")
	}
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown stalled waiting for upload")
	}
	pw.Close()
	<-done
}

type observedBody struct {
	io.ReadCloser
	entered chan struct{}
}

func (r *observedBody) Read(p []byte) (int, error) {
	if r.entered != nil {
		close(r.entered)
		r.entered = nil
	}
	return r.ReadCloser.Read(p)
}
