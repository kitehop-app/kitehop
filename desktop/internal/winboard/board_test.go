package winboard

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/kitehop-app/kitehop/internal/relay"
)

// These tests never open the user's Windows clipboard.
type fake struct {
	version                uint64
	items                  []entry
	duringRead, afterClose func()
}

func (f *fake) Version() (uint64, error) { return f.version, nil }

func (f *fake) open(write bool, action func() error) error {
	err := action()
	if f.afterClose != nil {
		f.afterClose()
		f.afterClose = nil
	}
	return err
}

func (f *fake) get(id uintptr, limit int) ([]byte, error) {
	if id == 0xc002 {
		return nil, relay.ErrUnavailable
	} // foreign history marker may be unreadable
	if f.duringRead != nil {
		f.duringRead()
		f.duringRead = nil
	}
	for _, item := range f.items {
		if item.id == id {
			return item.data[:min(len(item.data), limit)], nil
		}
	}
	return nil, nil
}

func (f *fake) replace(items []entry) error {
	f.items = items
	f.version++
	return nil
}

func testBoard() (*Board, *fake) {
	f := &fake{version: 10}
	return &Board{clipboard: f, png: 0xc001, exclude: 0xc002, source: 0xc003, marker: [16]byte{42}}, f
}

func TestTextAndSequence(t *testing.T) {
	b, f := testBoard()
	data := []byte("你好!\r\n🪁\tA")
	f.afterClose = func() { f.version++ }
	v, err := b.Write(10, relay.Text, data)
	if err != nil || v != 11 || f.version != 12 {
		t.Fatal("must capture the sequence while the clipboard is exclusively open")
	}
	if len(f.items) != 3 || f.items[0].id != b.exclude || f.items[1].id != b.source || !bytes.Equal(f.items[1].data, b.marker[:]) || f.items[2].id != cfUnicode || !bytes.Equal(decodeText(f.items[2].data), data) {
		t.Fatal("wrong text or exclusion marker")
	}
	if k, p, e := b.Read(12); k != "" || p != nil || e != relay.ErrOwnWrite {
		t.Fatal("rebroadcast a paste")
	}
	f.items[1].data = []byte{1}
	f.items[2].data = append(f.items[2].data, 1, 2, 3)
	if k, p, e := b.Read(12); k != relay.Text || e != nil || !bytes.Equal(p, data) {
		t.Fatal("dropped a local copy or included allocation padding")
	}
	if _, _, err := b.Read(11); err == nil {
		t.Fatal("accepted a stale read")
	}
	f.duringRead = func() { f.version++ }
	if _, _, err := b.Read(12); err == nil {
		t.Fatal("rendering changed the clipboard sequence")
	}
	if _, err := b.Write(12, relay.Text, data); err == nil || f.version != 13 {
		t.Fatal("overwrote a newer local copy")
	}
	if _, err := b.Write(13, relay.Text, data); err != nil || f.version != 14 {
		t.Fatal("identical data must still be a new copy")
	}
}

func samplePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 1, 2))
	img.SetNRGBA(0, 0, color.NRGBA{R: 10, G: 20, B: 30, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPNGAndNativeFallback(t *testing.T) {
	b, f := testBoard()
	p := samplePNG(t)
	v, err := b.Write(10, relay.PNG, p)
	if err != nil || len(f.items) != 4 || f.items[0].id != b.exclude || f.items[1].id != b.source || f.items[2].id != b.png || f.items[3].id != cfDIB {
		t.Fatal("missing exclusion, PNG or native fallback")
	}
	dib := f.items[3].data
	if len(dib) != 48 || !bytes.Equal(dib[40:], []byte{255, 255, 255, 0, 30, 20, 10, 0}) {
		t.Fatal("wrong compositing, channel order or scan direction")
	}
	f.items = []entry{{b.png, append(bytes.Clone(p), 1, 2, 3)}}
	if k, data, e := b.Read(v); k != relay.PNG || !bytes.Equal(data, p) || e != nil {
		t.Fatal("corrupt PNG or sent trailing bytes")
	}
	// A BGR24 source with top-down rows and row padding.
	top := bytes.Clone(dib)
	le.PutUint32(top[8:], 0xfffffffe)
	le.PutUint16(top[14:], 24)
	copy(top[40:], []byte{30, 20, 10, 244, 255, 255, 255, 21})
	for _, raw := range [][]byte{dib, top} {
		f.items = []entry{{cfDIB, raw}}
		kind, data, err := b.Read(v)
		if err != nil || kind != relay.PNG {
			t.Fatal("missing DIB conversion")
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil || color.NRGBAModel.Convert(img.At(0, 0)) != (color.NRGBA{R: 10, G: 20, B: 30, A: 255}) || color.NRGBAModel.Convert(img.At(0, 1)) != (color.NRGBA{255, 255, 255, 255}) {
			t.Fatal("wrong DIB pixel")
		}
	}
}

func TestInvalidAndOversize(t *testing.T) {
	b, f := testBoard()
	p := samplePNG(t)
	for _, bad := range []struct {
		kind relay.Kind
		data []byte
	}{
		{relay.Text, []byte("embedded\x00nul")}, {relay.Text, []byte{0xff}},
		{relay.Text, bytes.Repeat([]byte("a"), relay.MaxText+1)},
		{relay.PNG, p[:len(p)-1]}, {relay.PNG, append(bytes.Clone(p), 0)},
	} {
		if _, err := b.Write(10, bad.kind, bad.data); err == nil || f.version != 10 {
			t.Fatal("invalid write modified clipboard")
		}
	}
	for _, bad := range []entry{
		{cfUnicode, []byte{'a', 0}}, {cfUnicode, bytes.Repeat([]byte{1, 2}, relay.MaxText+1)},
		{cfDIB, make([]byte, 124)}, {b.png, p[:len(p)-1]},
	} {
		f.items = []entry{bad}
		if k, data, err := b.Read(10); k != "" || data != nil || err != nil {
			t.Fatal("invalid input returned a copy")
		}
	}
	f.version = 0
	if _, err := b.Write(0, relay.Text, []byte("text")); err == nil || f.version != 0 {
		t.Fatal("wrote without a valid window station sequence")
	}
}

func TestDIBLimits(t *testing.T) {
	img, _ := decodePNG(samplePNG(t))
	dib := encodeDIB(img)
	if !validSize(8192, 2048) || validSize(8192, 2049) || validSize(8193, 1) {
		t.Fatal("pixel limits")
	}
	for _, o := range []int{0, 4, 8, 12, 14, 16, 32} {
		bad := bytes.Clone(dib)
		le.PutUint32(bad[o:], 0x80000000)
		if dibToPNG(bad) != nil {
			t.Fatalf("invalid bitmap field at %d", o)
		}
	}
	if dibToPNG(dib[:len(dib)-1]) != nil {
		t.Fatal("truncated scanline")
	}
}

func TestListenerCoalescesAndJoinsOnClose(t *testing.T) {
	b, _ := testBoard()
	stop, posted, exited := make(chan struct{}), make(chan struct{}), make(chan struct{})
	released := false
	b.listen(func(hint func()) {
		defer close(exited)
		hint()
		hint()
		close(posted)
		<-stop
	}, func() { close(stop) }, func() {
		select {
		case <-exited:
			released = true
		default:
			t.Error("released the stop event while the pump was using it")
		}
	})
	<-posted
	if len(b.Changed()) != 1 {
		t.Fatal("lost or duplicated clipboard update")
	}
	b.Close()
	b.Close()
	if !released {
		t.Fatal("listener did not shut down")
	}
}

func TestListenerUnavailable(t *testing.T) {
	b, _ := testBoard()
	b.Close() // no event handle
	if b.Changed() != nil {
		t.Fatal("unexpected listener")
	}
	b.listen(func(func()) {}, func() {}, func() {})
	b.Close()
	if v, err := b.Version(); err != nil || v != 10 {
		t.Fatal("lost sequence fallback")
	}
	select {
	case <-b.Changed():
		t.Fatal("unavailable listener must not spin")
	default:
	}
}
