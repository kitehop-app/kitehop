package api

import (
	"bytes"
	"fmt"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/kitehop-app/kitehop/internal/manifest"
)

func TestVerifiedRanges(t *testing.T) {
	ctx := t.Context()
	s := testServer(t, ctx)
	call(t, s, "POST", "/init", Input{Name: "reader"})
	const block = manifest.BlockSize
	data := append(bytes.Repeat([]byte{23}, block), []byte("last")...)
	key, err := s.n.SendFile(ctx, bytes.NewReader(data), "file.mp4", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	url := "/files/" + id(key) + "/content?device=" + id(s.n.ID())
	requestRange := func(method string, ranges ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(ctx, method, url, nil)
		for _, v := range ranges {
			r.Header.Add("Range", v)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	for _, test := range []struct {
		span       string
		start, end int
	}{
		{"bytes=0-0", 0, 1},
		{"bytes=4194301-4194306", block - 3, block + 3},
		{"bytes=4194304-", block, len(data)},
		{"bytes=-3", block + 1, len(data)},
		{"bytes=4194304-18446744073709551615", block, len(data)},
	} {
		for _, method := range []string{"GET", "HEAD"} {
			w := requestRange(method, test.span)
			h := w.Header()
			expect := fmt.Sprintf("bytes %d-%d/%d", test.start, test.end-1, len(data))
			if w.Code != 206 || h.Get("Content-Range") != expect || h.Get("Accept-Ranges") != "bytes" || h.Get("Content-Length") != strconv.Itoa(test.end-test.start) || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Type") != "application/octet-stream" || h.Get("Cache-Control") != "no-store" {
				t.Fatalf("%s %s: %d %v", method, test.span, w.Code, h)
			}
			want := data[test.start:test.end]
			if method == "HEAD" {
				want = nil
			}
			if !bytes.Equal(w.Body.Bytes(), want) {
				t.Fatal("incorrect bytes", test.span)
			}
		}
	}
	for _, ranges := range [][]string{
		{"bytes=1-0"}, {"bytes=4194308-"}, {"bytes=5-8,10-11"}, {"bytes=0-1", "bytes=3-4"}, {"items=0-1"}, {"bytes=-0"}, {"bytes=-"}, {"bytes=18446744073709551616-"}, {"bytes=0-0,garbage"},
	} {
		w := requestRange("GET", ranges...)
		if w.Code != 416 || w.Body.Len() != 0 || w.Header().Get("Content-Range") != "bytes */4194308" {
			t.Fatal("accepted invalid range", ranges, w.Code)
		}
	}
	if err := s.n.ClearFile(ctx, key); err != nil {
		t.Fatal(err)
	}
	if w := requestRange("GET", "bytes=0-15"); w.Code != 400 {
		t.Fatal("served cleared content", w.Code)
	}
}

func TestSingleRangeBoundaries(t *testing.T) {
	for _, tc := range []struct {
		span             string
		size, start, end uint64
		ok               bool
	}{
		{"bytes=-1234", 30, 0, 30, true},
		{"bytes=0-1", 0, 0, 0, false},
		{"bytes=0-", manifest.MaxSize, 0, manifest.MaxSize, true},
		{"bytes=1099511627775-", manifest.MaxSize, manifest.MaxSize - 1, manifest.MaxSize, true},
		{"bytes=1099511627776-", manifest.MaxSize, 0, 0, false},
	} {
		start, end, ok := byteRange(tc.span, tc.size)
		if ok != tc.ok || ok && (tc.start != start || tc.end != end) {
			t.Fatalf("%+v: got %d %d %t", tc, start, end, ok)
		}
	}
}
