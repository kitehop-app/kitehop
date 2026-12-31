package main

import (
	"os/exec"
	"time"
	"unsafe"

	"github.com/kitehop-app/kitehop/internal/browser"
)

func openExternal(_ unsafe.Pointer, address string, _ bool) bool {
	cmd := exec.Command("xdg-open", address)
	if err := cmd.Start(); err != nil {
		return false
	}
	// Some desktop handlers return an immediate error, others stay with
	// the browser until it closes. Reap both without terminating a browser.
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err == nil
	case <-time.After(500 * time.Millisecond):
		return true
	}
}

func syncWebPanel(owner unsafe.Pointer, p browser.WebPanel) browser.WebStatus {
	return browser.WebStatus{Error: "unavailable"}
}

func closeWebPanel(unsafe.Pointer) {}
