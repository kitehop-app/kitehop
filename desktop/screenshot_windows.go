package main

import (
	"github.com/kitehop-app/kitehop/desktop/internal/capture"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func presentOnDisplay(win application.Window, screen capture.Display) (func(), error) {
	target := screen.Physical
	bounds := application.Rect{X: target.Min.X, Y: target.Min.Y, Width: target.Dx(), Height: target.Dy()}
	physical, ok := win.(interface {
		PhysicalBounds() application.Rect
		SetPhysicalBounds(application.Rect)
	})
	if !ok {
		return nil, capture.ErrUnavailable
	}
	before := physical.PhysicalBounds()
	full := win.IsFullscreen()
	// Enter first: Wails records the original WINDOWPLACEMENT, including
	// maximization and restore bounds. Only then move the fullscreen surface.
	if !full {
		win.Fullscreen()
		if !win.IsFullscreen() {
			win.EnableSizeConstraints()
			return nil, capture.ErrUnavailable
		}
	}
	restore := func() {
		if !full {
			win.UnFullscreen()
		} else if win.IsFullscreen() && before != bounds {
			physical.SetPhysicalBounds(before)
		}
	}
	if physical.PhysicalBounds() != bounds {
		physical.SetPhysicalBounds(bounds)
		if physical.PhysicalBounds() != bounds {
			return restore, capture.ErrNoDisplay
		}
	}
	win.Focus()
	return restore, nil
}
