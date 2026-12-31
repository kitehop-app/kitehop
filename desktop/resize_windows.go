package main

import (
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows"
)

var copyRect = windows.NewLazySystemDLL("user32.dll").NewProc("CopyRect")

// Wails normally makes the entire frameless window client area. Leave just the
// system sizing frame outside both WebView2 children, so Windows owns edge and
// corner hit testing. The thin top edge stays visible for vertical resizing.
func resizeFrame(hwnd uintptr, msg uint32, _ uintptr, lParam uintptr) (uintptr, bool) {
	if msg != w32.WM_NCCALCSIZE || lParam == 0 {
		return 0, false
	}
	const mask = w32.WS_THICKFRAME | w32.WS_CHILD | w32.WS_POPUP | w32.WS_MAXIMIZE | w32.WS_MINIMIZE
	if w32.GetWindowLongPtr(hwnd, w32.GWL_STYLE)&mask != w32.WS_THICKFRAME {
		return 0, false // Keep Wails' work area and fullscreen screenshot handling.
	}
	// Both forms of WM_NCCALCSIZE start with the proposed RECT. Only change
	// that rectangle, even when it is followed by the rest of NCCALCSIZE_PARAMS.
	var r w32.RECT
	if ok, _, _ := copyRect.Call(uintptr(unsafe.Pointer(&r)), lParam); ok == 0 {
		return 0, false
	}
	metric := w32.GetSystemMetrics
	if w32.HasGetDpiForWindowFunc() && w32.HasGetSystemMetricsForDpiFunc() {
		if dpi := w32.GetDpiForWindow(hwnd); dpi != 0 {
			metric = func(index int) int { return w32.GetSystemMetricsForDpi(index, dpi) }
		}
	}
	// Creation can precede the minimum-size constraints.
	padding := metric(w32.SM_CXPADDEDBORDER)
	dx := min(int32(metric(w32.SM_CXSIZEFRAME)+padding), (r.Right-r.Left)/2)
	dy := min(int32(metric(w32.SM_CYSIZEFRAME)+padding), (r.Bottom-r.Top)/2)
	r.Left, r.Right = r.Left+dx, r.Right-dx
	r.Top, r.Bottom = r.Top+dy, r.Bottom-dy
	ok, _, _ := copyRect.Call(lParam, uintptr(unsafe.Pointer(&r)))
	return 0, ok != 0
}
