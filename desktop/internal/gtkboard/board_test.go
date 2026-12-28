package gtkboard

import (
	"bytes"
	"image"
	"image/png"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/kitehop-app/kitehop/internal/relay"
)

type fake struct {
	changed       func()
	complete      func(item)
	cancelled     int
	reads, writes int
	paused        bool
	queue         []func()
}

func (f *fake) post(fn func()) func() bool {
	var used atomic.Bool
	run := func() {
		if !used.Swap(true) {
			fn()
		}
	}
	if f.paused {
		f.queue = append(f.queue, run)
	} else {
		run()
	}
	return func() bool { return !used.Swap(true) }
}

func (f *fake) watch(fn func()) (func(), error) {
	f.changed = fn
	return func() { f.changed = nil }, nil
}

func (f *fake) read(done func(item)) func() {
	f.reads++
	f.complete = done
	return func() { f.cancelled++ }
}

func (f *fake) write(relay.Kind, []byte) error {
	f.writes++
	return nil
}

func TestSignalAndVersions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{}
		b := newBoard(f)
		v, err := b.Version()
		if err != nil || f.reads != 0 {
			t.Fatal("baseline must not read")
		}
		own, err := b.Write(v, relay.Text, []byte("remote"))
		if err != nil || own == v || len(b.Changed()) != 0 {
			t.Fatal("remote copy echoed")
		}
		f.changed()
		f.changed()
		latest, err := b.Version()
		if err != nil || latest == own || len(b.Changed()) != 1 {
			t.Fatal("changes not coalesced")
		}
		if _, err = b.Write(own, relay.Text, []byte("late")); err == nil || f.writes != 1 {
			t.Fatal("stale copy replaced current content")
		}
		var result item
		go func() { result.kind, result.data, result.err = b.Read(latest) }()
		synctest.Wait()
		f.changed()
		f.complete(item{kind: relay.Text, data: []byte("late")})
		synctest.Wait()
		if f.cancelled != 1 || result.err == nil || result.data != nil {
			t.Fatal("late read survived next change")
		}
		b.Close()
		b.Close()
		if _, _, err = b.Read(latest); err == nil || f.reads != 1 || f.changed != nil {
			t.Fatal("old listener still active")
		}
	})
}

func TestSlowClipboard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{}
		b := newBoard(f)
		v, _ := b.Version()
		if _, _, err := b.Read(v); err == nil || f.cancelled != 1 {
			t.Fatal("slow provider was not cancelled")
		}
		late := f.complete
		var result item
		go func() { result.kind, result.data, result.err = b.Read(v) }()
		synctest.Wait()
		late(item{kind: relay.Text, data: []byte("expired")})
		f.complete(item{kind: relay.Text, data: []byte("latest")})
		synctest.Wait()
		if result.err != nil || result.kind != relay.Text || string(result.data) != "latest" {
			t.Fatal("wrong read completed")
		}
		f.paused = true
		if _, err := b.Write(v, relay.Text, []byte("expired")); err == nil {
			t.Fatal("busy main loop did not time out")
		}
		for _, fn := range f.queue {
			fn()
		}
		if f.writes != 0 {
			t.Fatal("timed out write ran later")
		}
	})
}

func TestDisableDuringRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{}
		b := newBoard(f)
		v, _ := b.Version()
		var result item
		go func() { result.kind, result.data, result.err = b.Read(v) }()
		synctest.Wait()
		b.Cancel()
		b.Close()
		f.complete(item{kind: relay.Text, data: []byte("late")})
		synctest.Wait()
		if result.err == nil || result.data != nil || f.cancelled != 1 {
			t.Fatal("request survived shutdown")
		}
	})
}

func TestBounds(t *testing.T) {
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewGray(image.Rect(0, 0, 3, 3))); err != nil {
		t.Fatal(err)
	}
	if !valid(relay.PNG, pngData.Bytes()) || !valid(relay.Text, []byte("文字")) ||
		valid(relay.Text, make([]byte, relay.MaxText+1)) || valid(relay.Text, []byte{0}) ||
		valid(relay.PNG, pngData.Bytes()[:pngData.Len()-12]) || valid(relay.Text, []byte{0xff}) {
		t.Fatal("unexpected validation result")
	}
}
