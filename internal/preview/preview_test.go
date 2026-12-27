package preview

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func bundle(t *testing.T, parts ...string) []byte {
	t.Helper()
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for i := 0; i < len(parts); i += 2 {
		w, err := z.Create(parts[i])
		check(t, err)
		_, err = io.WriteString(w, parts[i+1])
		check(t, err)
	}
	check(t, z.Close())
	return out.Bytes()
}
func want(t *testing.T, name string, data []byte, sections ...Section) {
	t.Helper()
	doc, err := Read(t.Context(), name, data)
	check(t, err)
	if doc.Truncated || !reflect.DeepEqual(sections, doc.Sections) {
		t.Fatalf("unexpected preview: %+v", doc)
	}
}
func TestWordPages(t *testing.T) {
	data := bundle(t, "word/document.xml", `<w:document xmlns:w="word"><w:body><w:p><w:r><w:t>Hello </w:t><w:t>世界</w:t></w:r><w:del><w:r><w:t>deleted</w:t></w:r></w:del></w:p><w:p><w:r><w:br w:type="page"/><w:lastRenderedPageBreak/><w:t>&lt;b&gt; &amp; text</w:t><w:tab/><w:t>42</w:t></w:r></w:p></w:body></w:document>`,
		"word/vbaProject.bin", "macro", "word/header1.xml", "header")
	for _, ext := range []string{".DOcX", ".docm", ".dotx", ".dotm"} {
		want(t, "mix"+ext, data, Section{Text: "Hello 世界"}, Section{Text: "<b> & text\t42"})
	}
}

func TestSlidesUsePresentationOrder(t *testing.T) {
	data := bundle(t,
		"ppt/presentation.xml", `<p:presentation xmlns:p="pres" xmlns:r="rel"><p:sldIdLst><p:sldId id="42" r:id="t"/><p:sldId id="43" r:id="s"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels", `<Relationships><Relationship Type="r/slide" Id="s" Target="slides/slide1.xml"/><Relationship Type="r/slide" Id="t" Target="/ppt/slides/slide10.xml"/></Relationships>`,
		"ppt/slides/slide1.xml", `<sld><p><t>Last</t></p></sld>`,
		"ppt/slides/slide10.xml", `<sld><p><t>First</t></p><p><t>Body</t></p></sld>`,
		"ppt/slides/slide2.xml", `<sld><p><t>Not in the slide list</t></p></sld>`)
	want(t, "show.pptx", data, Section{Text: "First\nBody"}, Section{Text: "Last"})
}

func TestSpreadsheetValues(t *testing.T) {
	data := bundle(t,
		"xl/workbook.xml", `<workbook xmlns:r="rel"><sheets><sheet name="First" r:id="s1"/><sheet name="Second" r:id="s2"/><sheet name="hidden" state="veryHidden" r:id="s3"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels", `<Relationships><Relationship Id="s1" Type="rel/worksheet" Target="worksheets/sheet2.xml"/><Relationship Id="s2" Type="rel/worksheet" Target="/xl/worksheets/sheet1.xml"/><Relationship Id="s3" Type="rel/worksheet" Target="worksheets/hidden.xml"/></Relationships>`,
		"xl/sharedStrings.xml", `<sst><si><r><t>苏</t></r><r><t>州</t></r><rPh><t>phonetic</t></rPh></si></sst>`,
		"xl/worksheets/sheet1.xml", `<worksheet><sheetData><row><c t="inlineStr"><is><t>abc</t></is></c></row></sheetData></worksheet>`,
		"xl/worksheets/sheet2.xml", `<worksheet><sheetData><row><c t="s" r="B2"><v>0</v></c><c r="D2"><f>untrusted()</f><v>3</v></c></row><row hidden="1"><c><v>hidden</v></c></row><row><c r="A4" t="inlineStr"><is><t>=literal</t></is></c></row></sheetData></worksheet>`)
	want(t, "data.xlsx", data, Section{Title: "First", Rows: [][]string{{"", "苏州", "", "3"}, {"=literal"}}}, Section{Title: "Second", Rows: [][]string{{"abc"}}})
}

func TestOpenDocument(t *testing.T) {
	build := func(xml string) []byte {
		return bundle(t, "content.xml", "<document-content>"+xml+"</document-content>")
	}
	want(t, "test.odp", build(`<page name="A"><p>One</p><notes><p>Comment</p></notes></page><page name="B"><p>Two</p></page>`), Section{Title: "A", Text: "One"}, Section{Title: "B", Text: "Two"})
	want(t, "test.odt", build(`<scripts><p>hidden</p></scripts><h>Title</h><p>Walk <span>now</span></p>`), Section{Text: "Title\nWalk now"})
	want(t, "data.ods", build(`<table name="T"><table-row number-rows-repeated="2"><table-cell/><table-cell number-columns-repeated="2" value="1"/><table-cell number-columns-repeated="16381"/></table-row><table-row number-rows-repeated="100000"><table-cell/></table-row></table>`), Section{Title: "T", Rows: [][]string{{"", "1", "1"}, {"", "1", "1"}}})
}

func TestEPUBReadingOrder(t *testing.T) {
	data := bundle(t,
		"META-INF/container.xml", `<container><rootfiles><rootfile full-path="EPUB/package.opf"/></rootfiles></container>`,
		"EPUB/package.opf", `<package><manifest>
 <item id="skip" href="https://example.invalid/file" media-type="application/xhtml+xml"/>
 <item id="other" href="a.xhtml" media-type="application/xhtml+xml"/>
 <item id="entry" href="file%20one.xhtml#part" media-type="application/xhtml+xml"/>
 </manifest><spine><itemref idref="skip"/><itemref idref="entry"/><itemref idref="other"/></spine></package>`,
		"EPUB/file one.xhtml", `<!DOCTYPE html><html><head><title>雨</title><style>bad</style></head><body><script>bad</script><p>Hello <span>world</span>.</p></body></html>`,
		"EPUB/a.xhtml", `<html><body>Bye</body></html>`)
	want(t, "book.epub", data, Section{Title: "雨", Text: "Hello world."}, Section{Text: "Bye"})
	for _, ref := range []string{"../../bad", "//example.invalid/bad", "file:///bad", "a\\b", "%2E%2E/%2E%2E/bad"} {
		if resolve("root/book", ref) != "" {
			t.Errorf("accepted %q", ref)
		}
	}
}

func gzipData(t *testing.T, data []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	g := gzip.NewWriter(&out)
	_, err := g.Write(data)
	check(t, err)
	check(t, g.Close())
	return out.Bytes()
}

func TestArchiveListing(t *testing.T) {
	var out bytes.Buffer
	tarball := tar.NewWriter(&out)
	check(t, tarball.WriteHeader(&tar.Header{Name: "目录/file.txt", Size: 3, Mode: 0600}))
	_, err := tarball.Write([]byte("abc"))
	check(t, err)
	check(t, tarball.Close())
	listing := Section{Rows: [][]string{{"目录/file.txt", "3"}}}
	want(t, "archive.tar", out.Bytes(), listing)
	for _, name := range []string{"a.tar.gz", "a.TGZ"} {
		want(t, name, gzipData(t, out.Bytes()), listing)
	}
	want(t, "Notes.TXT.GZ", gzipData(t, []byte("abc")), Section{Rows: [][]string{{"Notes.TXT", "3"}}})
	inner := bundle(t, "inside", "secret")
	outer := bundle(t, "目录/", "", "status\u202e.txt", "abc", "nested.zip", string(inner))
	doc, err := Read(t.Context(), "data.zip", outer)
	check(t, err)
	rows := doc.Sections[0].Rows
	if len(rows) != 3 || rows[0][1] != "" || rows[1][0] != "status.txt" || rows[2][0] != "nested.zip" {
		t.Fatal(rows)
	}
}

func TestLimits(t *testing.T) {
	build := func(xml string) []byte { return bundle(t, "word/document.xml", "<document>"+xml+"</document>") }
	for _, tc := range []struct {
		name string
		data []byte
		want error
	}{
		{"a.exe", nil, ErrUnsupported},
		{"a.zip", []byte("bad"), ErrInvalid},
		{"a.pptx", bundle(t, "a", "b"), ErrInvalid},
		{"a.docx", build("<p><t>x</p>"), ErrInvalid},
		{"a.docx", build(strings.Repeat("<p>", 65) + strings.Repeat("</p>", 65)), ErrTooLarge},
		{"a.docx", build(strings.Repeat("x", maxPart)), ErrTooLarge},
		{"a.docx", build("<t>" + strings.Repeat("x", 2<<20) + "</t>"), ErrTooLarge},
		{"a.zip", bytes.Repeat([]byte("PK\x01\x02"), maxEntries+1), ErrTooLarge},
		{"a.tar", make([]byte, maxInput+1), ErrTooLarge},
	} {
		if _, err := Read(t.Context(), tc.name, tc.data); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}
	data := build("<t>" + strings.Repeat("字", maxText/3+1) + "</t>")
	doc, err := Read(t.Context(), "large.docx", data)
	check(t, err)
	if !doc.Truncated || len(doc.Sections) != 1 || len(doc.Sections[0].Text) > maxText || !utf8.ValidString(doc.Sections[0].Text) {
		t.Fatal("text not bounded on a UTF-8 boundary")
	}
	doc, err = Read(t.Context(), "large.ods", bundle(t, "content.xml", `<document-content><table><table-row number-rows-repeated="4294967296"><table-cell number-columns-repeated="500000" value="x"/></table-row></table></document-content>`))
	check(t, err)
	if !doc.Truncated || len(doc.Sections[0].Rows)*maxColumns > maxCells {
		t.Fatal("repeat count escaped bounds")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Read(ctx, "a.docx", data); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func FuzzRead(f *testing.F) {
	for _, name := range []string{"a.docx", "a.zip", "a.tar.gz", "a.xlsm", "a.epub", "a.ods"} {
		f.Add(name, []byte("PK\x03\x04"))
	}
	f.Fuzz(func(t *testing.T, name string, data []byte) {
		if len(name) > 256 || len(data) > 1<<20 {
			t.Skip()
		}
		doc, err := Read(t.Context(), name, data)
		if err == nil {
			b, e := json.Marshal(doc)
			if e != nil || len(doc.Sections) > maxSections || len(b) > maxText*8 {
				t.Fatal("unbounded document")
			}
		}
	})
}

func TestLayoutTabsAndHiddenSlides(t *testing.T) {
	want(t, "tabs.docx", bundle(t, "word/document.xml",
		`<document><p><t>A</t></p><p><pPr><tabs><tab pos="720"/></tabs></pPr><t>B</t><tab/><t>C</t></p></document>`),
		Section{Text: "A\nB\tC"})
	want(t, "tabs.pptx", bundle(t,
		"ppt/presentation.xml", `<presentation xmlns:r="rel"><sldId r:id="a"/><sldId r:id="b"/><sldId r:id="c"/></presentation>`,
		"ppt/_rels/presentation.xml.rels", `<Relationships><Relationship Type="r/slide" Id="a" Target="A"/><Relationship Type="r/slide" Id="b" Target="B"/><Relationship Type="r/slide" Id="c" Target="C"/></Relationships>`,
		"ppt/A", `<sld show="0"><t>hidden</t></sld>`,
		"ppt/B", `<sld><p><t>A</t></p><p><pPr><tabLst><tab pos="1"/></tabLst></pPr><t>B&#9;C</t></p></sld>`,
		"ppt/C", `<sld show="false"><t>hidden</t></sld>`),
		Section{Text: "A\nB\tC"})
}

func TestVisibleTableCells(t *testing.T) {
	const row = `<table-row><table-cell number-columns-repeated="64"/><table-cell value="hidden"/></table-row>`
	const hidden = `<table display="false">` + row + `</table><scripts><table/><!-- script --></scripts><tracked-changes><table/></tracked-changes>`
	const visible = `<table><table-row><table-cell value="42"><annotation><p>ignored</p></annotation><p>42</p></table-cell><table-cell><annotation><p>ignored</p></annotation></table-cell></table-row></table>`
	want(t, "notes.ods", bundle(t, "content.xml", "<document-content>"+hidden+visible+"</document-content>"), Section{Rows: [][]string{{"42"}}})
	if _, err := Read(t.Context(), "nested.ods", bundle(t, "content.xml", `<document-content><table><table display="false"/></table></document-content>`)); err != ErrInvalid {
		t.Fatal(err)
	}
}

func TestOverwideTables(t *testing.T) {
	xlsx := bundle(t,
		"xl/workbook.xml", `<workbook xmlns:r="rel"><sheet r:id="a"/></workbook>`,
		"xl/_rels/workbook.xml.rels", `<Relationships><Relationship Type="r/worksheet" Id="a" Target="sheet.xml"/><Relationship Type="r/sharedStrings" Id="b" Target="SharedStrings.xml"/></Relationships>`,
		"xl/SharedStrings.xml", `<sst><si><t>a</t></si></sst>`,
		"xl/sheet.xml", `<worksheet><row><c t="s" r="A1"><v>0</v></c><c r="BM1"><v>wide</v></c></row><row><c r="BM2"><v>only-wide</v></c></row></worksheet>`)
	ods := bundle(t, "content.xml", `<document-content><table>
		<table-row number-rows-repeated="1000"><table-cell number-columns-repeated="64"/><table-cell value="wide"/></table-row>
		<table-row><table-cell value="a"/></table-row></table></document-content>`)
	for name, data := range map[string][]byte{"wide.ods": ods, "wide.xlsx": xlsx} {
		doc, err := Read(t.Context(), name, data)
		check(t, err)
		if !doc.Truncated || !reflect.DeepEqual(doc.Sections, []Section{{Rows: [][]string{{"a"}}}}) {
			t.Errorf("%s: unexpected wide table", name)
		}
	}
}

func TestSheetLimitSkipsUnreadableTail(t *testing.T) {
	data := bundle(t, "xl/workbook.xml", `<workbook xmlns:r="rel">`+strings.Repeat(`<sheet r:id="a"/>`, maxSections)+`<sheet r:id="missing"/></workbook>`,
		"xl/_rels/workbook.xml.rels", `<Relationships><Relationship Type="r/worksheet" Id="a" Target="sheet.xml"/><Relationship Type="r/worksheet" Id="missing" Target="missing.xml"/></Relationships>`,
		"xl/sheet.xml", "<worksheet/>")
	doc, err := Read(t.Context(), "book.xlsx", data)
	check(t, err)
	if len(doc.Sections) != maxSections || !doc.Truncated {
		t.Fatal("section limit not applied")
	}
}
