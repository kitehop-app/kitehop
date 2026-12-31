//go:build !android && (amd64 || arm64)

package capture

import (
	"encoding/binary"
	"image"
	"slices"
	"testing"
	"unsafe"
)

func TestHeadless(t *testing.T) {
	for _, key := range []string{"WAYLAND_DISPLAY", "WAYLAND_SOCKET", "DISPLAY", "XDG_SESSION_TYPE"} {
		t.Setenv(key, "")
	}
	b := image.Rect(0, 0, 50, 40)
	for _, includeApp := range []bool{false, true} {
		if f, err := Take(t.Context(), []Display{{Bounds: b, Physical: b}}, includeApp); f != nil || err != ErrNoDisplay {
			t.Fatal(f, err)
		}
	}
}

func TestXWindows(t *testing.T) {
	// Root children are bottom to top. Include a hidden child and another
	// destroyed between the tree and geometry replies.
	tree := make([]byte, 32+4*4)
	binary.LittleEndian.PutUint32(tree[4:], 4)
	binary.LittleEndian.PutUint16(tree[16:], 4)
	replies := map[uint32][]byte{0: tree}
	for i := uint32(1); i <= 4; i++ {
		binary.LittleEndian.PutUint32(tree[32+4*(i-1):], i)
		attr, g := make([]byte, 44), make([]byte, 32)
		replies[2*i] = attr
		replies[2*i+1] = g
		attr[12], attr[26] = 1, 2 // InputOutput, Viewable
		binary.LittleEndian.PutUint16(g[12:], uint16(i*10))
		binary.LittleEndian.PutUint16(g[14:], 15)
		binary.LittleEndian.PutUint16(g[16:], 35)
		binary.LittleEndian.PutUint16(g[18:], 10)
		binary.LittleEndian.PutUint16(g[20:], 1)
	}
	replies[4][26] = 1
	delete(replies, 7)
	x := xcb{
		hasError: func(unsafe.Pointer) int32 { return 0 },
		flush:    func(unsafe.Pointer) int32 { return 1 },
		poll: func(_ unsafe.Pointer, seq uint32, p, err *unsafe.Pointer) int32 {
			if b := replies[seq]; b != nil {
				*p = unsafe.Pointer(&b[0])
			} else {
				*err = unsafe.Pointer(new(byte))
			}
			return 1
		},
		free:       func(unsafe.Pointer) {},
		attributes: func(_ unsafe.Pointer, w uint32) xCookie { return xCookie{2 * w} },
		geometry:   func(_ unsafe.Pointer, w uint32) xCookie { return xCookie{2*w + 1} },
	}
	f := &Frame{Display: Display{Physical: image.Rect(20, 0, 70, 40)}, Image: image.NewRGBA(image.Rect(0, 0, 50, 40))}
	x.windows(t.Context(), xCookie{0}, f)
	want := []image.Rectangle{image.Rect(20, 15, 50, 27), image.Rect(0, 15, 27, 27)}
	if !slices.Equal(f.Windows, want) {
		t.Fatalf("got %v, want %v", f.Windows, want)
	}
	replies[8][12] = 2 // Invisible InputOnly child.
	f.Windows = nil
	x.windows(t.Context(), xCookie{0}, f)
	if !slices.Equal(f.Windows, want[1:]) {
		t.Fatalf("unexpected input-only window: %v", f.Windows)
	}
}

func TestWaylandNeverUsesXWayland(t *testing.T) {
	t.Setenv("DISPLAY", ":99")
	for _, key := range []string{"WAYLAND_DISPLAY", "WAYLAND_SOCKET", "XDG_SESSION_TYPE"} {
		t.Setenv(key, "")
	}
	if waylandSession() {
		t.Fatal("expected X11")
	}
	for key, value := range map[string]string{"WAYLAND_DISPLAY": "wayland-0", "WAYLAND_SOCKET": "4", "XDG_SESSION_TYPE": "wayland"} {
		t.Setenv(key, value)
		if !waylandSession() {
			t.Fatal("would fall back to XWayland", key)
		}
		t.Setenv(key, "")
	}
}
