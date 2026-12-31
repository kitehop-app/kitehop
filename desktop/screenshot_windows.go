package main

import (
	"github.com/kitehop-app/kitehop/desktop/internal/capture"
	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/windows"
	"unsafe"
)

var setDWMAttribute = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")

// SW_HIDE clears WS_VISIBLE while DWM can still be fading the window out.
// Suppress transitions only for this application-owned window, from Hide
// through Show. No system animation preferences are changed.
func prepareCaptureHide(win application.Window) (func(), error) {
	const transitionsForcedDisabled = 3
	hwnd := uintptr(win.NativeWindow())
	if hwnd == 0 || setDWMAttribute.Find() != nil {
		return nil, capture.ErrUnavailable
	}
	set := func(disabled int32) bool {
		hr, _, _ := setDWMAttribute.Call(hwnd, transitionsForcedDisabled, uintptr(unsafe.Pointer(&disabled)), unsafe.Sizeof(disabled))
		return int32(hr) == 0
	}
	if !set(1) {
		return nil, capture.ErrUnavailable
	}
	return func() { set(0) }, nil
}

func presentOnDisplay(win application.Window, screen capture.Display) (func(), error) {
	target := screen.Physical
	bounds := application.Rect{X: target.Min.X, Y: target.Min.Y, Width: target.Dx(), Height: target.Dy()}
	physical, ok := win.(interface {
		PhysicalBounds() application.Rect
		SetPhysicalBounds(application.Rect)
	})
	if !ok {
		return nil, capture.ErrUnavailable
	}
	before := physical.PhysicalBounds()
	full := win.IsFullscreen()
	// Enter first: Wails records the original WINDOWPLACEMENT, including
	// maximization and restore bounds. Only then move the fullscreen surface.
	if !full {
		win.Fullscreen()
		if !win.IsFullscreen() {
			win.EnableSizeConstraints()
			return nil, capture.ErrUnavailable
		}
	}
	restore := func() {
		if !full {
			win.UnFullscreen()
		} else if win.IsFullscreen() && before != bounds {
			physical.SetPhysicalBounds(before)
		}
	}
	if physical.PhysicalBounds() != bounds {
		physical.SetPhysicalBounds(bounds)
		if physical.PhysicalBounds() != bounds {
			return restore, capture.ErrNoDisplay
		}
	}
	win.Focus()
	return restore, nil
}
