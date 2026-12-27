package capture

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestReadPNG(t *testing.T) {
	var output bytes.Buffer
	pixels := image.NewNRGBA(image.Rect(0, 0, 2, 3))
	pixels.Set(0, 0, color.RGBA{55, 203, 244, 255})
	pixels.Set(1, 2, color.RGBA{183, 2, 55, 255})
	if err := png.Encode(&output, pixels); err != nil {
		t.Fatal(err)
	}
	b := output.Bytes()
	got, err := readPNG(bytes.NewReader(b))
	if err != nil || got.Bounds() != pixels.Bounds() || !bytes.Equal(got.Pix, pixels.Pix) {
		t.Fatalf("decoded %v, %v", got, err)
	}
	for _, n := range []int{0, 17, 33, len(b) - 1} {
		if _, err := readPNG(bytes.NewReader(b[:n])); err != ErrUnavailable {
			t.Fatalf("truncated to %d bytes: %v", n, err)
		}
	}
	binary.BigEndian.PutUint32(b[16:20], 1<<21)
	binary.BigEndian.PutUint32(b[29:33], crc32.ChecksumIEEE(b[12:29]))
	if _, err := readPNG(bytes.NewReader(b)); err != ErrTooLarge {
		t.Fatalf("oversized image: %v", err)
	}
}
