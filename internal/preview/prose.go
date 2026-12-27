package preview

import (
	"bytes"
	"encoding/xml"
	"strings"
	"unicode"
	"unicode/utf8"
)

type format string

const (
	word    format = "document"
	slide   format = "sld"
	writer  format = "document-content"
	impress format = "presentation"
	chapter format = "html"
)

// Clip while decoding, not after buffering a whole chapter. Whitespace
// beyond the budget only counts if followed by another visible character.
type proseText struct {
	strings.Builder
	clipped bool
}

func (b *proseText) append(data []byte, budget int) bool {
	if b.clipped {
		return len(bytes.TrimSpace(data)) != 0
	}
	if b.Len() == 0 {
		data = bytes.TrimLeftFunc(data, unicode.IsSpace)
	}
	n := max(0, budget-b.Len())
	if len(data) <= n {
		b.Write(data)
		return false
	}
	for n > 0 && !utf8.RuneStart(data[n]) {
		n--
	}
	b.Write(data[:n])
	b.clipped = true
	return len(bytes.TrimSpace(data[n:])) != 0
}

func (r *reader) prose(file string, kind format) error {
	root := string(kind)
	if kind == impress {
		root = string(writer)
	}
	var text, title proseText
	var skip, inside int
	var heading string
	var inTitle bool
	var lastBreak, seenRoot, hidden bool
	finish := func() {
		if r.full || hidden {
			return
		}
		content := strings.TrimSpace(text.String())
		if content != "" || heading != "" || kind == slide {
			if s := r.section(heading); s != nil {
				s.Text = r.take(content)
			}
		}
		text = proseText{}
		heading = ""
		lastBreak = false
	}
	write := func(dst *proseText, data []byte) {
		budget := maxText - r.text
		if dst == &text {
			budget -= len(heading)
		}
		if dst.append(data, budget) {
			if dst == &title {
				heading = strings.TrimSpace(title.String())
			}
			finish()
			r.stop()
		}
	}
	line := func() {
		if text.Len() != 0 && !lastBreak {
			write(&text, []byte{'\n'})
			lastBreak = true
		}
	}
	err := r.walk(file, root, func(tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			if !seenRoot {
				seenRoot = true
				if kind == slide && (attr(t, "show") == "0" || attr(t, "show") == "false") {
					hidden, skip = true, 1
					return nil
				}
			}
			if skip > 0 {
				skip++
				return nil
			}
			switch name {
			case "script", "style", "scripts", "del", "annotation", "tracked-changes", "notes", "noscript", "iframe", "object", "svg", "tabs", "tabLst":
				skip++
				return nil
			}
			switch kind {
			case word, slide:
				if name == "t" {
					inside++
				}
				if name == "br" && attr(t, "type") == "page" || name == "lastRenderedPageBreak" {
					finish()
				} else if name == "br" || name == "cr" {
					line()
				}
			case chapter:
				if name == "title" && inside == 0 {
					title = proseText{}
					inTitle = true
				}
				if name == "body" {
					inside++
				}
				if name == "br" {
					line()
				}
			case writer, impress:
				if name == "page" && kind == impress {
					finish()
					heading = attr(t, "name")
				}
				if name == "p" || name == "h" {
					inside++
				}
				if name == "line-break" {
					line()
				}
				if name == "s" && inside > 0 {
					write(&text, []byte{' '})
				}
			}
			if name == "tab" && (kind == word || (kind == writer || kind == impress) && inside > 0) {
				write(&text, []byte{'\t'})
			}
		case xml.EndElement:
			if skip > 0 {
				skip--
				return nil
			}
			name := t.Name.Local
			if kind == chapter && name == "title" && inTitle {
				heading = strings.TrimSpace(title.String())
				inTitle = false
			}
			if (kind == word || kind == slide) && name == "t" || kind == chapter && name == "body" ||
				(kind == writer || kind == impress) && (name == "p" || name == "h") {
				inside--
			}
			switch name {
			case "p", "h", "h1", "h2", "h3", "h4", "h5", "h6", "div", "li", "tr", "pre", "blockquote":
				line()
			}
		case xml.CharData:
			if skip == 0 {
				if inTitle {
					write(&title, t)
				} else if inside > 0 {
					write(&text, t)
					lastBreak = false
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	finish()
	return nil
}
