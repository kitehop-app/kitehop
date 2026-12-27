//go:build linux && !gtk3

package main

import (
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/kitehop-app/kitehop/desktop/internal/capture"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// GTK4 owns monitor placement, including on Wayland. Use its matching
// fullscreen/unfullscreen requests directly: Wails' UnFullscreen can skip
// a still-pending enter request and also unmaximises the original window.
type shotGTK struct {
	display, monitors   func(unsafe.Pointer) unsafe.Pointer
	count               func(unsafe.Pointer) uint32
	item                func(unsafe.Pointer, uint32) unsafe.Pointer
	geometry            func(unsafe.Pointer, *[4]int32)
	fullscreen          func(unsafe.Pointer, unsafe.Pointer)
	unfullscreen, unref func(unsafe.Pointer)
}

var loadShotGTK = sync.OnceValues(func() (*shotGTK, error) {
	lib, err := purego.Dlopen("libgtk-4.so.1", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, capture.ErrUnavailable
	}
	var gtk shotGTK
	for name, fn := range map[string]any{
		"gtk_widget_get_display":           &gtk.display,
		"gdk_display_get_monitors":         &gtk.monitors,
		"g_list_model_get_n_items":         &gtk.count,
		"g_list_model_get_item":            &gtk.item,
		"gdk_monitor_get_geometry":         &gtk.geometry,
		"gtk_window_fullscreen_on_monitor": &gtk.fullscreen,
		"gtk_window_unfullscreen":          &gtk.unfullscreen,
		"g_object_unref":                   &gtk.unref,
	} {
		addr, err := purego.Dlsym(lib, name)
		if err != nil {
			purego.Dlclose(lib)
			return nil, capture.ErrUnavailable
		}
		purego.RegisterFunc(fn, addr)
	}
	return &gtk, nil
})

func presentOnDisplay(win application.Window, screen capture.Display) (func(), error) {
	if win.IsFullscreen() {
		win.Focus()
		return nil, nil
	}
	ptr := win.NativeWindow()
	gtk, err := loadShotGTK()
	if err != nil || ptr == nil {
		return nil, capture.ErrUnavailable
	}
	display := gtk.display(ptr)
	if display == nil {
		return nil, capture.ErrNoDisplay
	}
	list := gtk.monitors(display)
	if list == nil {
		return nil, capture.ErrNoDisplay
	}
	b := screen.Bounds
	target := [4]int32{int32(b.Min.X), int32(b.Min.Y), int32(b.Dx()), int32(b.Dy())}
	for i := range gtk.count(list) {
		monitor := gtk.item(list, i)
		if monitor == nil {
			continue
		}
		var r [4]int32
		gtk.geometry(monitor, &r)
		if r == target {
			gtk.fullscreen(ptr, monitor)
			gtk.unref(monitor)
			win.Focus()
			return func() {
				if w := win.NativeWindow(); w != nil {
					gtk.unfullscreen(w)
				}
			}, nil
		}
		gtk.unref(monitor)
	}
	return nil, capture.ErrNoDisplay
}
