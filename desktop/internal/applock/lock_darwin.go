//go:build darwin && cgo

package applock

/*
#cgo CFLAGS: -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework LocalAuthentication
#include <stdlib.h>
#include "lock.h"
*/
import "C"

import (
	"context"
	"runtime/cgo"
	"unsafe"

	"github.com/kitehop-app/kitehop/internal/browser"
)

const supported = true

func Language(owner unsafe.Pointer, zh bool) {
	C.kh_lock_language(owner, C.bool(zh))
}

func savePanel(owner unsafe.Pointer, name string, complete func(string)) {
	filename := C.CString(name)
	defer C.free(unsafe.Pointer(filename))
	C.kh_lock_save(owner, filename, C.uintptr_t(cgo.NewHandle(complete)))
}

//export kh_lock_selection
func kh_lock_selection(token C.uintptr_t, path *C.char) {
	h := cgo.Handle(token)
	defer h.Delete()
	h.Value().(func(string))(C.GoString(path))
}

// Install runs on the main thread, before the window can be shown.
func (w *Window) Install(owner unsafe.Pointer, zh bool) bool {
	id := cgo.NewHandle(w)
	if !C.kh_lock_install(owner, C.uintptr_t(id), C.bool(w.p.Enabled()), C.bool(zh)) {
		id.Delete()
		return false
	}
	return true
}

func change(owner func() unsafe.Pointer, on, zh bool, complete func(error) bool) func() {
	id := C.uintptr_t(cgo.NewHandle(complete))
	C.kh_lock_change(owner(), id, C.bool(on), C.bool(zh))
	return func() { C.kh_lock_cancel(owner(), id) }
}

//export kh_lock_state
func kh_lock_state(id C.uintptr_t, locked, closed C.bool) {
	handle := cgo.Handle(id)
	w := handle.Value().(*Window)
	w.locked.Store(bool(locked))
	if locked {
		w.epoch.Add(1)
	}
	if closed {
		handle.Delete()
	}
}

//export kh_lock_finish
func kh_lock_finish(request C.uintptr_t, result C.int) C.bool {
	h := cgo.Handle(request)
	defer h.Delete()
	var err error
	switch result {
	case C.KHAccepted:
	case C.KHBusy:
		err = browser.ErrLockBusy
	case C.KHCancelled:
		err = context.Canceled
	default:
		err = errUnavailable
	}
	return C.bool(h.Value().(func(error) bool)(err))
}
