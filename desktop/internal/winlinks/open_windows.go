// Package winlinks hosts untrusted sites outside the app's WebView.
package winlinks

import (
	"unsafe"

	"github.com/kitehop-app/kitehop/internal/browser"
	"golang.org/x/sys/windows"
)

// Open is used only for an explicit request to open the current site in
// the default browser. Pass no command line to the registered URL handler.
func Open(owner unsafe.Pointer, address string, _ bool) bool {
	if !browser.ValidWebLink(address) {
		return false
	}
	target, err := windows.UTF16PtrFromString(address)
	return err == nil && windows.ShellExecute(windows.Handle(uintptr(owner)), nil, target, nil, nil, windows.SW_SHOWNORMAL) == nil
}
