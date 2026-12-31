package winlinks

import (
	"net/url"
	"strings"
	"unsafe"

	"github.com/kitehop-app/kitehop/internal/browser"
	"golang.org/x/sys/windows"
)

// Require runtime support for every restriction before the first Navigate.
// Query the exact derived interfaces rather than indexing past a base vtable.
func (p *page) configure() bool {
	ctl := p.controller.query("{97d418d5-a426-4e49-a151-e1a10f327d9e}") // Controller4
	defer ctl.release()
	if !ctl.setFlag(37, 0) {
		return false
	} // AllowExternalDrop
	base := p.controller.get(25)
	defer base.release()
	p.view = base.query("{7a626017-28be-49b2-b865-3ba2b3522d90}") // ICoreWebView2_18
	raw := p.view.get(3)
	defer raw.release()
	settings := raw.query("{183e7052-1d03-43a0-ab99-98e043b66b39}") // Settings5
	defer settings.release()
	// Web messages, script dialogs, dev tools, context menus, host objects,
	// built-in error pages, browser accelerators, password saving and autofill.
	for _, slot := range []int{6, 8, 12, 14, 16, 20, 24, 26, 28} {
		if !settings.setFlag(slot, 0) {
			return false
		}
	}
	return listen[accelerator](ctl, 19, p.key) &&
		listen[navigation](p.view, 7, p.starting) &&
		listen[navigation](p.view, 17, p.frame) &&
		listen[completed](p.view, 15, p.finished) &&
		listen[permission](p.view, 23, func(_ uintptr, args *object) { args.call(7, 2) }) && // DENY
		listen[failure](p.view, 25, func(uintptr, *object) { p.fail("failed") }) &&
		listen[popup](p.view, 44, p.newWindow) &&
		listen[responseReceived](p.view, 61, p.response) &&
		listen[download](p.view, 75, func(_ uintptr, args *object) {
			canceled := args.setFlag(5, 1) // Always cancel, even after the page has retired.
			args.call(9, 1)
			operation := args.get(3)
			defer operation.release()
			if !canceled {
				operation.call(18)
			}
			p.downloadResult(operation.text(9), canceled)
		}) &&
		listen[clientCert](p.view, 77, func(_ uintptr, args *object) { args.call(11, 1); args.call(13, 1) }) &&
		listen[authentication](p.view, 97, func(_ uintptr, args *object) { args.call(7, 1) }) &&
		listen[external](p.view, 117, func(_ uintptr, args *object) { args.call(7, 1) })
}

func withoutFragment(raw string) string {
	base, _, _ := strings.Cut(raw, "#")
	return base
}

// DownloadStarting may come before or after the navigation abort. Once
// an error is visible a later document event must never change its target.
func (p *page) downloadResult(target string, canceled bool) {
	if p.closed || p.status.Close || p.downloadSettled || p.status.Error == "unavailable" {
		return
	}
	if p.status.Error != "" {
		if withoutFragment(p.status.URL) != withoutFragment(target) {
			return
		}
		p.downloadSettled = true
		p.downloadCanceled = canceled
		if !canceled {
			p.status.Error = "failed"
		} else if p.hasBody {
			p.status.Error = "download"
		}
		return
	}
	p.downloadSettled = true
	p.downloadCanceled = canceled
	if !browser.ValidWebLink(target) {
		p.fail("failed")
		return
	}
	if withoutFragment(p.navigating) == withoutFragment(target) {
		target = p.navigating
	}
	p.status.URL = target
	if !canceled {
		p.fail("failed")
		return
	}
	p.fail("download")
}

func (p *page) newWindow(_ uintptr, args *object) {
	// Always suppress the popup. Only an explicit click may navigate the
	// current tab, after the callback returns and the host confirms visibility.
	if args.call(6, 1) && p.visible && args.number(8) != 0 {
		if target := args.text(3); browser.ValidWebLink(target) {
			p.follow = target
		}
	}
}

func (p *page) key(_ uintptr, args *object) {
	// The browser process is blocked during AcceleratorKeyPressed. Only
	// mark the request here. Sync will notify the host and retire the tab.
	if args.number(3) == 0 && args.number(4) == 'W' {
		down := func(key uintptr) bool { state, _, _ := getKeyState.Call(key); return state&0x8000 != 0 }
		if down(0x11) && !down(0x10) && !down(0x12) {
			args.call(8, 1)
			if p.visible {
				p.status.Close = true
			}
		}
	}
}

func (p *page) frame(_ uintptr, args *object) {
	target := args.text(3)
	if p.closed || p.status.Error != "" || target != "about:blank" && target != "about:srcdoc" && !browser.ValidWebLink(target) {
		args.call(8, 1)
	}
}

func (p *page) starting(_ uintptr, args *object) {
	target := args.text(3)
	var id uint64
	if p.closed || p.status.Error != "" || !browser.ValidWebLink(target) || !args.call(9, uintptr(unsafe.Pointer(&id))) {
		args.call(8, 1)
		return
	}
	p.follow = ""
	p.navigating = target
	p.attachment = false
	p.hasBody = false
	p.nav = id
	p.status.Loading = true
}

// A download aborts navigation before DownloadStarting is delivered.
// Read only the disposition on the matching main response, so the host can
// classify it without racing file scanning or relying on an arbitrary timer.
func (p *page) response(_ uintptr, args *object) {
	if p.closed || p.status.Error != "" || p.navigating == "" {
		return
	}
	req := args.get(3)
	defer req.release()
	if withoutFragment(req.text(3)) != withoutFragment(p.navigating) {
		return
	}
	resp := args.get(4)
	defer resp.release()
	status := resp.number(4)
	p.hasBody = status >= 200 && status < 300 && status != 204 && status != 205
	if !p.hasBody {
		p.attachment = false
		return
	}
	headers := resp.get(3)
	defer headers.release()
	switch headerKind(headers, "Content-Type") {
	case "application/octet-stream", "application/zip", "application/x-zip-compressed":
		p.attachment = true
	default:
		p.attachment = headerKind(headers, "Content-Disposition") == "attachment"
	}
}

func headerKind(headers *object, field string) string {
	name, _ := windows.UTF16PtrFromString(field)
	var value *uint16
	if !headers.call(5, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&value))) || value == nil {
		return ""
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(value))
	kind, _, _ := strings.Cut(windows.UTF16PtrToString(value), ";")
	return strings.ToLower(strings.TrimSpace(kind))
}

func (p *page) finished(_ uintptr, args *object) {
	var id uint64
	if p.closed || p.status.Error != "" || !args.call(5, uintptr(unsafe.Pointer(&id))) || id != p.nav {
		return
	}
	target := p.navigating
	p.navigating = ""
	p.status.Loading = false
	const canceled = 14 // OPERATION_CANCELED, e.g. the Stop button
	if args.number(3) != 0 || args.number(4) == canceled {
		return
	}
	if target != "" {
		p.status.URL = target
	}
	if p.attachment {
		p.fail("download")
	} else {
		p.fail("failed")
	}
}

func (p *page) navigate(action string) {
	target := p.follow
	p.follow = ""
	switch action {
	case "":
		if target != "" && !p.view.putText(5, target) {
			p.status.URL = target
			p.fail("failed")
		}

	case "back":
		if p.view.number(38) != 0 {
			p.view.call(40)
		}
	case "forward":
		if p.view.number(39) != 0 {
			p.view.call(41)
		}
	case "reload":
		if !p.view.call(31) {
			p.fail("failed")
		}
	case "stop":
		p.view.call(43)
		p.status.Loading = false
	}
}

// A page may replace its URL with a fragment longer than the host limit.
// Never keep the previous site's address in the toolbar.
func toolbarURL(raw string) string {
	if browser.ValidWebLink(raw) {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return ""
	}
	origin := u.Scheme + "://" + u.Host + "/"
	if browser.ValidWebLink(origin) {
		return origin
	}
	return ""
}
func (p *page) update() {
	raw := p.view.text(4)
	if raw != "about:blank" || !p.status.Loading {
		p.status.URL = toolbarURL(raw)
		if p.status.URL == "" {
			p.fail("failed")
		}
	}
	p.status.Back = p.view.number(38) != 0
	p.status.Forward = p.view.number(39) != 0
}
