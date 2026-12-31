package winlinks

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/kitehop-app/kitehop/internal/browser"
	"golang.org/x/sys/windows"
)

// Run explicitly in a disposable Windows session with a scratch profile.
// Only loopback pages and the test's own hidden parent HWND are involved.
func TestPrivatePanel(t *testing.T) {
	if os.Getenv("KITEHOP_WINDOWS_PANEL_TEST") != "1" || runtime.GOARCH != "amd64" {
		t.Skip("requires WebView2 and a disposable Windows profile")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
		t.Fatal(err)
	}
	defer windows.CoUninitialize()
	class, _ := windows.UTF16PtrFromString("STATIC")
	hwnd, _, err := createWindow.Call(0, uintptr(unsafe.Pointer(class)), 0, 0x80000000, 0, 0, 840, 600, 0, 0, 0, 0)
	if hwnd == 0 {
		t.Fatal(err)
	}
	defer destroyWindow.Call(hwnd)
	owner := *(*unsafe.Pointer)(unsafe.Pointer(&hwnd))
	var seen, unexpected, retry, slow, resumeSlow atomic.Bool
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<title>Test</title><script>
 let exposed=!!window._wails||!!sessionStorage.length||!!document.cookie
 try{if(window.chrome?.webview?.hostObjects?.sync?.kitehop)exposed=true}catch{}
 fetch(exposed ? '/unexpected' : '/ok')
 window.open('/unexpected')
 </script>`)
		case "/ok":
			seen.Store(true)
		case "/unexpected":
			unexpected.Store(true)
		case "/go":
			http.Redirect(w, r, "/second", 302)
		case "/temporarily-offline":
			if !retry.Load() {
				panic(http.ErrAbortHandler)
			}
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<title>Recovered</title>")
		case "/missing":
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", "attachment; filename=error.txt")
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, "missing")
		case "/slow":
			if resumeSlow.Load() {
				w.Header().Set("Content-Type", "text/html")
				fmt.Fprint(w, "<title>Resumed</title>")
				return
			}
			slow.Store(true)
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
			return
		case "/binary":
			w.Header().Set("Content-Type", "application/octet-stream")
			fmt.Fprint(w, "binary")
		case "/download":
			w.Header().Set("Content-Disposition", "attachment; filename=fixture.txt")
			fmt.Fprint(w, "sample")
		default:
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<title>Test</title>")
		}
	}))
	defer site.Close()
	defer Close(owner)
	peek := user32.NewProc("PeekMessageW")
	translate := user32.NewProc("TranslateMessage")
	dispatch := user32.NewProc("DispatchMessageW")
	pump := func() {
		var msg [8]uintptr
		for i := 0; i < 80; i++ {
			ptr := uintptr(unsafe.Pointer(&msg))
			if ok, _, _ := peek.Call(ptr, 0, 0, 0, 1); ok == 0 {
				break
			}
			translate.Call(ptr)
			dispatch.Call(ptr)
		}
		time.Sleep(10 * time.Millisecond)
	}
	req := browser.WebPanel{Pages: []string{"a", "b"}, Active: "a", URL: site.URL + "/start", Bounds: [4]float64{.25, .25, .75, .75}}
	wait := func(stage string, ready func(browser.WebStatus) bool) {
		t.Helper()
		limit := time.Now().Add(15 * time.Second)
		for time.Now().Before(limit) {
			pump()
			status := Sync(owner, req)
			if ready(status) {
				return
			}
			if status.Error != "" {
				t.Fatalf("%s: %s", stage, status.Error)
			}
		}
		t.Fatalf("timed out at %s", stage)
	}
	at := func(path string) func(browser.WebStatus) bool {
		return func(status browser.WebStatus) bool { return !status.Loading && status.URL == site.URL+path }
	}
	failed := &panel{owner: hwnd, failed: true}
	panels[hwnd] = failed
	for range 2 {
		if state := Sync(owner, req); state.Error != "unavailable" || panels[hwnd] != failed || failed.closed {
			t.Fatal("a poll retried an unavailable environment")
		}
	}
	req.Action = "reload"
	Sync(owner, req)
	req.Action = ""
	if !failed.closed || panels[hwnd] == failed {
		t.Fatal("explicit retry did not retire environment")
	}
	wait("load", func(s browser.WebStatus) bool { return at("/start")(s) && seen.Load() })
	a := panels[hwnd].pages["a"]
	if !a.visible || a.controller.number(3) != 1 {
		t.Fatal("first child not visible")
	}
	if !a.view.putText(5, site.URL+"/go") {
		t.Fatal("redirect request")
	}
	wait("redirect", func(s browser.WebStatus) bool { return at("/second")(s) && s.Back })
	req.Active = "b"
	req.URL = site.URL + "/other"
	wait("second tab", at("/other"))
	b := panels[hwnd].pages["b"]
	if a.visible || a.controller.number(3) != 0 || a.hwnd == b.hwnd {
		t.Fatal("inactive page still visible or reused")
	}
	req.Active = ""
	Sync(owner, req)
	if b.visible {
		t.Fatal("obscured page still visible")
	}
	req.Active = "a"
	req.Pages = []string{"a"}
	req.URL = site.URL + "/start"
	req.Bounds = [4]float64{.5, .1, .5, .9}
	wait("restore history", at("/second"))
	if !b.closed || b.hwnd != 0 {
		t.Fatal("retired page still present")
	}
	var bounds windows.Rect
	if !a.controller.call(5, uintptr(unsafe.Pointer(&bounds))) || bounds.Right != 420 || bounds.Bottom != 540 {
		t.Fatal("bounds", bounds)
	}
	req.Action = "back"
	Sync(owner, req)
	req.Action = ""
	wait("back", func(s browser.WebStatus) bool { return at("/start")(s) && s.Forward })
	req.Action = "forward"
	Sync(owner, req)
	req.Action = ""
	wait("forward", at("/second"))
	if !a.view.putText(5, site.URL+"/download#anchor") {
		t.Fatal("download request")
	}
	wait("download", func(s browser.WebStatus) bool { return s.Error == "download" })
	deadline := time.Now().Add(5 * time.Second)
	for !a.downloadCanceled && time.Now().Before(deadline) {
		pump()
	}
	if !a.downloadCanceled {
		t.Fatal("download not canceled")
	}
	if a.status.URL != site.URL+"/download#anchor" {
		t.Fatal("download reused referring URL")
	}
	if a.visible || unexpected.Load() || a.view.number(83) != 1 {
		t.Fatal("popup, bridge or failed hide")
	}
	req.Action = "reload"
	Sync(owner, req)
	req.Action = ""
	wait("retry", at("/start"))
	next := panels[hwnd].pages["a"]
	if !next.view.putText(5, site.URL+"/temporarily-offline") {
		t.Fatal("start failed navigation")
	}
	wait("failed navigation", func(s browser.WebStatus) bool { return s.Error == "failed" })
	if next.status.URL != site.URL+"/temporarily-offline" || next.visible {
		t.Fatal("failure reused previous page")
	}
	retry.Store(true)
	req.Action = "reload"
	Sync(owner, req)
	req.Action = ""
	wait("resume failed navigation", at("/temporarily-offline"))
	recovered := panels[hwnd].pages["a"]
	if !recovered.view.putText(5, site.URL+"/binary") {
		t.Fatal("binary navigation")
	}
	wait("binary", func(status browser.WebStatus) bool { return status.Error == "download" })
	if recovered.status.URL != site.URL+"/binary" {
		t.Fatal("wrong binary URL")
	}
	deadline = time.Now().Add(5 * time.Second)
	for !recovered.downloadCanceled && time.Now().Before(deadline) {
		pump()
	}
	if !recovered.downloadCanceled {
		t.Fatal("unblocked binary download")
	}
	req.Active = "missing"
	req.URL = site.URL + "/missing"
	req.Pages = []string{"missing"}
	wait("binary HTTP error", func(s browser.WebStatus) bool { return s.Error == "failed" && s.URL == site.URL+"/missing" })
	req.Active = "slow"
	req.URL = site.URL + "/slow"
	req.Pages = []string{"slow"}
	Sync(owner, req)
	req.Active = ""
	Sync(owner, req)
	wait("background initialization", func(browser.WebStatus) bool { return slow.Load() })
	background := panels[hwnd].pages["slow"]
	if background.controller == nil || background.controller.number(3) != 0 {
		t.Fatal("unselected controller shown")
	}
	req.Active = "slow"
	req.Action = "stop"
	paused := Sync(owner, req)
	req.Action = ""
	if paused.URL != site.URL+"/slow" || paused.Error != "" || paused.Loading || !background.closed {
		t.Fatal("stop lost URL or left uncommitted navigation")
	}
	resumeSlow.Store(true)
	req.URL = site.URL + "/start"
	req.Action = "reload"
	Sync(owner, req)
	req.Action = ""
	wait("reload after stop", at("/slow"))
	if unexpected.Load() {
		t.Fatal("unsolicited external launch")
	}
	Close(owner)
	if panels[hwnd] != nil {
		t.Fatal("leaked owner")
	}
	Sync(owner, req)
	Close(owner)
	for i := 0; i < 30; i++ {
		pump()
	}
	if panels[hwnd] != nil {
		t.Fatal("late callback reopened host")
	}
}

func TestStableDownloadTarget(t *testing.T) {
	const target = "https://example.test/file"
	const original = target + "#anchor"
	for _, state := range []string{"failed", "download", "unavailable"} {
		p := &page{status: browser.WebStatus{URL: original, Error: state}}
		p.downloadResult("https://other.test/unrelated", true)
		if p.status.Error != state || p.status.URL != original {
			t.Fatal("changed failed page", state)
		}
	}
	p := &page{navigating: original}
	p.downloadResult(target, true)
	p.downloadResult("https://other.test/unrelated", true)
	if p.status.URL != original || p.status.Error != "download" {
		t.Fatal("lost fragment or replaced destination")
	}
	p = &page{status: browser.WebStatus{URL: original, Error: "download"}}
	p.downloadResult(target, false)
	if p.status.Error != "failed" || p.status.URL != original {
		t.Fatal("cancellation failure ignored")
	}
}
