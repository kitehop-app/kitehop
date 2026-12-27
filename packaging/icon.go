package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
)

// Render the blue tray mark at launcher resolution. The shape uses the same
// fold coordinates as the desktop client, with room for the tail.
func iconPNG(size int) ([]byte, error) {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	colors := [...]color.NRGBA{{195, 217, 255, 255}, {134, 177, 255, 255}, {96, 137, 214, 255}, {69, 102, 170, 255}}
	folds := [...]image.Point{{6, 20}, {50, 2}, {64, 40}, {20, 58}, {6, 20}}
	center := image.Pt(36, 26)
	cross := func(a, b image.Point) int { return a.X*b.Y - a.Y*b.X }
	for y := range size {
		for x := range size {
			p := image.Pt(x*76-3*size, y*76-3*size)
			for i, ink := range colors {
				a, b := folds[i].Mul(size), folds[i+1].Mul(size)
				c := center.Mul(size)
				if cross(a.Sub(c), p.Sub(c)) >= 0 && cross(p.Sub(c), b.Sub(c)) >= 0 && cross(b.Sub(a), p.Sub(a)) >= 0 {
					img.SetNRGBA(x, y, ink)
					break
				}
			}
			if p.X >= 3*size && p.X <= 21*size && p.Y >= 55*size {
				d := p.Sub(image.Pt(9, 55).Mul(size))
				r := d.X*d.X + d.Y*d.Y
				if r >= 64*size*size && r <= 153*size*size {
					img.SetNRGBA(x, y, colors[3])
				}
			}
		}
	}
	var buf bytes.Buffer
	err := png.Encode(&buf, img)
	return buf.Bytes(), err
}

func (t target) installIcon(root, resources string) error {
	icon, err := iconPNG(256)
	if err != nil {
		return err
	}
	switch t.os {
	case "darwin":
		large, err := iconPNG(512)
		if err != nil {
			return err
		}
		chunk := func(name string, data []byte) []byte {
			header := binary.BigEndian.AppendUint32([]byte(name), uint32(8+len(data)))
			return append(header, data...)
		}
		entries := append(chunk("ic08", icon), chunk("ic09", large)...)
		return os.WriteFile(filepath.Join(resources, "KiteHop.icns"), chunk("icns", entries), 0o644)
	case "windows":
		// One 256x256 PNG entry, after the 6-byte header and 16-byte directory.
		header := []byte{0, 0, 1, 0, 1, 0, 0, 0, 0, 0, 1, 0, 32, 0}
		header = binary.LittleEndian.AppendUint32(header, uint32(len(icon)))
		header = binary.LittleEndian.AppendUint32(header, 22)
		return os.WriteFile(filepath.Join(resources, "KiteHop.ico"), append(header, icon...), 0o644)
	default:
		dir := filepath.Join(root, "usr", "share", "icons", "hicolor", "256x256", "apps")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "app.kitehop.png"), icon, 0o644)
	}
}
