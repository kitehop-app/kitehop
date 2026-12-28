//go:build !darwin || !cgo

package main

import "github.com/wailsapp/wails/v3/pkg/application"

func dismissScreenGuide(application.Window) {}

func shotWindowMatches(win application.Window, shown bool) bool {
	return win.IsVisible() == shown
}
