package winboard

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/draw"
	"image/png"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/kitehop-app/kitehop/internal/relay"
)

var le = binary.LittleEndian

func encodeText(data []byte) []byte {
	if len(data) == 0 || len(data) > relay.MaxText || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil
	}
	units := utf16.Encode([]rune(string(data)))
	buf := make([]byte, (len(units)+1)*2)
	for i, u := range units {
		le.PutUint16(buf[i*2:], u)
	}
	return buf
}

// CF_UNICODETEXT ends at the first aligned NUL, not the allocation boundary.
func decodeText(buf []byte) []byte {
	units := make([]uint16, 0, len(buf)/2)
	for len(buf) >= 2 {
		u := le.Uint16(buf)
		if u == 0 {
			text := []byte(string(utf16.Decode(units)))
			if len(text) > relay.MaxText {
				return nil
			}
			return text
		}
		units = append(units, u)
		buf = buf[2:]
	}
	return nil
}

func validSize(w, h int) bool {
	return w > 0 && h > 0 && w <= 8192 && h <= 8192 && w*h <= 16<<20
}

// GlobalSize can include padding. Never send any bytes after the IEND chunk.
func decodePNG(data []byte) (image.Image, []byte) {
	r := bytes.NewReader(data[:min(len(data), relay.MaxPNG)])
	cfg, err := png.DecodeConfig(r)
	if err != nil || !validSize(cfg.Width, cfg.Height) {
		return nil, nil
	}
	r.Seek(0, 0)
	img, err := png.Decode(r)
	if err != nil {
		return nil, nil
	}
	return img, data[:int(r.Size())-r.Len()]
}

// Keep the original PNG for apps that understand transparency. The CF_DIB
// fallback is a bottom-up BGRX bitmap composited over white.
func encodeDIB(img image.Image) []byte {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	buf := make([]byte, 40+w*h*4)
	le.PutUint32(buf, 40)
	le.PutUint32(buf[4:], uint32(w))
	le.PutUint32(buf[8:], uint32(h))
	le.PutUint16(buf[12:], 1)
	le.PutUint16(buf[14:], 32)
	le.PutUint32(buf[20:], uint32(w*h*4))
	row := image.NewRGBA(image.Rect(0, 0, w, 1))
	for y := range h {
		draw.Draw(row, row.Rect, image.White, image.Point{}, draw.Src)
		draw.Draw(row, row.Rect, img, image.Pt(0, h-1-y), draw.Over)
		dst := buf[40+y*w*4:]
		for j := 0; j < w*4; j += 4 {
			dst[j], dst[j+1], dst[j+2] = row.Pix[j+2], row.Pix[j+1], row.Pix[j]
		}
	}
	return buf
}

// Accept the common 24/32-bit true-color layouts. Reject palettes, embedded
// profiles and nonstandard bit masks rather than guessing where pixels begin.
func dibToPNG(buf []byte) []byte {
	if len(buf) < 40 {
		return nil
	}
	offset := int(le.Uint32(buf))
	if (offset != 40 && offset != 108 && offset != 124) || offset > len(buf) ||
		le.Uint16(buf[12:]) != 1 || le.Uint32(buf[32:]) != 0 || offset == 124 && le.Uint32(buf[116:]) != 0 {
		return nil
	}
	w, h := int(int32(le.Uint32(buf[4:]))), int(int32(le.Uint32(buf[8:])))
	topDown := h < 0
	if topDown {
		h = -h
	}
	bits := le.Uint16(buf[14:])
	if !validSize(w, h) || bits != 24 && bits != 32 {
		return nil
	}
	alpha := false
	switch le.Uint32(buf[16:]) {
	case 0: // BI_RGB reserves the fourth byte.
	case 3: // BI_BITFIELDS with conventional BGRA masks.
		if bits != 32 || len(buf) < 52 || le.Uint32(buf[40:]) != 0xff0000 || le.Uint32(buf[44:]) != 0xff00 || le.Uint32(buf[48:]) != 0xff {
			return nil
		}
		if offset == 40 {
			offset = 52
		} else {
			alpha = le.Uint32(buf[52:]) == 0xff000000
		}
	default:
		return nil
	}
	step := int(bits) / 8
	stride := (w*step + 3) &^ 3
	if len(buf)-offset < stride*h {
		return nil
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		row := y
		if !topDown {
			row = h - 1 - y
		}
		src, dst := buf[offset+row*stride:], img.Pix[y*img.Stride:]
		for x := range w {
			i, j := x*step, x*4
			dst[j], dst[j+1], dst[j+2], dst[j+3] = src[i+2], src[i+1], src[i], 255
			if alpha {
				dst[j+3] = src[i+3]
			}
		}
	}
	var out pngBuffer
	if png.Encode(&out, img) != nil {
		return nil
	}
	return out.Bytes()
}

type pngBuffer struct{ bytes.Buffer }

func (b *pngBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > relay.MaxPNG {
		return 0, relay.ErrTooLarge
	}
	return b.Buffer.Write(p)
}
