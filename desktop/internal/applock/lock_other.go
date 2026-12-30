//go:build !darwin || !cgo

package applock

import "unsafe"

const supported = false

func Language(unsafe.Pointer, bool) {}

func savePanel(_ unsafe.Pointer, _ string, complete func(string)) { complete("") }

func (w *Window) Install(unsafe.Pointer, bool) bool { return false }
func change(_ func() unsafe.Pointer, _ bool, _ bool, complete func(error) bool) func() {
	complete(errUnavailable)
	return nil
}
