//go:build !darwin || !cgo

package screenguide

import "unsafe"

func Open(unsafe.Pointer, bool) bool { return false }
func Close(unsafe.Pointer)           {}
