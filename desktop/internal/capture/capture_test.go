package capture

import (
	"context"
	"errors"
	"image"
	"slices"
	"testing"
)

func TestNoCaptureWithNoDisplayOrCanceledRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, includeApp := range []bool{false, true} {
		if _, err := Take(t.Context(), nil, includeApp); !errors.Is(err, ErrNoDisplay) {
			t.Fatal(err)
		}
		if _, err := Take(ctx, []Display{{ID: "mock"}}, includeApp); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
}

func TestDisplayCoordinates(t *testing.T) {
	screens := []Display{
		{ID: "left", Bounds: image.Rect(-125, -30, 0, 70), Physical: image.Rect(-250, -60, 0, 140)},
		{ID: "above", Bounds: image.Rect(0, -100, 100, 0), Physical: image.Rect(0, -100, 100, 0)},
		{ID: "main", Bounds: image.Rect(0, 0, 100, 100), Physical: image.Rect(0, 0, 150, 150)},
	}
	for _, tc := range []struct {
		point   image.Point
		logical bool
		id      string
	}{
		{image.Pt(-125, -30), true, "left"},
		{image.Pt(-245, -42), false, "left"},
		{image.Pt(0, -1), true, "above"},
		{image.Pt(0, 0), false, "main"},
		{image.Pt(149, 149), false, "main"},
		{image.Pt(149, 149), true, ""},
		{image.Pt(150, 149), false, ""},
	} {
		got, err := screenAt(screens, tc.point, tc.logical)
		if got.ID != tc.id || errors.Is(err, ErrNoDisplay) != (tc.id == "") {
			t.Fatalf("point %+v, got %+v, %v", tc, got, err)
		}
	}
}

func TestClipAndScaleWindows(t *testing.T) {
	f := Frame{Image: image.NewRGBA(image.Rect(0, 0, 125, 150))}
	monitor := image.Rect(-100, -100, 0, 0)
	for _, w := range []image.Rectangle{image.Rect(-91, -69, -45, -29), image.Rect(-125, -99, -70, -2), image.Rect(-20, -20, 55, 5), image.Rect(0, -90, 90, 0)} {
		f.addWindow(w, monitor)
	}
	want := []image.Rectangle{image.Rect(11, 46, 69, 107), image.Rect(0, 1, 38, 147), image.Rect(100, 120, 125, 150)}
	if !slices.Equal(f.Windows, want) {
		t.Fatalf("got %v want %v", f.Windows, want)
	}
	for range 2 * maxWindows {
		f.addWindow(monitor, monitor)
	}
	if len(f.Windows) != maxWindows {
		t.Fatal(len(f.Windows))
	}
}

func TestPixelOrderAndLimits(t *testing.T) {
	data := []byte{30, 20, 10, 0, 6, 5, 4, 128}
	bgrx(data)
	if !slices.Equal(data, []byte{10, 20, 30, 255, 4, 5, 6, 255}) {
		t.Fatal(data)
	}
	if checkSize(7680, 4320) != nil || checkSize(0, 10) != ErrNoDisplay || checkSize(12000, 12000) != ErrTooLarge || checkSize(1<<30, 1<<30) != ErrTooLarge {
		t.Fatal("unexpected size validation")
	}
}
