package main

import (
	"unsafe"

	"github.com/kitehop-app/kitehop/desktop/internal/winlinks"
	"github.com/kitehop-app/kitehop/internal/browser"
)

func openExternal(owner unsafe.Pointer, address string, chinese bool) bool {
	return winlinks.Open(owner, address, chinese)
}

func syncWebPanel(owner unsafe.Pointer, p browser.WebPanel) browser.WebStatus {
	return winlinks.Sync(owner, p)
}

func closeWebPanel(owner unsafe.Pointer) {
	if owner != nil {
		winlinks.Close(owner)
	}
}
