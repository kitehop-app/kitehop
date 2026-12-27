package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

// Vite uses manifest keys for imports, and output filenames for CSS and
// assets. Only the latter are ever used as paths.
type chunk struct {
	File                                 string
	IsEntry                              bool
	Imports, DynamicImports, CSS, Assets []string
}

// Keep the allowed types aligned with the window's static file handler.
// A flat, hashed filename also rules out drive prefixes, ADS and traversal.
var assetName = regexp.MustCompile(`^assets/[a-zA-Z0-9_][a-zA-Z0-9_.-]*-[a-zA-Z0-9_-]+\.(js|mjs|css|png|svg|webp|jpg|jpeg|ico|woff|woff2)$`)

func inventory(manifest map[string]chunk) (map[string]bool, error) {
	entry := manifest["index.html"]
	if !entry.IsEntry {
		return nil, errors.New("missing Vite entry for index.html")
	}
	files := make(map[string]bool)
	seen := make(map[string]bool)
	todo := []string{"index.html"}
	for len(todo) > 0 {
		key := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if seen[key] {
			continue
		}
		seen[key] = true
		c, ok := manifest[key]
		if !ok || (path.Ext(c.File) != ".js" && path.Ext(c.File) != ".mjs") {
			return nil, fmt.Errorf("missing script for %q", key)
		}
		files[c.File] = true
		for _, file := range c.CSS {
			if path.Ext(file) != ".css" {
				return nil, fmt.Errorf("invalid stylesheet %q", file)
			}
			files[file] = true
		}
		for _, file := range c.Assets {
			files[file] = true
		}
		todo = append(todo, c.Imports...)
		todo = append(todo, c.DynamicImports...)
	}
	for file := range files {
		if !assetName.MatchString(file) || len(file) > 240 {
			return nil, fmt.Errorf("invalid web asset %q", file)
		}
	}
	return files, nil
}

// Reject stale HTML pointing to another build. Do not infer dependencies
// from string literals in minified code.
func checkPage(page []byte, entry chunk, files map[string]bool) error {
	z := html.NewTokenizer(bytes.NewReader(page))
	var scripts int
	for {
		switch z.Next() {
		case html.ErrorToken:
			if err := z.Err(); err != io.EOF {
				return err
			}
			if scripts != 1 || !bytes.Contains(page, []byte("<title>KiteHop</title>")) {
				return errors.New("expected the KiteHop production page")
			}
			return nil
		case html.StartTagToken, html.SelfClosingTagToken:
			tok := z.Token()
			var scriptFile string
			for _, a := range tok.Attr {
				switch a.Key {
				case "src", "href", "poster":
					file, ok := strings.CutPrefix(a.Val, "/")
					if !ok || !files[file] {
						return fmt.Errorf("unexpected page dependency %q", a.Val)
					}
					if a.Key == "src" {
						scriptFile = file
					}
				case "srcset":
					return errors.New("unsupported page source set")
				}
			}
			if tok.Data == "script" {
				if scriptFile != entry.File {
					return errors.New("page and Vite manifest have different entry points")
				}
				scripts++
			}
		}
	}
}

func openWeb(root *os.Root, name string) (*os.File, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, fmt.Errorf("expected a nonempty regular file at %s", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	if st, err := f.Stat(); err != nil || !os.SameFile(info, st) {
		f.Close()
		return nil, fmt.Errorf("web asset changed during packaging: %s", name)
	}
	return f, nil
}

func readWeb(root *os.Root, name string) ([]byte, error) {
	f, err := openWeb(root, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const maxMetadata = 2 << 20
	b, err := io.ReadAll(io.LimitReader(f, maxMetadata+1))
	if len(b) > maxMetadata {
		return nil, fmt.Errorf("oversized build metadata: %s", name)
	}
	return b, err
}

func copyWeb(src, dest string) error {
	if st, err := os.Lstat(src); err != nil || !st.IsDir() {
		return errors.New("expected a regular web build directory")
	}
	root, err := os.OpenRoot(src)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, dir := range []string{".vite", "assets"} {
		if st, err := root.Lstat(dir); err != nil || !st.IsDir() {
			return errors.New("rebuild the web interface with npm run build --prefix web")
		}
	}
	b, err := readWeb(root, ".vite/manifest.json")
	if err != nil {
		return err
	}
	var manifest map[string]chunk
	if err := json.Unmarshal(b, &manifest); err != nil {
		return err
	}
	files, err := inventory(manifest)
	if err != nil {
		return err
	}
	page, err := readWeb(root, "index.html")
	if err != nil {
		return err
	}
	if err := checkPage(page, manifest["index.html"], files); err != nil {
		return err
	}
	// An unknown output may be an untracked dependency. Never silently
	// publish a bundle missing a new kind of resource.
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if len(entries) != 3 {
		return errors.New("unexpected files at the root of the web build")
	}
	assets, err := os.ReadDir(filepath.Join(src, "assets"))
	if err != nil {
		return err
	}
	for _, a := range assets {
		name := "assets/" + a.Name()
		if !a.Type().IsRegular() {
			return fmt.Errorf("unexpected file type for %s", name)
		}
		if !files[name] && path.Ext(name) != ".map" && path.Ext(name) != ".md" {
			return fmt.Errorf("unlisted web output %s", name)
		}
	}
	if err := os.MkdirAll(filepath.Join(dest, "assets"), 0755); err != nil {
		return err
	}
	for name := range files {
		in, err := openWeb(root, name)
		if err != nil {
			return err
		}
		out, err := os.OpenFile(filepath.Join(dest, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			in.Close()
			return err
		}
		_, err = io.Copy(out, in)
		if err = errors.Join(err, in.Close(), out.Close()); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dest, "index.html"), page, 0644)
}

// Keep the Windows upgrade receipt outside the served directory.
func assetReceipt(root string) (string, error) {
	dir := filepath.Join(root, "web", "dist", "assets")
	files, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var list []string
	for _, f := range files {
		in, err := os.Open(filepath.Join(dir, f.Name()))
		if err != nil {
			return "", err
		}
		h := sha256.New()
		_, err = io.Copy(h, in)
		if err = errors.Join(err, in.Close()); err != nil {
			return "", err
		}
		list = append(list, fmt.Sprintf("%x %s", h.Sum(nil), f.Name()))
	}
	slices.Sort(list)
	return strings.Join(list, "\r\n") + "\r\n", nil
}
