//go:build darwin && cgo

// Package maclinks hosts isolated web pages inside the desktop preview pane.
package maclinks

/*
#cgo CFLAGS: -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
#include <stdbool.h>
bool kh_link_external(void *owner, const char *address);
char *kh_link_sync(void *owner, const char *request);
*/
import "C"

import (
	"encoding/json"
	"strings"
	"unsafe"

	"github.com/kitehop-app/kitehop/internal/browser"
)

// Sync runs on the main thread with the live, unlocked NSWindow as owner.
func Sync(owner unsafe.Pointer, request browser.WebPanel) browser.WebStatus {
	unavailable := browser.WebStatus{Error: "unavailable"}
	if owner == nil {
		return unavailable
	}
	data, err := json.Marshal(request)
	if err != nil {
		return unavailable
	}
	input := C.CString(string(data))
	defer C.free(unsafe.Pointer(input))
	result := C.kh_link_sync(owner, input)
	if result == nil {
		return unavailable
	}
	defer C.free(unsafe.Pointer(result))
	var status browser.WebStatus
	if json.Unmarshal([]byte(C.GoString(result)), &status) != nil {
		return unavailable
	}
	return status
}

// OpenExternal is only for an explicit click in the trusted toolbar.
func OpenExternal(owner unsafe.Pointer, address string) bool {
	if owner == nil || strings.IndexByte(address, 0) >= 0 {
		return false
	}
	raw := C.CString(address)
	defer C.free(unsafe.Pointer(raw))
	return bool(C.kh_link_external(owner, raw))
}
