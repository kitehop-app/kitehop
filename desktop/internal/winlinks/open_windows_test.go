package winlinks

import (
	"math"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestBrowserBounds(t *testing.T) {
	screen := windows.Rect{Right: 1960, Bottom: 1330}
	want := windows.Rect{Left: 490, Top: 133, Right: 1960, Bottom: 1330}
	if r, ok := pixels(screen, [4]float64{.25, .1, .75, .9}); !ok || r != want {
		t.Fatal(r, ok)
	}
	for _, rect := range [][4]float64{{0, 0, 1, 1}, {-.1, .2, .8, .2}, {.4, .1, .7, .9}, {0, .1, .9, 0}, {0, .1, .9, math.NaN()}} {
		if _, ok := pixels(screen, rect); ok {
			t.Fatal(rect)
		}
	}
}

func TestBrowserRejectsInvalidExternalURLs(t *testing.T) {
	for _, raw := range []string{"file:///C:/x", "javascript:1", "https://user@example.org", "--help", "https://example.org:0", "https://example.org/\""} {
		if Open(nil, raw, false) {
			t.Fatal(raw)
		}
	}
}

func TestToolbarOrigin(t *testing.T) {
	const origin = "https://example.org:8443/"
	if got := toolbarURL(origin + "article#" + strings.Repeat("x", 17000)); got != origin {
		t.Fatal("missing origin")
	}
	if got := toolbarURL("about:blank"); got != "" {
		t.Fatal(got)
	}
}
