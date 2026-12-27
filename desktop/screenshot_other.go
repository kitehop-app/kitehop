//go:build (!darwin && !linux && !windows) || (darwin && !cgo) || (linux && gtk3)

package main

import (
	"github.com/kitehop-app/kitehop/desktop/internal/capture"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func presentOnDisplay(application.Window, capture.Display) (func(), error) {
	return nil, capture.ErrUnavailable
}
