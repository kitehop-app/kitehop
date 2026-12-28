//go:build !android && (amd64 || arm64)

package capture

import (
	"context"
	"fmt"
	"os"
	"os/exec"
)

// X11 enumerates only mapped windows. The caller controls whether the
// main window stays mapped. Wayland has no window selection API.
func take(ctx context.Context, screens []Display, _ bool) (*Frame, error) {
	// XWayland cannot see native Wayland applications. Never fall through to
	// the X server in this case, even when it also advertises DISPLAY.
	if waylandSession() {
		return wayland(ctx, screens[0])
	}
	if os.Getenv("DISPLAY") == "" {
		return nil, ErrNoDisplay
	}
	return x11(ctx, screens)
}

func waylandSession() bool {
	return os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("WAYLAND_SOCKET") != "" || os.Getenv("XDG_SESSION_TYPE") == "wayland"
}

// A Wayland client has no global pointer or window list. Use the caller's
// current monitor on compositors supporting screencopy. No portal fallback:
// a portal may persist a screenshot to the user's Pictures directory.
func wayland(ctx context.Context, d Display) (*Frame, error) {
	b := d.Bounds
	if err := checkSize(b.Dx(), b.Dy()); err != nil {
		return nil, err
	}
	if err := checkSize(d.Physical.Dx(), d.Physical.Dy()); err != nil {
		return nil, err
	}
	geometry := fmt.Sprintf("%d,%d %dx%d", b.Min.X, b.Min.Y, b.Dx(), b.Dy())
	cmd := exec.CommandContext(ctx, "/usr/bin/grim", "-g", geometry, "-t", "png", "-")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, ErrUnavailable
	}
	if err := cmd.Start(); err != nil {
		return nil, ErrUnavailable
	}
	img, err := readPNG(out)
	out.Close()
	waitErr := cmd.Wait()
	if err != nil {
		return nil, err
	}
	if waitErr != nil {
		return nil, ErrUnavailable
	}
	return &Frame{Display: d, Image: img}, nil
}
