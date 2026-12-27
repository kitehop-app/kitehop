package preview

import (
	"encoding/xml"
	"slices"
	"strconv"
	"strings"
)

func (r *reader) sharedStrings() ([]string, error) {
	var values []string
	var text strings.Builder
	var capture, phonetic bool
	err := r.walk("xl/sharedStrings.xml", "sst", func(tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				text.Reset()
			case "rPh":
				phonetic = true
			case "t":
				capture = !phonetic
			}
		case xml.CharData:
			if capture {
				text.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "rPh":
				phonetic = false
			case "t":
				capture = false
			case "si":
				if len(values) >= 100000 {
					return ErrTooLarge
				}
				values = append(values, text.String())
			}
		}
		return nil
	})
	return values, err
}

func repeats(e xml.StartElement, what string, limit int) int {
	n, err := strconv.ParseUint(attr(e, what), 10, 64)
	if err != nil || n == 0 {
		return 1
	}
	return int(min(n, uint64(limit+1)))
}

// Excel does not write placeholder cells for missing columns.
func column(ref string, fallback int) int {
	n := 0
	for _, c := range ref {
		if c < 'A' || c > 'Z' {
			break
		}
		n = n*26 + int(c-'A') + 1
		if n > maxColumns {
			return maxColumns
		}
	}
	if n == 0 {
		return fallback
	}
	return n - 1
}

func (r *reader) table(file, title string, shared []string, ods bool) error {
	root, rowTag, cellTag := "worksheet", "row", "c"
	var section *Section
	if ods {
		root, rowTag, cellTag = "document-content", "table-row", "table-cell"
	} else {
		section = r.section(title)
	}
	var fields []string
	var text strings.Builder
	var kind, fallback string
	var inRow, inCell, capture, hidden bool
	var col, cols, rows int
	return r.walk(file, root, func(tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			tag := t.Name.Local
			switch {
			case ods && tag == "table":
				if inRow {
					return ErrInvalid
				}
				if attr(t, "display") != "false" {
					section = r.section(attr(t, "name"))
				}
			case tag == rowTag:
				if inRow {
					return ErrInvalid
				}
				inRow, fields, col, rows = true, nil, 0, 1
				hidden = attr(t, "hidden") == "1" || attr(t, "hidden") == "true" || attr(t, "visibility") == "collapse"
				if ods {
					rows = repeats(t, "number-rows-repeated", maxRows)
				}
			case inRow && (tag == cellTag || ods && tag == "covered-table-cell"):
				if inCell {
					return ErrInvalid
				}
				inCell, capture, cols = true, false, 1
				text.Reset()
				kind, fallback = attr(t, "t"), ""
				if ods {
					cols = repeats(t, "number-columns-repeated", maxColumns)
					for _, key := range []string{"string-value", "date-value", "time-value", "boolean-value", "value"} {
						if fallback = attr(t, key); fallback != "" {
							break
						}
					}
				} else {
					col = column(attr(t, "r"), col)
				}
			case inCell && ods && tag == "p":
				if text.Len() > 0 {
					text.WriteByte('\n')
				}
				capture = true
			case inCell && !ods && (tag == "v" || tag == "t" && kind == "inlineStr"):
				capture = true
			}
		case xml.CharData:
			if capture {
				text.Write(t)
			}
		case xml.EndElement:
			tag := t.Name.Local
			switch {
			case ods && tag == "table":
				section = nil
			case tag == rowTag:
				if len(fields) > 0 && section != nil && !hidden {
					for i := 0; i < rows && !r.full; i++ {
						r.row(section, slices.Clone(fields))
					}
				}
				inRow = false
			case tag == cellTag || ods && tag == "covered-table-cell":
				inCell, capture = false, false
				if cols == 0 || !inRow {
					return ErrInvalid
				}
				value := text.String()
				if value == "" {
					value = fallback
				}
				if !ods && kind == "s" && value != "" {
					n, err := strconv.Atoi(strings.TrimSpace(value))
					if err != nil || n < 0 || n >= len(shared) {
						return ErrInvalid
					}
					value = shared[n]
				}
				// Blank repeated cells frequently extend to the end of a sheet.
				// Advance position without materializing them.
				if value != "" && !hidden {
					if col+cols > maxColumns {
						r.doc.Truncated = true
					}
					for len(fields) < min(col+cols, maxColumns) {
						fields = append(fields, "")
					}
					for i := col; i < min(col+cols, maxColumns); i++ {
						fields[i] = value
					}
				}
				col = min(maxColumns, col+cols)
			case ods && tag == "p" || !ods && (tag == "v" || tag == "t"):
				capture = false
			}
		}
		return nil
	})
}
