package preview

import (
	"encoding/xml"
	"strings"
)

type format string

const (
	word    format = "document"
	slide   format = "sld"
	writer  format = "document-content"
	impress format = "presentation"
	chapter format = "html"
)

func (r *reader) prose(file string, kind format) error {
	root := string(kind)
	if kind == impress {
		root = string(writer)
	}
	var text, title strings.Builder
	var skip, inside int
	var heading string
	var inTitle bool
	var lastBreak bool
	finish := func() {
		content := strings.TrimSpace(text.String())
		if content != "" || heading != "" || kind == slide {
			if s := r.section(heading); s != nil {
				s.Text = r.take(content)
			}
		}
		text.Reset()
		heading = ""
	}
	line := func() {
		if text.Len() != 0 && !lastBreak {
			text.WriteByte('\n')
			lastBreak = true
		}
	}
	err := r.walk(file, root, func(tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			if skip > 0 {
				skip++
				return nil
			}
			switch name {
			case "script", "style", "scripts", "del", "annotation", "tracked-changes", "notes", "noscript", "iframe", "object", "svg":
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
					text.WriteByte(' ')
				}
			}
			if name == "tab" {
				text.WriteByte('\t')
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
					title.Write(t)
				} else if inside > 0 {
					text.Write(t)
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
