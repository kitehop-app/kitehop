// Package preview extracts inert reading views from local documents and
// archives. It never follows links, extracts files to disk or invokes a viewer.
package preview

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	ErrUnsupported = errors.New("preview: unsupported format")
	ErrTooLarge    = errors.New("preview: resource limit exceeded")
	ErrInvalid     = errors.New("preview: invalid document")
)

type Document struct {
	Sections  []Section `json:"sections"`
	Truncated bool      `json:"truncated,omitempty"`
}

type Section struct {
	Title string     `json:"title,omitempty"`
	Text  string     `json:"text,omitempty"`
	Rows  [][]string `json:"rows,omitempty"`
}

const (
	maxInput    = 32 << 20
	maxExpanded = 32 << 20
	maxText     = 512 << 10
	maxEntries  = 4096
	maxSections = 100
	maxRows     = 1200
	maxColumns  = 64
	maxCells    = 16000
)

type reader struct {
	ctx               context.Context
	files             map[string]*zip.File
	doc               Document
	remaining         int
	tokens            int
	text, rows, cells int
	full              bool
}

// Read accepts a filename as a format hint only. The data must already be
// available on the local device. Resource limits apply across all parts.
func Read(ctx context.Context, name string, data []byte) (Document, error) {
	if err := ctx.Err(); err != nil {
		return Document{}, err
	}
	if len(data) > maxInput {
		return Document{}, ErrTooLarge
	}
	r := &reader{ctx: ctx, remaining: maxExpanded, doc: Document{Sections: []Section{}}}
	err := r.read(name, data)
	if ctx.Err() != nil {
		return Document{}, ctx.Err()
	}
	if r.remaining < 0 {
		return Document{}, ErrTooLarge
	}
	if errors.Is(err, ErrUnsupported) || errors.Is(err, ErrTooLarge) {
		return Document{}, err
	}
	if err != nil {
		return Document{}, ErrInvalid
	}
	return r.doc, nil
}

func (r *reader) read(name string, data []byte) error {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".tar", ".gz", ".tgz", ".bz2", ".tbz", ".tbz2":
		return r.tarOrStream(name, data)
	case ".zip", ".jar", ".war", ".apk", ".cbz":
		return r.openZip(data, true)
	case ".docx", ".docm", ".dotx", ".dotm", ".pptx", ".pptm", ".ppsx", ".ppsm", ".potx", ".potm", ".xlsx", ".xlsm", ".xltx", ".xltm", ".odt", ".odp", ".ods", ".ott", ".otp", ".ots", ".epub":
		if err := r.openZip(data, false); err != nil {
			return err
		}
	default:
		return ErrUnsupported
	}
	switch ext {
	case ".docx", ".docm", ".dotx", ".dotm":
		return r.prose("word/document.xml", word)
	case ".pptx", ".pptm", ".ppsx", ".ppsm", ".potx", ".potm":
		return r.office(false)
	case ".xlsx", ".xlsm", ".xltx", ".xltm":
		return r.office(true)
	case ".odt", ".ott":
		return r.prose("content.xml", writer)
	case ".odp", ".otp":
		return r.prose("content.xml", impress)
	case ".ods", ".ots":
		return r.table("content.xml", "", nil, true)
	default:
		return r.book()
	}
}

// Meter actual expanded bytes, including data skipped between tar headers.
// Archive sizes are untrusted and must not be used to allocate buffers.
type limited struct {
	r   *reader
	src io.Reader
}

func (l limited) Read(p []byte) (int, error) {
	if err := l.r.ctx.Err(); err != nil {
		return 0, err
	}
	if l.r.remaining < 0 {
		return 0, ErrTooLarge
	}
	n, err := l.src.Read(p[:min(len(p), 32<<10, l.r.remaining+1)])
	l.r.remaining -= n
	if l.r.remaining < 0 {
		return 0, ErrTooLarge
	}
	return n, err
}

func plain(s string) string {
	return strings.Map(func(c rune) rune {
		if unicode.IsControl(c) && c != '\n' && c != '\t' || unicode.Is(unicode.Cf, c) && c != '\u200c' && c != '\u200d' {
			return -1
		}
		return c
	}, s)
}

func (r *reader) take(s string) string {
	if r.full {
		return ""
	}
	s = strings.ToValidUTF8(s, "�")
	n := maxText - r.text
	if len(s) > n {
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n]
		r.stop()
	}
	r.text += len(s)
	return plain(s)
}
func (r *reader) stop() { r.doc.Truncated = true; r.full = true }
func (r *reader) section(title string) *Section {
	if r.full || len(r.doc.Sections) >= maxSections {
		r.stop()
		return nil
	}
	r.doc.Sections = append(r.doc.Sections, Section{Title: r.take(title)})
	return &r.doc.Sections[len(r.doc.Sections)-1]
}
func (r *reader) row(s *Section, fields []string) {
	if s == nil || r.full {
		return
	}
	if r.rows == maxRows || r.cells+len(fields) > maxCells {
		r.stop()
		return
	}
	r.rows++
	r.cells += len(fields)
	for i, v := range fields {
		fields[i] = r.take(v)
	}
	s.Rows = append(s.Rows, fields)
}
