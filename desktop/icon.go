package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
)

// Draw the same four folds as the web mark. macOS tints template icons,
// so leave a gap between the folds there.
type trayStyle uint8

const (
	trayLight trayStyle = iota
	trayDark
	trayTemplate
)

func kiteIcon(style trayStyle) []byte {
	icon := image.NewNRGBA(image.Rect(0, 0, 70, 70))
	p := []image.Point{{6, 20}, {50, 2}, {64, 40}, {20, 58}, {6, 20}}
	inks := []color.NRGBA{{130, 223, 177, 255}, {17, 166, 131, 255}, {12, 136, 111, 255}, {6, 113, 94, 255}}
	if style == trayDark {
		inks = []color.NRGBA{{195, 217, 255, 255}, {134, 177, 255, 255}, {96, 137, 214, 255}, {69, 102, 170, 255}}
	}
	origin := image.Pt(36, 26)
	cross := func(a, b image.Point) int { return a.X*b.Y - a.Y*b.X }
	for y := range 70 {
		for x := range 70 {
			pt := image.Pt(x, y)
			for i, ink := range inks {
				a, b := p[i], p[i+1]
				margin := 0
				if style == trayTemplate {
					margin = 45
					ink = color.NRGBA{A: 255}
				}
				if cross(a.Sub(origin), pt.Sub(origin)) >= margin && cross(pt.Sub(origin), b.Sub(origin)) >= margin && cross(b.Sub(a), pt.Sub(a)) >= 0 {
					icon.SetNRGBA(x, y, ink)
				}
			}
			if x >= 3 && x <= 20 && y >= 55 {
				dx, dy := x-9, y-55
				if rr := dx*dx + dy*dy; rr >= 64 && rr <= 153 {
					icon.SetNRGBA(x, y, inks[3])
				}
			}
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, icon)
	return b.Bytes()
}
