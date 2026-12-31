package main

import (
	"runtime"
	"testing"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/w32"
)

func TestFramelessResize(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	class := w32.MustStringToUTF16Ptr("STATIC")
	hwnd := w32.CreateWindowEx(0, class, nil, w32.WS_OVERLAPPEDWINDOW, 0, 0, 800, 600, 0, 0, 0, nil)
	if hwnd == 0 {
		t.Fatal("create hidden window")
	}
	defer w32.DestroyWindow(hwnd)
	child := w32.CreateWindowEx(0, class, nil, w32.WS_CHILD|w32.WS_THICKFRAME, 0, 0, 400, 300, hwnd, 0, 0, nil)
	if child == 0 {
		t.Fatal("create child")
	}
	defer w32.DestroyWindow(child)
	hook := (&shell{}).options(false).Windows.WndProcInterceptor
	if hook == nil {
		t.Fatal("missing resize hook")
	}
	if _, handled := hook(hwnd, w32.WM_NCCALCSIZE, 1, 0); handled {
		t.Fatal("nil rect")
	}

	// Keep both the old window and old client rectangles intact.
	type calcParams struct {
		rects [3]w32.RECT
		pos   *w32.WINDOWPOS
	}
	outer := w32.RECT{Left: -900, Top: 50, Right: -100, Bottom: 650}
	params := &calcParams{rects: [3]w32.RECT{outer, outer, outer}, pos: &w32.WINDOWPOS{}}
	var pin runtime.Pinner
	pin.Pin(params)
	pin.Pin(params.pos)
	defer pin.Unpin()
	ptr := uintptr(unsafe.Pointer(params))
	metric := w32.GetSystemMetrics
	if w32.HasGetDpiForWindowFunc() && w32.HasGetSystemMetricsForDpiFunc() {
		if dpi := w32.GetDpiForWindow(hwnd); dpi != 0 {
			metric = func(i int) int { return w32.GetSystemMetricsForDpi(i, dpi) }
		}
	}
	pad := metric(w32.SM_CXPADDEDBORDER)
	want := outer
	w32.InflateRect(&want, -metric(w32.SM_CXSIZEFRAME)-pad, -metric(w32.SM_CYSIZEFRAME)-pad)
	for _, tc := range []struct{ outer, want w32.RECT }{
		{outer, want},
		{w32.RECT{Right: 4, Bottom: 3}, w32.RECT{Left: 2, Top: 1, Right: 2, Bottom: 2}},
		{},
	} {
		for _, form := range []uintptr{0, 1} {
			params.rects[0] = tc.outer
			expected := *params
			expected.rects[0] = tc.want
			code, handled := hook(hwnd, w32.WM_NCCALCSIZE, form, ptr)
			if code != 0 || !handled || *params != expected {
				t.Fatalf("form %d: got %v, want %v", form, params.rects, expected.rects)
			}
		}
	}
	params.rects[0] = outer
	for _, tc := range []struct {
		window, style uintptr
		msg           uint32
	}{
		{hwnd, w32.WS_OVERLAPPEDWINDOW, w32.WM_NCHITTEST},
		{hwnd, w32.WS_OVERLAPPEDWINDOW | w32.WS_MAXIMIZE, w32.WM_NCCALCSIZE},
		{hwnd, w32.WS_OVERLAPPEDWINDOW | w32.WS_MINIMIZE, w32.WM_NCCALCSIZE},
		{hwnd, w32.WS_POPUP | w32.WS_THICKFRAME, w32.WM_NCCALCSIZE},
		{hwnd, w32.WS_DISABLED, w32.WM_NCCALCSIZE},
		{child, w32.WS_CHILD | w32.WS_THICKFRAME, w32.WM_NCCALCSIZE},
	} {
		w32.SetWindowLongPtr(tc.window, w32.GWL_STYLE, tc.style)
		if _, handled := hook(tc.window, tc.msg, 1, ptr); handled || params.rects[0] != outer {
			t.Fatalf("unexpected frame %+v", tc)
		}
	}
}
