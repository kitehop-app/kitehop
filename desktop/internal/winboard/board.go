// Package winboard exchanges text and images with the Windows clipboard.
package winboard

import (
	"bytes"
	"sync"

	"github.com/kitehop-app/kitehop/internal/relay"
)

const (
	cfDIB     = 8
	cfUnicode = 13
)

type entry struct {
	id   uintptr
	data []byte
}

type clipboard interface {
	Version() (uint64, error)
	open(write bool, f func() error) error
	get(format uintptr, limit int) ([]byte, error)
	replace([]entry) error
}

type Board struct {
	clipboard
	png, exclude, source uintptr
	marker               [16]byte
	changed              chan struct{}
	stop                 func()
}

// Changed is a coalescing hint. Version remains authoritative, including
// when Windows cannot register the clipboard listener.
func (b *Board) Changed() <-chan struct{} { return b.changed }

func (b *Board) Close() {
	if b.stop != nil {
		b.stop()
	}
}

func (b *Board) listen(pump func(func()), signal, release func()) {
	b.changed = make(chan struct{}, 1)
	done := make(chan struct{})
	b.stop = sync.OnceFunc(func() {
		signal()
		<-done
		release()
	})
	go func() {
		defer close(done)
		pump(func() {
			select {
			case b.changed <- struct{}{}:
			default:
			}
		})
	}()
}

func (b *Board) check(expected uint64) error {
	v, err := b.Version()
	if err != nil || v == 0 || v != expected {
		return relay.ErrUnavailable
	}
	return nil
}

func (b *Board) Read(expected uint64) (relay.Kind, []byte, error) {
	var item entry
	err := b.open(false, func() error {
		if err := b.check(expected); err != nil {
			return err
		}
		// A synthesized format can bump the sequence after CloseClipboard.
		// Only suppress this instance's writes, never other apps' exclusions.
		marker, err := b.get(b.source, len(b.marker))
		if err != nil {
			return err
		}
		if bytes.Equal(marker, b.marker[:]) {
			return relay.ErrOwnWrite
		}
		for _, format := range []struct {
			id    uintptr
			limit int
		}{
			{b.png, relay.MaxPNG}, {cfDIB, 124 + 4*(16<<20)}, {cfUnicode, 2 * (relay.MaxText + 1)},
		} {
			data, err := b.get(format.id, format.limit)
			if err != nil {
				return err
			}
			if len(data) > 0 {
				item = entry{format.id, data}
				break
			}
		}
		return b.check(expected)
	})
	if err != nil {
		return "", nil, err
	}
	kind := relay.PNG
	switch item.id {
	case cfUnicode:
		kind, item.data = relay.Text, decodeText(item.data)
	case cfDIB:
		item.data = dibToPNG(item.data)
	case b.png:
		_, item.data = decodePNG(item.data)
	}
	if len(item.data) == 0 {
		return "", nil, nil
	}
	if err := b.check(expected); err != nil {
		return "", nil, err
	}
	return kind, item.data, nil
}

func (b *Board) Write(expected uint64, kind relay.Kind, data []byte) (uint64, error) {
	// Publish the Windows history and cloud exclusion before any content.
	items := []entry{{b.exclude, make([]byte, 4)}, {b.source, b.marker[:]}}
	switch kind {
	case relay.Text:
		text := encodeText(data)
		if len(text) == 0 {
			return 0, relay.ErrInvalid
		}
		items = append(items, entry{cfUnicode, text})
	case relay.PNG:
		img, raw := decodePNG(data)
		if img == nil || len(raw) != len(data) {
			return 0, relay.ErrInvalid
		}
		items = append(items, entry{b.png, raw}, entry{cfDIB, encodeDIB(img)})
	default:
		return 0, relay.ErrInvalid
	}
	var written uint64
	err := b.open(true, func() error {
		if err := b.check(expected); err != nil {
			return err
		}
		if err := b.replace(items); err != nil {
			return err
		}
		// Observe the write while OpenClipboard still excludes other writers.
		var err error
		written, err = b.Version()
		return err
	})
	return written, err
}
