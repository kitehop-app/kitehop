package capture

import (
	"bufio"
	"bytes"
	"image"
	"image/draw"
	"image/png"
	"io"
)

// Validate the IHDR before allocating a frame from the compositor helper.
// The encoded stream is also bounded, including ancillary chunks.
func readPNG(r io.Reader) (*image.RGBA, error) {
	in := bufio.NewReader(io.LimitReader(r, 4*maxPixels+1<<20))
	header, err := in.Peek(33) // signature, length, IHDR, 13-byte payload, CRC
	if err != nil {
		return nil, ErrUnavailable
	}
	info, err := png.DecodeConfig(bytes.NewReader(header))
	if err != nil {
		return nil, ErrUnavailable
	}
	if err := checkSize(info.Width, info.Height); err != nil {
		return nil, err
	}
	img, err := png.Decode(in)
	if err != nil {
		return nil, ErrUnavailable
	}
	if rgba, ok := img.(*image.RGBA); ok {
		return rgba, nil
	}
	dst := image.NewRGBA(img.Bounds())
	draw.Draw(dst, dst.Bounds(), img, img.Bounds().Min, draw.Src)
	return dst, nil
}
