//go:build darwin && cgo

package capture

/*
#cgo CFLAGS: -fblocks
#cgo LDFLAGS: -framework Foundation -framework CoreGraphics
#include "darwin.h"
*/
import "C"

import (
	"context"
	"image"
	"strconv"
	"unsafe"
)

// RequestPermission may present the system prompt. Call only in response to
// an explicit permission request. Take never calls this function.
func RequestPermission() bool { return bool(C.kh_permission(true)) }

// Preflight checks access before the caller hides its window. Take checks
// again in case access changed and never requests permission.
func Preflight() error {
	if !bool(C.kh_permission(false)) {
		return ErrPermission
	}
	return nil
}

func take(ctx context.Context, screens []Display, includeApp bool) (*Frame, error) {
	var x, y C.int
	switch C.kh_pointer(&x, &y) {
	case -1:
		return nil, ErrPermission
	case 0:
		return nil, ErrUnavailable
	}
	d, err := screenAt(screens, image.Pt(int(x), int(y)), true)
	if err != nil {
		return nil, err
	}
	id, err := strconv.ParseUint(d.ID, 10, 32)
	if err != nil {
		return nil, ErrNoDisplay
	}
	w, h := d.Physical.Dx(), d.Physical.Dy()
	if err := checkSize(w, h); err != nil {
		return nil, err
	}
	b := d.Bounds
	rect := C.KHRect{x: C.int(b.Min.X), y: C.int(b.Min.Y), w: C.int(b.Dx()), h: C.int(b.Dy())}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	request := C.kh_begin(C.uint32_t(id), rect, C.int(w), C.int(h), C.bool(includeApp))
	if request == nil {
		return nil, ErrUnavailable
	}
	defer C.kh_close(request)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		status := C.kh_poll(request)
		if status == -2 {
			return nil, ErrPermission
		}
		if status < 0 {
			return nil, ErrUnavailable
		}
		if status > 0 {
			break
		}
	}
	f := &Frame{Display: d, Image: image.NewRGBA(image.Rect(0, 0, w, h))}
	if !bool(C.kh_pixels(request, (*C.uchar)(unsafe.Pointer(&f.Image.Pix[0])), C.int(w), C.int(h))) {
		return nil, ErrUnavailable
	}
	var windows [maxWindows]C.KHRect
	n := C.kh_windows(&windows[0], maxWindows, C.bool(includeApp))
	for _, r := range windows[:int(n)] {
		x, y := int(r.x), int(r.y)
		f.addWindow(image.Rect(x, y, x+int(r.w), y+int(r.h)), b)
	}
	return f, nil
}
