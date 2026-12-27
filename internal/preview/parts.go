package preview

import (
	"encoding/xml"
	"io/fs"
	"net/url"
	"path"
	"strings"
)

type part struct{ key, title string }

// Resolve a relationship as a key in the current archive, never an OS path.
func resolve(file, ref string) string {
	if len(ref) > 2048 {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil || u.IsAbs() || u.Host != "" || u.Path == "" || strings.Contains(u.Path, "\\") {
		return ""
	}
	name := strings.TrimPrefix(u.Path, "/")
	if name == u.Path {
		name = path.Join(path.Dir(file), name)
	}
	if len(name) > 2048 || !fs.ValidPath(name) {
		return ""
	}
	return name
}

// Use the workbook or presentation's relationship IDs. File numbers alone
// can give the wrong order after the user has rearranged slides or sheets.
func (r *reader) office(workbook bool) error {
	file, root, tag, kind := "ppt/presentation.xml", "presentation", "sldId", "/slide"
	if workbook {
		file, root, tag, kind = "xl/workbook.xml", "workbook", "sheet", "/worksheet"
	}
	var order []part
	err := r.walk(file, root, func(tok xml.Token) error {
		e, ok := tok.(xml.StartElement)
		if !ok || e.Name.Local != tag || attr(e, "state") == "hidden" || attr(e, "state") == "veryHidden" {
			return nil
		}
		for _, a := range e.Attr {
			if a.Name.Local == "id" && a.Name.Space != "" {
				order = append(order, part{a.Value, attr(e, "name")})
				if len(order) > maxEntries {
					return ErrTooLarge
				}
				break
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	rel := path.Join(path.Dir(file), "_rels", path.Base(file)+".rels")
	targets := map[string]string{}
	var sharedFile string
	err = r.walk(rel, "Relationships", func(tok xml.Token) error {
		e, ok := tok.(xml.StartElement)
		if !ok || e.Name.Local != "Relationship" || attr(e, "TargetMode") == "External" {
			return nil
		}
		switch {
		case workbook && strings.HasSuffix(attr(e, "Type"), "/sharedStrings"):
			sharedFile = resolve(file, attr(e, "Target"))
			if sharedFile == "" {
				return ErrInvalid
			}
		case strings.HasSuffix(attr(e, "Type"), kind):
			targets[attr(e, "Id")] = resolve(file, attr(e, "Target"))
			if len(targets) > maxEntries {
				return ErrTooLarge
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	var shared []string
	if workbook && sharedFile == "" && r.files["xl/sharedStrings.xml"] != nil {
		sharedFile = "xl/sharedStrings.xml"
	}
	if sharedFile != "" {
		shared, err = r.sharedStrings(sharedFile)
		if err != nil {
			return err
		}
	}
	for _, p := range order {
		target := targets[p.key]
		if target == "" {
			continue
		}
		if workbook {
			err = r.table(target, p.title, shared, false)
		} else {
			err = r.prose(target, slide)
		}
		if err != nil || r.full {
			return err
		}
	}
	if len(r.doc.Sections) == 0 {
		return ErrInvalid
	}
	return nil
}

func (r *reader) book() error {
	var file string
	err := r.walk("META-INF/container.xml", "container", func(tok xml.Token) error {
		if e, ok := tok.(xml.StartElement); ok && e.Name.Local == "rootfile" && file == "" {
			file = resolve("", attr(e, "full-path"))
		}
		return nil
	})
	if err != nil {
		return err
	}
	targets := map[string]string{}
	var order []string
	err = r.walk(file, "package", func(tok xml.Token) error {
		e, ok := tok.(xml.StartElement)
		if !ok {
			return nil
		}
		switch e.Name.Local {
		case "item":
			if attr(e, "media-type") == "application/xhtml+xml" {
				targets[attr(e, "id")] = resolve(file, attr(e, "href"))
			}
		case "itemref":
			if attr(e, "linear") != "no" {
				order = append(order, attr(e, "idref"))
			}
		}
		if len(targets) > maxEntries || len(order) > maxEntries {
			return ErrTooLarge
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, key := range order {
		if target := targets[key]; target != "" {
			if err := r.prose(target, chapter); err != nil || r.full {
				return err
			}
		}
	}
	if len(r.doc.Sections) == 0 {
		return ErrInvalid
	}
	return nil
}
