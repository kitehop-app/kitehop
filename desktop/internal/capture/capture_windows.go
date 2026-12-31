package capture

import (
	"context"
	"image"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32          = windows.NewLazySystemDLL("user32.dll")
	gdi32           = windows.NewLazySystemDLL("gdi32.dll")
	cursorPos       = user32.NewProc("GetCursorPos")
	threadDPI       = user32.NewProc("SetThreadDpiAwarenessContext")
	monitorFromRect = user32.NewProc("MonitorFromRect")
	monitorInfo     = user32.NewProc("GetMonitorInfoW")
	windowRect      = user32.NewProc("GetWindowRect")
	shellWindow     = user32.NewProc("GetShellWindow")
	windowClass     = user32.NewProc("GetClassNameW")
	windowStyle     = user32.NewProc("GetWindowLongW")
	layerAttributes = user32.NewProc("GetLayeredWindowAttributes")
	iconic          = user32.NewProc("IsIconic")
	dwm             = windows.NewLazySystemDLL("dwmapi.dll")
	attributes      = dwm.NewProc("DwmGetWindowAttribute")
	flush           = dwm.NewProc("DwmFlush")
	getDC           = user32.NewProc("GetDC")
	releaseDC       = user32.NewProc("ReleaseDC")
	compatibleDC    = gdi32.NewProc("CreateCompatibleDC")
	deleteDC        = gdi32.NewProc("DeleteDC")
	bitmap          = gdi32.NewProc("CreateCompatibleBitmap")
	deleteObject    = gdi32.NewProc("DeleteObject")
	selectObject    = gdi32.NewProc("SelectObject")
	bitBlt          = gdi32.NewProc("BitBlt")
	dibits          = gdi32.NewProc("GetDIBits")
	enumCallback    = windows.NewCallback(collectWindow)
)

type winRect struct{ x, y, right, bottom int32 }
type monitor struct {
	size       uint32
	area, work winRect
	flags      uint32
}

func take(ctx context.Context, screens []Display, includeApp bool) (*Frame, error) {
	// GetDC / ReleaseDC must run on the same thread. Use physical virtual
	// desktop coordinates even when displays have different DPI.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if threadDPI.Find() == nil {
		previous, _, _ := threadDPI.Call(^uintptr(3)) // PER_MONITOR_AWARE_V2
		if previous != 0 {
			defer threadDPI.Call(previous)
		}
	}
	var p struct{ x, y int32 }
	if ok, _, _ := cursorPos.Call(uintptr(unsafe.Pointer(&p))); ok == 0 {
		return nil, ErrUnavailable
	}
	d, err := screenAt(screens, image.Pt(int(p.x), int(p.y)), false)
	if err != nil {
		return nil, err
	}
	b := d.Physical
	if err := checkSize(b.Dx(), b.Dy()); err != nil {
		return nil, err
	}
	// Disconnecting a monitor must not capture a different area using stale bounds.
	area := winRect{int32(b.Min.X), int32(b.Min.Y), int32(b.Max.X), int32(b.Max.Y)}
	id, _, _ := monitorFromRect.Call(uintptr(unsafe.Pointer(&area)), 0)
	var info monitor
	info.size = uint32(unsafe.Sizeof(info))
	if ok, _, _ := monitorInfo.Call(id, uintptr(unsafe.Pointer(&info))); ok == 0 || info.area != area {
		return nil, ErrNoDisplay
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Wait for the compositor to present queued changes (including Hide or
	// closing the menu) before reading the desktop. This call can block.
	if flush.Find() != nil {
		return nil, ErrUnavailable
	}
	if hr, _, _ := flush.Call(); int32(hr) != 0 {
		return nil, ErrUnavailable
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	img, err := readDisplay(b)
	if err != nil {
		return nil, err
	}
	f := &Frame{Display: d, Image: img}
	// The callback is synchronous and only appends clipped rectangles.
	collector := windowCollector{f, includeApp}
	_ = windows.EnumWindows(enumCallback, unsafe.Pointer(&collector))
	return f, nil
}

type windowCollector struct {
	*Frame
	includeApp bool
}

func collectWindow(h windows.HWND, param unsafe.Pointer) uintptr {
	f := (*windowCollector)(param)
	if len(f.Windows) >= maxWindows {
		return 0
	}
	if !windows.IsWindowVisible(h) {
		return 1
	}
	if hidden, _, _ := iconic.Call(uintptr(h)); hidden != 0 {
		return 1
	}
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(h, &pid); err != nil || ignoreWindow(h, pid == windows.GetCurrentProcessId(), f.includeApp) {
		return 1
	}
	var r winRect
	if attributes.Find() == nil {
		var cloaked uint32
		hr, _, _ := attributes.Call(uintptr(h), 14, uintptr(unsafe.Pointer(&cloaked)), unsafe.Sizeof(cloaked))
		if int32(hr) == 0 && cloaked != 0 {
			return 1
		}
		// DWM extended frame bounds omit invisible resize borders.
		if hr, _, _ := attributes.Call(uintptr(h), 9, uintptr(unsafe.Pointer(&r)), unsafe.Sizeof(r)); int32(hr) != 0 {
			r = winRect{}
		}
	}
	if r.right <= r.x || r.bottom <= r.y {
		if ok, _, _ := windowRect.Call(uintptr(h), uintptr(unsafe.Pointer(&r))); ok == 0 {
			return 1
		}
	}
	if r.right > r.x && r.bottom > r.y {
		f.addWindow(image.Rect(int(r.x), int(r.y), int(r.right), int(r.bottom)), f.Display.Physical)
	}
	return 1
}

func selectableWindow(class string, style uintptr, own, includeApp bool) bool {
	switch class {
	case "Progman", "WorkerW", "Shell_TrayWnd", "Shell_SecondaryTrayWnd":
		return false
	}
	// Wails gives the main window WS_EX_APPWINDOW. Do not include the
	// process's auxiliary windows when the user opts in to the main one.
	const appWindow, toolWindow = 0x40000, 0x80
	return !own || (includeApp && style&(appWindow|toolWindow) == appWindow)
}

func ignoreWindow(h windows.HWND, own, includeApp bool) bool {
	if desktop, _, _ := shellWindow.Call(); desktop == uintptr(h) {
		return true
	}
	var name [64]uint16
	n, _, _ := windowClass.Call(uintptr(h), uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)))
	style, _, _ := windowStyle.Call(uintptr(h), ^uintptr(19)) // GWL_EXSTYLE
	if !selectableWindow(windows.UTF16ToString(name[:n]), style, own, includeApp) {
		return true
	}
	const layered, transparent, alphaFlag = 0x80000, 0x20, 2
	if style&layered == 0 {
		return false
	}
	if style&transparent != 0 {
		return true
	}
	var alpha byte
	var flags uint32
	ok, _, _ := layerAttributes.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&alpha)), uintptr(unsafe.Pointer(&flags)))
	return ok != 0 && flags&alphaFlag != 0 && alpha == 0
}

func readDisplay(r image.Rectangle) (*image.RGBA, error) {
	w, h := uintptr(r.Dx()), uintptr(r.Dy())
	dc, _, _ := getDC.Call(0)
	if dc == 0 {
		return nil, ErrUnavailable
	}
	defer releaseDC.Call(0, dc)
	mem, _, _ := compatibleDC.Call(dc)
	if mem == 0 {
		return nil, ErrUnavailable
	}
	defer deleteDC.Call(mem)
	bmp, _, _ := bitmap.Call(dc, w, h)
	if bmp == 0 {
		return nil, ErrUnavailable
	}
	defer deleteObject.Call(bmp)
	prev, _, _ := selectObject.Call(mem, bmp)
	if prev == 0 || prev == ^uintptr(0) {
		return nil, ErrUnavailable
	}
	const srcCopyWithLayered = 0x00cc0020 | 0x40000000
	ok, _, _ := bitBlt.Call(mem, 0, 0, w, h, dc, uintptr(r.Min.X), uintptr(r.Min.Y), srcCopyWithLayered)
	selectObject.Call(mem, prev)
	if ok == 0 {
		return nil, ErrUnavailable
	}
	// BITMAPINFOHEADER, top-down uncompressed 32-bit BGRX.
	format := struct {
		size          uint32
		width, height int32
		planes, bpp   uint16
		rest          [6]uint32
	}{size: 40, width: int32(w), height: -int32(h), planes: 1, bpp: 32}
	img := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	lines, _, _ := dibits.Call(dc, bmp, 0, h, uintptr(unsafe.Pointer(&img.Pix[0])), uintptr(unsafe.Pointer(&format)), 0)
	if lines != h {
		return nil, ErrUnavailable
	}
	bgrx(img.Pix)
	return img, nil
}
