//go:build darwin && cgo

package macboard

import (
	"bytes"
	"crypto/rand"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/kitehop-app/kitehop/internal/relay"
)

// Never access the user's general pasteboard. Named boards exercise the
// same AppKit change counts, providers and data representation conversion.
func isolated(t *testing.T) (*Board, uint64) {
	t.Helper()
	b := &Board{name: "app.kitehop.test." + rand.Text()}
	t.Cleanup(b.release)
	version, err := b.Version()
	if err != nil {
		t.Fatal(err)
	}
	return b, version
}

func TestLocalCopyWins(t *testing.T) {
	b, v := isolated(t)
	text := []byte("Hello, 世界!\n⛰️")
	for range 2 {
		written, err := b.Write(v, relay.Text, text)
		if err != nil || written == v {
			t.Fatal("identical copies must each have their own version", err)
		}
		if _, data, err := b.Read(v); err == nil || data != nil {
			t.Fatal("stale read returned data")
		}
		if _, err := b.Write(v, relay.Text, []byte("late")); err == nil {
			t.Fatal("stale write succeeded")
		}
		for range 2 {
			kind, data, err := b.Read(written)
			if err != nil || kind != relay.Text || !bytes.Equal(data, text) {
				t.Fatal("copy was lost", err)
			}
		}
		if actual, err := b.Version(); err != nil || actual != written {
			t.Fatal("pasteboard version changed on paste", err)
		}
		v = written
	}
}

func TestImageRepresentations(t *testing.T) {
	b, v := isolated(t)
	m := image.NewRGBA(image.Rect(0, 0, 3, 4))
	m.Set(0, 0, color.White)
	var raw bytes.Buffer
	if err := png.Encode(&raw, m); err != nil {
		t.Fatal(err)
	}
	v, err := b.Write(v, relay.PNG, raw.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	kind, data, err := b.Read(v)
	if err != nil || kind != relay.PNG || !bytes.Equal(data, raw.Bytes()) {
		t.Fatal("PNG did not round-trip", err)
	}
	corrupt := bytes.Clone(data)
	corrupt[len(corrupt)-13] ^= 1 // damage the final image data CRC, leaving the header and IEND
	for _, bad := range [][]byte{corrupt, append(data, 1)} {
		if _, err := b.Write(v, relay.PNG, bad); err == nil {
			t.Fatal("damaged image replaced a valid copy")
		}
	}
	raw.Reset()
	if err = jpeg.Encode(&raw, m, nil); err != nil {
		t.Fatal(err)
	}
	v, err = b.put(v, "public.jpeg", raw.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	kind, data, err = b.Read(v)
	if err != nil || kind != relay.PNG {
		t.Fatal("native image was not converted to PNG", err)
	}
	im, err := png.Decode(bytes.NewReader(data))
	if err != nil || im.Bounds() != m.Bounds() {
		t.Fatal("bad native image conversion", err)
	}
}

func TestUnsupportedAndInvalid(t *testing.T) {
	b, v := isolated(t)
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewGray(image.Rect(0, 0, 8193, 1))); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind relay.Kind
		uti  string
		data []byte
	}{
		{"unknown", "app.kitehop.test.unknown", []byte{1}},
		{relay.Text, "public.utf8-plain-text", []byte{0xff}},
		{relay.Text, "public.utf8-plain-text", []byte("not\x00text")},
		{relay.Text, "public.utf8-plain-text", bytes.Repeat([]byte{'a'}, relay.MaxText+1)},
		{relay.PNG, "public.png", raw.Bytes()},
		{relay.PNG, "public.png", []byte("bad")},
		{relay.PNG, "public.png", make([]byte, relay.MaxPNG+1)},
	} {
		if _, err := b.Write(v, tc.kind, tc.data); err == nil {
			t.Fatal("invalid write succeeded")
		}
		next, err := b.put(v, tc.uti, tc.data)
		if err != nil {
			t.Fatalf("fixture %q failed: %v", tc.uti, err)
		}
		kind, data, err := b.Read(next)
		if err != nil || kind != "" || data != nil {
			t.Fatalf("unsupported %q returned content or error: %v", tc.uti, err)
		}
		v = next
	}
}

// Synthesize a JPEG whose stored left half is white. Orientation 6 turns
// it clockwise so that the visible top half, not the left, should be white.
func TestImageOrientation(t *testing.T) {
	b, v := isolated(t)
	img := image.NewGray(image.Rect(0, 0, 32, 16))
	for y := range 16 {
		for x := range 16 {
			img.SetGray(x, y, color.Gray{Y: 255})
		}
	}
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, img, nil); err != nil {
		t.Fatal(err)
	}
	exif := []byte{0xff, 0xe1, 0, 34, 'E', 'x', 'i', 'f', 0, 0, 'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 0x12, 1, 3, 0, 1, 0, 0, 0, 6, 0, 0, 0, 0, 0, 0, 0}
	data := append([]byte{0xff, 0xd8}, exif...)
	v, err := b.put(v, "public.jpeg", append(data, raw.Bytes()[2:]...))
	if err != nil {
		t.Fatal(err)
	}
	k, p, err := b.Read(v)
	if err != nil || k != relay.PNG {
		t.Fatal("missing converted image", err)
	}
	result, err := png.Decode(bytes.NewReader(p))
	if err != nil || result.Bounds() != image.Rect(0, 0, 16, 32) {
		t.Fatal("expected portrait", err)
	}
	top, _, _, _ := result.At(8, 4).RGBA()
	bottom, _, _, _ := result.At(8, 27).RGBA()
	if top < 0xd000 || bottom > 0x3000 {
		t.Fatal("incorrect orientation")
	}
}
