//go:build darwin && cgo

package maclinks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/browser"
)

// Exercise AppKit and WebKit on the main thread of an isolated process.
// Serve only synthetic loopback pages, without displaying a window.
func TestWebPanel(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "links")
	compile := exec.Command("xcrun", "clang", "-fobjc-arc", "-fblocks", "-framework", "Cocoa",
		"-framework", "WebKit", "testdata/window.m", "-o", bin)
	if out, err := compile.CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v\n%s", err, out)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			if r.Header.Get("Cookie") != "" {
				t.Error("first request reused cookies")
			}
			http.Redirect(w, r, "/first", http.StatusFound)
		case "/first":
			w.Header().Set("Set-Cookie", "fixture=1")
			fmt.Fprint(w, `<!doctype html><title>First</title>
				<a id="next" target="_blank" href="/second">Next</a>`)
		case "/second":
			fmt.Fprint(w, `<!doctype html><title>Second</title>
				<a id="file" href="/attachment">Download</a>
				<a id="blocked" href="kitehop-test:blocked">Blocked</a>`)
		case "/attachment":
			w.Header().Set("Content-Disposition", "attachment; filename=test.html")
			fmt.Fprint(w, "<!doctype html><title>Attachment</title>")
		case "/out":
			http.Redirect(w, r, "http://localhost:"+r.URL.Query().Get("port")+"/form", http.StatusFound)
		case "/form":
			fmt.Fprint(w, `<!doctype html><title>Form</title>
				<form method="GET"><input name="a" value="one two"></form>`)
		case "/sent":
			if r.Method != "GET" || r.URL.Query().Get("a") != "one two" {
				t.Error("GET form changed during navigation")
			}
			fmt.Fprint(w, "<!doctype html><title>Sent</title>")
		case "/empty":
			w.WriteHeader(http.StatusNoContent)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/hold":
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	input, err := json.Marshal(browser.WebPanel{
		Seq: 1, Active: "one", Pages: []string{"one", "two"}, URL: server.URL + "/start",
		Bounds: [4]float64{0.5, 0.125, 0.5, 0.625},
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, bin, server.URL, string(input))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("run fixture: %v\n%s", err, stderr.String())
	}
	var status browser.WebStatus
	if err := json.Unmarshal(out, &status); err != nil {
		t.Fatal(err)
	}
	if status != (browser.WebStatus{URL: server.URL + "/second", Back: true}) {
		t.Fatalf("unexpected panel status: %+v", status)
	}
}
