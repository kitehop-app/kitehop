// Package capture takes a single monitor snapshot for a user-initiated
// selection. It never starts a monitor, retains a frame or writes a file.
package capture

import (
	"context"
	"errors"
	"image"
	"time"
)

var (
	ErrPermission  = errors.New("capture: screen recording permission required")
	ErrUnavailable = errors.New("capture: screen capture unavailable")
	ErrNoDisplay   = errors.New("capture: no matching display")
	ErrTooLarge    = errors.New("capture: display resolution too large")
)

// Display uses the global logical and physical rectangles of the host window
// manager. Neither origin is required to be zero.
type Display struct {
	ID               string
	Bounds, Physical image.Rectangle
}

type Frame struct {
	Display Display
	Image   *image.RGBA
	// Front to back, clipped to Image.Bounds(), in local image pixels.
	Windows []image.Rectangle
}

const (
	maxPixels  = 40 << 20
	maxWindows = 512
)

// Take runs off the UI thread. Unless includeApp is requested, the caller
// must hide the window first. Put the current screen first for compositors
// without global cursor coordinates.
func Take(ctx context.Context, screens []Display, includeApp bool) (*Frame, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(screens) == 0 {
		return nil, ErrNoDisplay
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	f, err := take(ctx, screens, includeApp)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return f, err
}

func checkSize(w, h int) error {
	if w <= 0 || h <= 0 {
		return ErrNoDisplay
	}
	if w > 32768 || h > 32768 || w > maxPixels/h {
		return ErrTooLarge
	}
	return nil
}

// screenAt uses points for macOS and physical coordinates for Windows/X11.
func screenAt(screens []Display, p image.Point, logical bool) (Display, error) {
	for _, s := range screens {
		r := s.Physical
		if logical {
			r = s.Bounds
		}
		if !s.Bounds.Empty() && p.In(r) {
			return s, nil
		}
	}
	return Display{}, ErrNoDisplay
}

// Map after clipping. Round outwards at fractional scale and keep both ends
// inside the frame. No part of another monitor can be selected.
func (f *Frame) addWindow(r, screen image.Rectangle) {
	r = r.Intersect(screen)
	if r.Empty() || len(f.Windows) >= maxWindows {
		return
	}
	r = r.Sub(screen.Min)
	w, h := f.Image.Bounds().Dx(), f.Image.Bounds().Dy()
	x, y := screen.Dx(), screen.Dy()
	f.Windows = append(f.Windows, image.Rect(r.Min.X*w/x, r.Min.Y*h/y, (r.Max.X*w+x-1)/x, (r.Max.Y*h+y-1)/y))
}

// Desktop BGRX does not contain meaningful alpha.
func bgrx(p []byte) {
	for i := 0; i+3 < len(p); i += 4 {
		p[i], p[i+2], p[i+3] = p[i+2], p[i], 255
	}
}
