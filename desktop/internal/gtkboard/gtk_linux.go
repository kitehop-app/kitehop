//go:build linux && !gtk3 && !android

package gtkboard

import (
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/kitehop-app/kitehop/internal/relay"
)

var gtk struct {
	display                            func() uintptr
	clipboard, content, formats        func(uintptr) uintptr
	connect                            func(uintptr, string, uintptr, uintptr, uintptr, int32) uintptr
	disconnect                         func(uintptr, uintptr)
	idle                               func(uintptr, uintptr) uint32
	has                                func(uintptr, string) int32
	read                               func(uintptr, uintptr, int32, uintptr, uintptr, uintptr)
	finish                             func(uintptr, uintptr, *uintptr, uintptr) uintptr
	next                               func(uintptr, uintptr, int32, uintptr, uintptr, uintptr)
	chunk                              func(uintptr, uintptr, uintptr) uintptr
	bytes                              func(*byte, uintptr) uintptr
	data                               func(uintptr, *uintptr) *byte
	split                              func(string, string, int32) uintptr
	newCancel                          func() uintptr
	cancel, unref, freeBytes, freeList func(uintptr)
	provider                           func(string, uintptr) uintptr
	union                              func(*uintptr, uintptr) uintptr
	set                                func(uintptr, uintptr) int32
}

var load = sync.OnceValue(func() bool {
	lib, err := purego.Dlopen("libgtk-4.so.1", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return false
	}
	for name, f := range map[string]any{
		"gdk_display_get_default": &gtk.display, "gdk_display_get_clipboard": &gtk.clipboard,
		"g_signal_connect_data": &gtk.connect, "g_signal_handler_disconnect": &gtk.disconnect,
		"g_idle_add": &gtk.idle, "gdk_clipboard_get_content": &gtk.content,
		"gdk_clipboard_get_formats": &gtk.formats, "gdk_content_formats_contain_mime_type": &gtk.has,
		"gdk_clipboard_read_async": &gtk.read, "gdk_clipboard_read_finish": &gtk.finish,
		"g_input_stream_read_bytes_async": &gtk.next, "g_input_stream_read_bytes_finish": &gtk.chunk,
		"g_bytes_new": &gtk.bytes, "g_bytes_get_data": &gtk.data, "g_bytes_unref": &gtk.freeBytes,
		"g_cancellable_new": &gtk.newCancel, "g_cancellable_cancel": &gtk.cancel,
		"g_object_unref": &gtk.unref, "g_strsplit": &gtk.split, "g_strfreev": &gtk.freeList,
		"gdk_content_provider_new_for_bytes": &gtk.provider,
		"gdk_content_provider_new_union":     &gtk.union, "gdk_clipboard_set_content": &gtk.set,
	} {
		addr, err := purego.Dlsym(lib, name)
		if err != nil {
			purego.Dlclose(lib)
			return false
		}
		purego.RegisterFunc(f, addr)
	}
	return true
})

// The four callbacks are shared by all instances. GTK retains only integer
// handles, never Go pointers, across calls.
var handles sync.Map
var next atomic.Uint64

func keep(v any) uintptr {
	id := uintptr(next.Add(1))
	handles.Store(id, v)
	return id
}

type gdk struct {
	clip, own uintptr
	closed    *atomic.Bool
}

func New() *Board {
	if !load() {
		return newBoard(nil)
	}
	g := &gdk{}
	b := newBoard(g)
	g.closed = &b.closed
	return b
}

var idle = purego.NewCallback(func(id uintptr) int32 {
	if fn, ok := handles.LoadAndDelete(id); ok {
		fn.(func())()
	}
	return 0
})

func (*gdk) post(fn func()) func() bool {
	id := keep(fn)
	gtk.idle(idle, id)
	return func() bool {
		_, ok := handles.LoadAndDelete(id)
		return ok
	}
}

var changed = purego.NewCallback(func(_, id uintptr) {
	if fn, ok := handles.Load(id); ok {
		fn.(func())()
	}
})

func (g *gdk) watch(notify func()) (func(), error) {
	display := gtk.display()
	if display == 0 {
		return nil, relay.ErrUnavailable
	}
	g.clip = gtk.clipboard(display)
	if g.clip == 0 {
		return nil, relay.ErrUnavailable
	}
	id := keep(func() {
		// The provider is owned by the clipboard until the next copy.
		// Ignore its signal whether emitted inline or on a later iteration.
		if g.own != 0 && gtk.content(g.clip) == g.own {
			return
		}
		g.own = 0
		notify()
	})
	signal := gtk.connect(g.clip, "changed", changed, id, 0, 0)
	if signal == 0 {
		handles.Delete(id)
		return nil, relay.ErrUnavailable
	}
	return func() {
		gtk.disconnect(g.clip, signal)
		handles.Delete(id)
	}, nil
}

const (
	utf8Text = "text/plain;charset=utf-8"
	pngImage = "image/png"
)

func provider(mime string, data []byte) uintptr {
	bytes := gtk.bytes(unsafe.SliceData(data), uintptr(len(data)))
	defer gtk.freeBytes(bytes)
	return gtk.provider(mime, bytes)
}

func (g *gdk) write(kind relay.Kind, data []byte) error {
	mime := utf8Text
	if kind == relay.PNG {
		mime = pngImage
	}
	// Offer both text targets. Clipboard managers that honor the final hint
	// can avoid storing incoming copies. The union owns all providers.
	offers := []uintptr{provider(mime, data)}
	if kind == relay.Text {
		offers = append(offers, provider("text/plain", data))
	}
	offers = append(offers, provider("x-kde-passwordManagerHint", []byte("secret")))
	p := gtk.union(&offers[0], uintptr(len(offers)))
	defer gtk.unref(p)
	if g.closed.Load() {
		return relay.ErrUnavailable
	}
	old := g.own
	g.own = p
	if gtk.set(g.clip, p) == 0 {
		g.own = old
		return relay.ErrUnavailable
	}
	return nil
}

// Read from other applications asynchronously in bounded chunks, including
// when the source stalls or provides a stream without a declared size.
type transfer struct {
	stream, cancel uintptr
	stopped        bool
	closed         *atomic.Bool
	done           func(item)
	result         item
	limit          int
}

func (g *gdk) read(done func(item)) func() {
	formats := gtk.formats(g.clip)
	for _, mime := range []string{pngImage, utf8Text, "text/plain"} {
		if gtk.has(formats, mime) == 0 {
			continue
		}
		r := &transfer{cancel: gtk.newCancel(), done: done, limit: relay.MaxText, closed: g.closed}
		r.result.kind = relay.Text
		if mime == pngImage {
			r.result.kind, r.limit = relay.PNG, relay.MaxPNG
		}
		types := gtk.split(mime, "\n", -1)
		gtk.read(g.clip, types, 0, r.cancel, streamReady, keep(r))
		gtk.freeList(types)
		return func() {
			r.stopped = true
			r.result.data = nil
			gtk.cancel(r.cancel)
		}
	}
	done(item{})
	return nil
}

func (r *transfer) finish(id uintptr, v item) {
	handles.Delete(id)
	if r.stream != 0 {
		gtk.unref(r.stream)
	}
	gtk.unref(r.cancel)
	if !r.stopped {
		r.done(v)
	}
}

var streamReady = purego.NewCallback(func(clip, result, id uintptr) {
	v, _ := handles.Load(id)
	r := v.(*transfer)
	var mime uintptr
	r.stream = gtk.finish(clip, result, &mime, 0)
	if r.stopped || r.closed.Load() || r.stream == 0 {
		r.finish(id, item{err: relay.ErrUnavailable})
		return
	}
	gtk.next(r.stream, 65536, 0, r.cancel, chunkReady, id)
})

var chunkReady uintptr

func init() {
	chunkReady = purego.NewCallback(func(stream, result, id uintptr) {
		v, _ := handles.Load(id)
		r := v.(*transfer)
		chunk := gtk.chunk(stream, result, 0)
		if chunk != 0 {
			defer gtk.freeBytes(chunk)
		}
		if r.stopped || r.closed.Load() || chunk == 0 {
			r.finish(id, item{err: relay.ErrUnavailable})
			return
		}
		var size uintptr
		data := gtk.data(chunk, &size)
		if size == 0 {
			r.finish(id, r.result)
		} else if size > uintptr(r.limit-len(r.result.data)) {
			r.finish(id, item{})
		} else {
			r.result.data = append(r.result.data, unsafe.Slice(data, size)...)
			gtk.next(stream, 65536, 0, r.cancel, chunkReady, id)
		}
	})
}
