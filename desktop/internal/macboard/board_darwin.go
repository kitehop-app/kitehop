//go:build darwin && cgo

// Package macboard reads and replaces the macOS pasteboard by change count.
package macboard

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework Foundation -framework ImageIO -framework CoreGraphics
#include "board.h"
*/
import "C"

import (
	"bytes"
	"image/png"
	"unicode/utf8"
	"unsafe"

	"github.com/kitehop-app/kitehop/internal/relay"
)

type Board struct{ name string }

func New() *Board { return &Board{} }

var errBoard = relay.ErrUnavailable

func (b *Board) Version() (uint64, error) {
	name := C.CString(b.name)
	defer C.free(unsafe.Pointer(name))
	v := C.kh_board_version(name)
	if v < 0 {
		return 0, errBoard
	}
	return uint64(v), nil
}

func (b *Board) Read(expected uint64) (relay.Kind, []byte, error) {
	name := C.CString(b.name)
	defer C.free(unsafe.Pointer(name))
	var item C.KHCopy
	if !C.kh_board_read(name, C.int64_t(expected), relay.MaxText, relay.MaxPNG, &item) {
		return "", nil, errBoard
	}
	if item.bytes == nil {
		return "", nil, nil
	}
	defer C.free(item.bytes)
	data := C.GoBytes(item.bytes, item.size)
	kind := relay.Text
	if item.image {
		kind = relay.PNG
	}
	if !valid(kind, data) {
		return "", nil, nil
	}
	// A new copy can arrive while validating a large image.
	if current, err := b.Version(); err != nil || current != expected {
		return "", nil, errBoard
	}
	return kind, data, nil
}

func valid(kind relay.Kind, data []byte) bool {
	switch kind {
	case relay.Text:
		return len(data) > 0 && len(data) <= relay.MaxText && utf8.Valid(data) && bytes.IndexByte(data, 0) < 0
	case relay.PNG:
		if len(data) > relay.MaxPNG {
			return false
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 16<<20 {
			return false
		}
		// A plausible header alone does not make a valid pasteable image.
		src := bytes.NewReader(data)
		_, err = png.Decode(src)
		return err == nil && src.Len() == 0
	}
	return false
}

func (b *Board) Write(expected uint64, kind relay.Kind, data []byte) (uint64, error) {
	if !valid(kind, data) {
		return 0, relay.ErrInvalid
	}
	uti := "public.utf8-plain-text"
	if kind == relay.PNG {
		uti = "public.png"
	}
	return b.put(expected, uti, data)
}

func (b *Board) put(expected uint64, uti string, data []byte) (uint64, error) {
	name, typ := C.CString(b.name), C.CString(uti)
	defer C.free(unsafe.Pointer(name))
	defer C.free(unsafe.Pointer(typ))
	v := C.kh_board_write(name, C.int64_t(expected), typ, unsafe.Pointer(unsafe.SliceData(data)), C.size_t(len(data)))
	if v < 0 {
		return 0, errBoard
	}
	return uint64(v), nil
}

// Named pasteboards used for isolated tests live until explicitly released.
func (b *Board) release() {
	name := C.CString(b.name)
	defer C.free(unsafe.Pointer(name))
	C.kh_board_release(name)
}
