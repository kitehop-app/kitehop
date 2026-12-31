//go:build darwin && cgo

package main

import (
	"unsafe"

	"github.com/kitehop-app/kitehop/desktop/internal/maclinks"
	"github.com/kitehop-app/kitehop/internal/browser"
)

func openExternal(owner unsafe.Pointer, address string, chinese bool) bool {
	return maclinks.OpenExternal(owner, address)
}

func syncWebPanel(owner unsafe.Pointer, p browser.WebPanel) browser.WebStatus {
	return maclinks.Sync(owner, p)
}

func closeWebPanel(unsafe.Pointer) {}
