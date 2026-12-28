// Package gtkboard follows GTK's regular clipboard, never the primary selection.
package gtkboard

import (
	"bytes"
	"image/png"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/kitehop-app/kitehop/internal/relay"
)

type item struct {
	kind relay.Kind
	data []byte
	err  error
}

type clipboard interface {
	post(func()) func() bool // cancel if still queued
	watch(changed func()) (disconnect func(), err error)
	read(done func(item)) (cancel func())
	write(relay.Kind, []byte) error
}

// Calls run serially on a worker. GTK owns the clipboard, signal handler
// and any pending read. Closing is safe from either thread.
type Board struct {
	clipboard
	version atomic.Uint64
	closed  atomic.Bool
	changed chan struct{}
	stop    chan struct{}

	// GTK thread only
	disconnect func()
	pending    *request
}

type request struct {
	done   chan item
	cancel func()
}

func newBoard(c clipboard) *Board {
	return &Board{clipboard: c, changed: make(chan struct{}, 1), stop: make(chan struct{})}
}

func (b *Board) Changed() <-chan struct{} { return b.changed }

// Cancel revokes queued work immediately, even when a provider has stalled.
func (b *Board) Cancel() { b.Close() }

func (b *Board) Close() {
	if !b.closed.Swap(true) && b.clipboard != nil {
		close(b.stop)
		b.post(func() {
			if b.disconnect != nil {
				b.disconnect()
			}
			b.cancel()
		})
	}
}

func (b *Board) cancel() {
	if r := b.pending; r != nil {
		b.pending = nil
		r.done <- item{err: relay.ErrUnavailable}
		r.cancel()
	}
}

func (b *Board) onGTK(fn func() error) error {
	done := make(chan error, 1)
	remove := b.post(func() {
		if b.closed.Load() {
			done <- relay.ErrUnavailable
			return
		}
		done <- fn()
	})
	select {
	case err := <-done:
		return err
	case <-time.After(time.Second):
	case <-b.stop:
	}
	// Never return failure while a queued write could still run later.
	if remove() {
		return relay.ErrUnavailable
	}
	return <-done
}

func (b *Board) Version() (uint64, error) {
	if b.closed.Load() || b.clipboard == nil {
		return 0, relay.ErrUnavailable
	}
	if v := b.version.Load(); v != 0 {
		return v, nil
	}
	err := b.onGTK(func() error {
		disconnect, err := b.watch(func() {
			b.version.Add(1)
			b.cancel()
			select {
			case b.changed <- struct{}{}:
			default:
			}
		})
		if err == nil {
			b.disconnect = disconnect
			b.version.Store(1)
		}
		return err
	})
	if err != nil {
		return 0, err
	}
	return 1, nil
}

func (b *Board) current(v uint64) bool {
	return v != 0 && b.version.Load() == v && !b.closed.Load()
}

func (b *Board) Read(expected uint64) (relay.Kind, []byte, error) {
	if !b.current(expected) {
		return "", nil, relay.ErrUnavailable
	}
	r := &request{done: make(chan item, 1)}
	err := b.onGTK(func() error {
		if !b.current(expected) {
			return relay.ErrUnavailable
		}
		b.cancel()
		b.pending = r
		r.cancel = b.read(func(v item) {
			if b.pending == r {
				b.pending = nil
				r.done <- v
			}
		})
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	select {
	case v := <-r.done:
		if v.err != nil || !valid(v.kind, v.data) {
			return "", nil, v.err
		}
		if b.current(expected) {
			return v.kind, v.data, nil
		}
	case <-b.stop:
	case <-time.After(2 * time.Second):
		b.post(func() {
			if b.pending == r {
				b.cancel()
			}
		})
	}
	return "", nil, relay.ErrUnavailable
}

func (b *Board) Write(expected uint64, kind relay.Kind, data []byte) (uint64, error) {
	if !b.current(expected) {
		return 0, relay.ErrUnavailable
	}
	if !valid(kind, data) {
		return 0, relay.ErrInvalid
	}
	var own uint64
	err := b.onGTK(func() error {
		if !b.current(expected) {
			return relay.ErrUnavailable
		}
		if err := b.write(kind, data); err != nil {
			return err
		}
		if !b.version.CompareAndSwap(expected, expected+1) {
			return relay.ErrUnavailable
		}
		own = expected + 1
		return nil
	})
	return own, err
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
		src := bytes.NewReader(data)
		_, err = png.Decode(src)
		return err == nil && src.Len() == 0
	}
	return false
}
