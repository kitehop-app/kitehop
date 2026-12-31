//go:build darwin && cgo

// Package screenguide shows the macOS screen recording instructions.
package screenguide

/*
#cgo CFLAGS: -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework CoreGraphics
#include <stdbool.h>
bool kh_guide_open(void *owner, bool zh);
void kh_guide_close(void *owner);
*/
import "C"

import "unsafe"

// Open opens System Settings after a user request. Call on the main thread
// with the originating NSWindow. It does not grant access or start capture.
func Open(owner unsafe.Pointer, zh bool) bool {
	return bool(C.kh_guide_open(owner, C.bool(zh)))
}

// Close dismisses only the originating window's guide. Call on the main thread.
func Close(owner unsafe.Pointer) {
	C.kh_guide_close(owner)
}
