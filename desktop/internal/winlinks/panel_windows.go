package winlinks

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"unsafe"

	"github.com/kitehop-app/kitehop/internal/browser"
	"github.com/wailsapp/go-webview2/pkg/combridge"
	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

// The shell and WebView2 dispatch to the same STA. No callbacks enter
// another message loop, and only Sync can reveal a child window.
var panels = map[uintptr]*panel{}

type panel struct {
	owner          uintptr
	pages          map[string]*page
	env            *object // ICoreWebView2Environment10
	closed, failed bool
}
type page struct {
	navigating                                             string
	attachment, hasBody, downloadSettled, downloadCanceled bool
	follow                                                 string
	hwnd                                                   uintptr
	controller, view                                       *object
	status                                                 browser.WebStatus
	pending, visible, closed, stopped                      bool
	nav                                                    uint64
}

func newPanel(owner uintptr) *panel {
	w := &panel{owner: owner, pages: make(map[string]*page)}
	// Keep web storage outside both the Wails profile and the device store.
	cache, err := os.UserCacheDir()
	if err != nil || !filepath.IsAbs(cache) || runtime.GOARCH != "amd64" {
		w.failed = true
		return w
	}
	if err := webviewloader.CreateCoreWebView2EnvironmentWithOptions(w,
		webviewloader.WithUserDataFolder(filepath.Join(cache, "KiteHop", "SitePreview")),
		webviewloader.WithAllowSingleSignOnUsingOSPrimaryAccount(false)); err != nil {
		w.failed = true
	}
	return w
}

func (w *panel) EnvironmentCompleted(hr webviewloader.HRESULT, env *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
	if !w.closed {
		if hr >= 0 {
			w.env = (*object)(unsafe.Pointer(env)).query("{ee0eb9df-6f12-46ce-b53f-3f47b9c928e0}")
		}
		w.failed = w.env == nil
	}
	return 0
}

func (w *panel) create(p *page) bool {
	options := w.env.get(20) // CreateCoreWebView2ControllerOptions
	defer options.release()
	// Require InPrivate even when the runtime already has a profile.
	if !options.putText(4, "SitePreview") || !options.setFlag(6, 1) {
		return false
	}
	class, _ := windows.UTF16PtrFromString("STATIC")
	const child = 0x40000000 | 0x04000000 | 0x02000000 // WS_CHILD, CLIPSIBLINGS, CLIPCHILDREN
	p.hwnd, _, _ = createWindow.Call(0, uintptr(unsafe.Pointer(class)), 0, child, 0, 0, 1, 1, w.owner, 0, 0, 0)
	if p.hwnd == 0 {
		return false
	}
	handler := combridge.New[created](p.ready)
	defer handler.Close()
	p.pending = true
	return w.env.call(21, p.hwnd, uintptr(unsafe.Pointer(options)), handler.Ref())
}

func (p *page) ready(hr uintptr, controller *object) {
	if p.closed || p.status.Error != "" || p.status.Close {
		controller.call(24) // Close a controller delivered after tab retirement.
		return
	}
	if int32(hr) < 0 || controller == nil {
		p.fail("unavailable")
		return
	}
	controller.call(1) // AddRef to keep the borrowed controller after this callback
	p.controller = controller
	// Creation can finish while this tab is already in the background.
	if !controller.setFlag(4, 0) || !p.configure() {
		p.fail("unavailable")
		return
	}
	if !p.view.putText(5, p.status.URL) {
		p.fail("failed")
	}
}

func (p *page) hide() {
	p.follow = ""
	if p.hwnd != 0 && p.visible {
		showWindow.Call(p.hwnd, 0)
		p.controller.call(4, 0)
		p.visible = false
	}
}

func (p *page) fail(code string) {
	if p.closed || p.status.Error != "" {
		return
	}

	p.status.Error = code
	p.status.Loading = false
	p.hide()
	if p.view != nil {
		p.view.call(84, 1) // IsMuted
		p.view.call(43)    // Stop outstanding navigation, including subframes.
	}
}

func (p *page) close() {
	p.closed = true
	p.hide()
	p.controller.call(24)
	p.view.release()
	p.controller.release()
	p.controller = nil
	p.view = nil
	if p.hwnd != 0 {
		destroyWindow.Call(p.hwnd)
		p.hwnd = 0
	}
}

// Close retires an owner's controllers before destruction of the host HWND.
func Close(owner unsafe.Pointer) {
	key := uintptr(owner)
	if w := panels[key]; w != nil {
		delete(panels, key)
		w.closed = true
		for _, p := range w.pages {
			p.close()
		}
		w.env.release()
		w.env = nil
	}
}

var (
	user32        = windows.NewLazySystemDLL("user32.dll")
	createWindow  = user32.NewProc("CreateWindowExW")
	showWindow    = user32.NewProc("ShowWindow")
	destroyWindow = user32.NewProc("DestroyWindow")
	getClientRect = user32.NewProc("GetClientRect")
	setWindowPos  = user32.NewProc("SetWindowPos")
	getKeyState   = user32.NewProc("GetKeyState")
)

func pixels(client windows.Rect, b [4]float64) (windows.Rect, bool) {
	for _, v := range b {
		if math.IsNaN(v) || v < 0 || v > 1 {
			return windows.Rect{}, false
		}
	}
	if b[1] == 0 || b[0]+b[2] > 1.000001 || b[1]+b[3] > 1.000001 {
		return windows.Rect{}, false
	}
	width, height := float64(client.Right), float64(client.Bottom)
	r := windows.Rect{Left: int32(math.Ceil(width * b[0])), Top: int32(math.Ceil(height * b[1])),
		Right: int32(math.Floor(width * min(1, b[0]+b[2]))), Bottom: int32(math.Floor(height * min(1, b[1]+b[3])))}
	return r, r.Right > r.Left && r.Bottom > r.Top && r.Top > 0
}

func (p *page) place(r windows.Rect) bool {
	child := windows.Rect{Right: r.Right - r.Left, Bottom: r.Bottom - r.Top}
	if !p.controller.call(6, uintptr(unsafe.Pointer(&child))) {
		return false
	}
	const noActivate = 0x10
	ok, _, _ := setWindowPos.Call(p.hwnd, 0, uintptr(r.Left), uintptr(r.Top), uintptr(child.Right), uintptr(child.Bottom), noActivate)
	if ok == 0 || !p.controller.call(23) {
		return false
	}
	if !p.visible {
		if !p.controller.call(4, 1) {
			return false
		}
		p.visible = true
		showWindow.Call(p.hwnd, 8) // SW_SHOWNA
	}
	return true
}

// Sync consumes an already ordered, authenticated snapshot of the host tabs.
func Sync(owner unsafe.Pointer, req browser.WebPanel) browser.WebStatus {
	if len(req.Pages) == 0 {
		Close(owner)
		return browser.WebStatus{}
	}
	key := uintptr(owner)
	w := panels[key]
	if w != nil && w.failed && req.Action == "reload" && req.Active != "" {
		Close(owner)
		w = nil
	}
	if w == nil {
		if req.Active == "" {
			return browser.WebStatus{}
		}
		if owner == nil {
			return browser.WebStatus{Error: "unavailable"}
		}
		w = newPanel(key)
		panels[key] = w
	}
	for id, p := range w.pages {
		retry := id == req.Active && (p.status.Error != "" || p.stopped) && req.Action == "reload"
		if !slices.Contains(req.Pages, id) || retry {
			if retry && (p.status.Error == "failed" || p.stopped) && browser.ValidWebLink(p.status.URL) {
				req.URL = p.status.URL
			}
			p.close()
			delete(w.pages, id)
		} else if id != req.Active {
			p.hide()
		}
	}
	if req.Active == "" {
		return browser.WebStatus{}
	}
	// Repeated polls must not recreate a failed environment.
	if w.failed {
		return browser.WebStatus{Error: "unavailable"}
	}
	var client windows.Rect
	got, _, _ := getClientRect.Call(key, uintptr(unsafe.Pointer(&client)))
	r, valid := pixels(client, req.Bounds)
	if got == 0 || !valid || !slices.Contains(req.Pages, req.Active) || !browser.ValidWebLink(req.URL) {
		if p := w.pages[req.Active]; p != nil {
			p.hide()
		}
		return browser.WebStatus{Error: "failed"}
	}
	p := w.pages[req.Active]
	if p == nil {
		p = &page{status: browser.WebStatus{URL: req.URL, Loading: true}}
		w.pages[req.Active] = p
	}
	if req.Action == "stop" && p.status.Loading {
		// Before the first commit there is no previous document to return to.
		// Retire pending creation too, so a late callback cannot restart it.
		if source := p.view.text(4); source == "" || source == "about:blank" {
			p.close()
			p = &page{status: browser.WebStatus{URL: p.status.URL}, stopped: true}
			w.pages[req.Active] = p
		}
	}
	if p.status.Error != "" || p.status.Close || p.stopped {
		p.hide()
		return p.status
	}
	if w.env != nil && !p.pending {
		if !w.create(p) {
			p.fail("unavailable")
		}
	} else if p.view != nil {
		p.navigate(req.Action)
		if p.status.Error != "" {
			return p.status
		}
		p.update()
		if p.status.Error == "" && !p.place(r) {
			p.fail("failed")
		}
	}
	return p.status
}
