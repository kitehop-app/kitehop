package preview

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"io"
	"io/fs"
	"path"
	"strconv"
	"strings"
)

// List only the outer archive. Entry names are displayed as labels, never
// paths to be opened. Document references only resolve within the ZIP map.
func (r *reader) openZip(data []byte, list bool) error {
	// NewReader materializes the central directory before exposing the count.
	// Each directory entry needs this signature, even for ZIP64 archives.
	if bytes.Count(data, []byte("PK\x01\x02")) > maxEntries {
		return ErrTooLarge
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	if len(z.File) > maxEntries {
		return ErrTooLarge
	}
	r.files = make(map[string]*zip.File)
	var s *Section
	if list {
		s = r.section("")
	}
	for _, f := range z.File {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		if list {
			r.entry(s, f.Name, f.UncompressedSize64, f.FileInfo().IsDir())
			if r.full {
				break
			}
		} else if fs.ValidPath(f.Name) && !strings.Contains(f.Name, "\\") {
			if r.files[f.Name] != nil {
				return ErrInvalid
			}
			r.files[f.Name] = f
		}
	}
	return nil
}

func (r *reader) entry(s *Section, name string, size uint64, dir bool) {
	count := strconv.FormatUint(size, 10)
	if dir {
		count = ""
		name = strings.TrimSuffix(name, "/") + "/"
	}
	r.row(s, []string{strings.ReplaceAll(strings.ReplaceAll(name, "\n", " "), "\t", " "), count})
}

func (r *reader) tarOrStream(name string, data []byte) error {
	var src io.Reader = bytes.NewReader(data)
	raw := path.Ext(name)
	ext := strings.ToLower(raw)
	item := strings.TrimSuffix(path.Base(name), raw)
	switch ext {
	case ".tgz", ".gz":
		g, err := gzip.NewReader(src)
		if err != nil {
			return err
		}
		defer g.Close()
		if g.Name != "" {
			item = g.Name
		}
		src = g
	case ".tbz", ".tbz2", ".bz2":
		src = bzip2.NewReader(src)
	}
	src = limited{r, src}
	s := r.section("")
	if (ext == ".gz" || ext == ".bz2") && !strings.HasSuffix(strings.ToLower(name), ".tar"+ext) {
		n, err := io.Copy(io.Discard, src)
		if err != nil {
			return err
		}
		r.entry(s, item, uint64(n), false)
		return nil
	}
	start := r.remaining
	a := tar.NewReader(src)
	for !r.full {
		h, err := a.Next()
		if err == io.EOF {
			// Even an empty tar contains an end marker. Check the bytes
			// after decompression, not the length of the outer stream.
			if start-r.remaining < 512 {
				return ErrInvalid
			}
			break
		}
		if err != nil {
			return err
		}
		if h.Size < 0 {
			return ErrInvalid
		}
		r.entry(s, h.Name, uint64(h.Size), h.Typeflag == tar.TypeDir)
	}
	return nil
}
