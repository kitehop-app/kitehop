//go:build !android && (amd64 || arm64)

package capture

import (
	"context"
	"image"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

// A private libxcb connection keeps the toolkit's display and event queue
// untouched. X protocol errors (e.g. a window closing) only affect a reply.
type xScreen struct {
	root          uint32
	_             [16]byte
	width, height uint16
}

type xIterator struct {
	Data       *xScreen
	Rem, Index int32
}

type xCookie struct{ Sequence uint32 }

type xcb struct {
	connect                             func(*byte, *int32) unsafe.Pointer
	hasError                            func(unsafe.Pointer) int32
	fd                                  func(unsafe.Pointer) int32
	disconnect                          func(unsafe.Pointer)
	setup                               func(unsafe.Pointer) unsafe.Pointer
	roots                               func(unsafe.Pointer) xIterator
	next                                func(*xIterator)
	pointer, tree, attributes, geometry func(unsafe.Pointer, uint32) xCookie
	snapshot                            func(unsafe.Pointer, uint8, uint32, int16, int16, uint16, uint16, uint32) xCookie
	flush                               func(unsafe.Pointer) int32
	poll                                func(unsafe.Pointer, uint32, *unsafe.Pointer, *unsafe.Pointer) int32
	free                                func(unsafe.Pointer)
	conn                                unsafe.Pointer
}

func (x *xcb) load(lib uintptr) error {
	for name, f := range map[string]any{
		"xcb_connect":               &x.connect,
		"xcb_connection_has_error":  &x.hasError,
		"xcb_get_file_descriptor":   &x.fd,
		"xcb_disconnect":            &x.disconnect,
		"xcb_get_setup":             &x.setup,
		"xcb_setup_roots_iterator":  &x.roots,
		"xcb_screen_next":           &x.next,
		"xcb_query_pointer":         &x.pointer,
		"xcb_query_tree":            &x.tree,
		"xcb_get_window_attributes": &x.attributes,
		"xcb_get_geometry":          &x.geometry,
		"xcb_get_image":             &x.snapshot,
		"xcb_flush":                 &x.flush,
		"xcb_poll_for_reply":        &x.poll,
		"free":                      &x.free,
	} {
		addr, err := purego.Dlsym(lib, name)
		if err != nil {
			return ErrUnavailable
		}
		purego.RegisterFunc(f, addr)
	}
	return nil
}

func (x *xcb) reply(ctx context.Context, cookie xCookie) unsafe.Pointer {
	var p, failure unsafe.Pointer
	for ctx.Err() == nil && x.hasError(x.conn) == 0 {
		if x.poll(x.conn, cookie.Sequence, &p, &failure) != 0 {
			if failure != nil {
				x.free(failure)
				return nil
			}
			return p
		}
		// Large images can arrive in many chunks. Wait only while the
		// socket is empty, with a short bound to observe cancellation.
		fd := x.fd(x.conn)
		if fd < 0 {
			return nil
		}
		events := []unix.PollFd{{Fd: fd, Events: unix.POLLIN}}
		if _, err := unix.Poll(events, 20); err != nil && err != unix.EINTR {
			return nil
		}
	}
	return nil
}

func x11(ctx context.Context, screens []Display) (*Frame, error) {
	lib, err := purego.Dlopen("libxcb.so.1", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer purego.Dlclose(lib)
	var x xcb
	if err := x.load(lib); err != nil {
		return nil, err
	}
	var screen int32
	x.conn = x.connect(nil, &screen)
	if x.conn == nil {
		return nil, ErrNoDisplay
	}
	defer x.disconnect(x.conn)
	if x.hasError(x.conn) != 0 {
		return nil, ErrNoDisplay
	}
	setup := x.setup(x.conn)
	// xcb_setup_t.image_byte_order must be XCB_IMAGE_ORDER_LSB_FIRST.
	if setup == nil || *(*uint8)(unsafe.Add(setup, 30)) != 0 {
		return nil, ErrUnavailable
	}
	roots := x.roots(setup)
	if screen < 0 || screen >= roots.Rem {
		return nil, ErrNoDisplay
	}
	for range screen {
		x.next(&roots)
	}
	root := roots.Data
	if root == nil {
		return nil, ErrNoDisplay
	}
	cookie := x.pointer(x.conn, root.root)
	x.flush(x.conn)
	p := x.reply(ctx, cookie)
	if p == nil {
		return nil, ErrUnavailable
	}
	// xcb_query_pointer_reply_t
	cursor := *(*struct {
		_          byte
		sameScreen byte
		_          [14]byte
		x, y       int16
	})(p)
	x.free(p)
	if cursor.sameScreen == 0 {
		return nil, ErrNoDisplay
	}
	d, err := screenAt(screens, image.Pt(int(cursor.x), int(cursor.y)), false)
	if err != nil {
		return nil, err
	}
	b := d.Physical
	w, h := b.Dx(), b.Dy()
	if err := checkSize(w, h); err != nil {
		return nil, err
	}
	if !b.In(image.Rect(0, 0, int(root.width), int(root.height))) {
		return nil, ErrNoDisplay
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	const zPixmap = 2
	imageCookie := x.snapshot(x.conn, zPixmap, root.root, int16(b.Min.X), int16(b.Min.Y), uint16(w), uint16(h), ^uint32(0))
	tree := x.tree(x.conn, root.root)
	x.flush(x.conn)
	data := x.reply(ctx, imageCookie)
	if data == nil {
		return nil, ErrUnavailable
	}
	// xcb_get_image_reply_t. Only accept little-endian 24/32-bit
	// visuals with one BGRX word per pixel, not packed or HDR data.
	reply := *(*struct {
		_, depth byte
		_        uint16
		words    uint32
	})(data)
	if (reply.depth != 24 && reply.depth != 32) || int(reply.words) != w*h {
		x.free(data)
		return nil, ErrUnavailable
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	copy(img.Pix, unsafe.Slice((*byte)(unsafe.Add(data, 32)), len(img.Pix)))
	x.free(data)
	bgrx(img.Pix)
	f := &Frame{Display: d, Image: img}
	x.windows(ctx, tree, f)
	return f, nil
}

func (x *xcb) windows(ctx context.Context, tree xCookie, f *Frame) {
	p := x.reply(ctx, tree)
	if p == nil {
		return
	}
	defer x.free(p)
	// xcb_query_tree_reply_t is followed by children in bottom-to-top order.
	reply := *(*struct {
		_     uint32
		words uint32
		_     [8]byte
		count uint16
	})(p)
	if reply.words != uint32(reply.count) {
		return
	}
	children := unsafe.Slice((*uint32)(unsafe.Add(p, 32)), int(reply.count))
	// Bound work even on a cluttered desktop, but don't let a block of
	// hidden or input-only windows exhaust the visible-window allowance.
	children = children[max(0, len(children)-4096):]
	for len(children) > 0 && len(f.Windows) < maxWindows && ctx.Err() == nil {
		start := max(0, len(children)-128)
		x.windowBatch(ctx, children[start:], f)
		children = children[:start]
	}
}

func (x *xcb) windowBatch(ctx context.Context, children []uint32, f *Frame) {
	type pending struct{ attributes, geometry xCookie }
	requests := make([]pending, len(children))
	for i := range requests {
		child := children[len(children)-1-i]
		requests[i] = pending{x.attributes(x.conn, child), x.geometry(x.conn, child)}
	}
	x.flush(x.conn)
	for _, pair := range requests {
		if ctx.Err() != nil {
			return
		}
		a := x.reply(ctx, pair.attributes)
		g := x.reply(ctx, pair.geometry)
		// A mapped input-only child can cover the entire desktop without
		// drawing any pixels. Only include visible InputOutput children.
		if a != nil && g != nil && *(*uint16)(unsafe.Add(a, 12)) == 1 && *(*byte)(unsafe.Add(a, 26)) == 2 {
			// The root's immediate children already use global coordinates.
			rect := *(*struct {
				_             [12]byte
				x, y          int16
				width, height uint16
				border        uint16
			})(g)
			left, top := int(rect.x), int(rect.y)
			width, height := int(rect.width)+2*int(rect.border), int(rect.height)+2*int(rect.border)
			if width >= 2 && height >= 2 {
				f.addWindow(image.Rect(left, top, left+width, top+height), f.Display.Physical)
			}
		}
		x.free(a)
		x.free(g)
	}
}
