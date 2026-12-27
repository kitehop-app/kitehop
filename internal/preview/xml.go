package preview

import (
	"encoding/xml"
	"io"
)

const maxPart = 8 << 20

func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// The XML decoder allocates all attributes before returning a StartElement.
// Cap the amount it can read between tokens, before those allocations grow.
type tokenStream struct {
	limited
	offset, limit int64
	err           error
}

func (s *tokenStream) Read(p []byte) (int, error) {
	// Allow a one-byte probe at exactly maxPart so EOF is still valid.
	if s.err != nil {
		return 0, s.err
	}
	if s.offset >= s.limit {
		s.err = ErrTooLarge
		return 0, s.err
	}
	n, err := s.limited.Read(p[:min(int64(len(p)), s.limit-s.offset, maxPart-s.offset+1)])
	s.offset += int64(n)
	if s.offset > maxPart {
		n, err = 0, ErrTooLarge
	}
	if err != io.EOF {
		s.err = err
	}
	return n, err
}

// Decode only explicitly selected parts. The standard decoder does not
// load external entities. Bound tokens and nesting across the whole book.
func (r *reader) walk(file, root string, visit func(xml.Token) error) error {
	f := r.files[file]
	if f == nil {
		return ErrInvalid
	}
	if f.Flags&1 != 0 {
		return ErrUnsupported
	}
	if r.remaining < 0 || f.UncompressedSize64 > maxPart || f.UncompressedSize64 > uint64(r.remaining) {
		return ErrTooLarge
	}
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	stream := &tokenStream{limited: limited{r, src}}
	dec := xml.NewDecoder(stream)
	if root == "html" {
		dec.Entity = xml.HTMLEntity
	}
	depth := 0
	seen := false
	for !r.full {
		stream.limit = dec.InputOffset() + 1<<20
		token, err := dec.Token()
		// The decoder can return text before reporting an input error.
		// A truncated preview may stop before the next Token call.
		if stream.err != nil {
			return stream.err
		}
		if err == io.EOF {
			if !seen || depth != 0 {
				return ErrInvalid
			}
			return nil
		}
		if err != nil {
			return err
		}
		r.tokens++
		if r.tokens > 400000 {
			return ErrTooLarge
		}
		if err := r.ctx.Err(); err != nil {
			return err
		}
		switch t := token.(type) {
		case xml.StartElement:
			if depth == 0 {
				if seen || t.Name.Local != root {
					return ErrInvalid
				}
				seen = true
			}
			depth++
			if depth > 64 || len(t.Attr) > 512 {
				return ErrTooLarge
			}
		case xml.EndElement:
			depth--
		}
		if err := visit(token); err != nil {
			return err
		}
	}
	return nil
}
