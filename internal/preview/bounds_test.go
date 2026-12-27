package preview

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestExpandedBytes(t *testing.T) {
	// Feed the meter directly, without a ZIP header or EOF size checks.
	data := strings.Repeat("x", maxPart+2)
	r := &reader{ctx: t.Context(), remaining: maxExpanded}
	expand := func(size int, want error) {
		t.Helper()
		source := strings.NewReader(data[:size])
		stream := &tokenStream{limited: limited{r, source}, limit: maxExpanded}
		n, err := io.Copy(io.Discard, stream)
		if !errors.Is(err, want) || want == nil && n != int64(size) || want != nil && source.Len() != 1 {
			t.Fatalf("expanded %d of %d, unread %d, err %v", n, size, source.Len(), err)
		}
	}
	expand(maxPart+2, ErrTooLarge)
	r.remaining = maxExpanded
	for range maxExpanded / maxPart {
		expand(maxPart, nil)
	}
	if r.remaining != 0 {
		t.Fatal("incorrect total", r.remaining)
	}
	expand(2, ErrTooLarge)
}

func TestUnderstatedZIPSize(t *testing.T) {
	// archive/zip rejects a size overrun on Read, even before EOF.
	// Keep every XML token small and avoid early text truncation.
	padding := "<x>" + strings.Repeat(" ", 32<<10) + "</x>"
	data := bundle(t, "word/document.xml", "<document>"+strings.Repeat(padding, 256)+"</document>")
	dir := bytes.LastIndex(data, []byte("PK\x01\x02"))
	if dir < 0 {
		t.Fatal("missing ZIP directory")
	}
	binary.LittleEndian.PutUint32(data[dir+24:], 100)
	r := &reader{ctx: t.Context(), remaining: maxExpanded}
	if err := r.read("a.docx", data); !errors.Is(err, zip.ErrFormat) || maxExpanded-r.remaining > 100 {
		t.Fatalf("read %d expanded bytes with a 100-byte declaration: %v", maxExpanded-r.remaining, err)
	}
	if _, err := Read(t.Context(), "a.docx", data); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestStopReadingLongProse(t *testing.T) {
	long := strings.Repeat("字", maxText/3+2)
	tail := strings.Repeat("<p>"+strings.Repeat(" ", 64<<10)+"</p>", 9)
	for _, tc := range []struct {
		kind    format
		content string
		isTitle bool
	}{
		{word, "<document><t>" + long + "</t>" + tail + "</document>", false},
		{writer, "<document-content><p>" + long + "</p>" + tail + "</document-content>", false},
		{chapter, "<html><head><title>" + long + "</title></head><body>" + tail + "</body></html>", true},
	} {
		r := &reader{ctx: t.Context(), remaining: maxExpanded}
		check(t, r.openZip(bundle(t, "part", tc.content), false))
		check(t, r.prose("part", tc.kind))
		if !r.doc.Truncated || len(r.doc.Sections) != 1 || maxExpanded-r.remaining > maxText+(32<<10) {
			t.Fatalf("%s: read %d expanded bytes", tc.kind, maxExpanded-r.remaining)
		}
		s := r.doc.Sections[0]
		text := s.Text
		if tc.isTitle {
			text = s.Title
		}
		if len(text) != maxText/3*3 || !utf8.ValidString(text) {
			t.Fatalf("%s: bad UTF-8 boundary, length %d", tc.kind, len(text))
		}
	}
	space := strings.Repeat(" ", maxText+1)
	want(t, "spaces.odt", bundle(t, "content.xml", "<document-content><p>"+space+"A<span/>"+space+"</p></document-content>"), Section{Text: "A"})
}

func TestEmptyCompressedTar(t *testing.T) {
	empty := gzipData(t, nil)
	emptyBzip := []byte("BZh9\x17\x72\x45\x38\x50\x90\x00\x00\x00\x00")
	want(t, "empty.txt.bz2", emptyBzip, Section{Rows: [][]string{{"empty.txt", "0"}}})
	for name, data := range map[string][]byte{"x.tgz": empty, "x.tar.gz": empty, "x.tar.bz2": emptyBzip, "x.tbz": emptyBzip, "x.tbz2": emptyBzip} {
		if _, err := Read(t.Context(), name, data); err != ErrInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	want(t, "empty.tar.gz", gzipData(t, make([]byte, 1024)), Section{})
}

func TestLargeCellBound(t *testing.T) {
	long := strings.Repeat("字", maxText/3+30)
	data := bundle(t, "values.xml", "<sst><si><t>"+long+"</t></si></sst>",
		"table.xml", `<worksheet><row hidden="1"><c t="s"><v>999</v></c></row><row><c t="s"><v>0</v></c></row></worksheet>`)
	r := &reader{ctx: t.Context(), remaining: maxExpanded}
	check(t, r.openZip(data, false))
	values, err := r.sharedStrings("values.xml")
	check(t, err)
	if len(values) != 1 || len(values[0]) != maxText+1 {
		t.Fatal("unbounded shared text")
	}
	check(t, r.table("table.xml", "", values, false))
	got := r.doc.Sections[0].Rows[0][0]
	if !r.doc.Truncated || !utf8.ValidString(got) || len(got) != maxText/3*3 {
		t.Fatal("unexpected cell truncation")
	}
}
