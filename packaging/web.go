package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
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

// Windows recognizes device names even when another extension follows.
var windowsDevice = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])\.`)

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
	// Fail even on case-sensitive builders. These all-ASCII paths may
	// later be installed on a case-insensitive filesystem.
	folded := make(map[string]string)
	for file := range files {
		if !assetName.MatchString(file) || len(file) > 240 || windowsDevice.MatchString(path.Base(file)) {
			return nil, fmt.Errorf("invalid web asset %q", file)
		}
		key := strings.ToLower(file)
		if prior, ok := folded[key]; ok {
			return nil, fmt.Errorf("conflicting web assets %q and %q", prior, file)
		}
		folded[key] = file
	}
	return files, nil
}

// Reject stale HTML pointing to another build. Do not infer dependencies
// from string literals in minified code.
func checkPage(page []byte, entry chunk, files map[string]bool) error {
	z := html.NewTokenizer(bytes.NewReader(page))
	styles := make(map[string]bool)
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
			for _, css := range entry.CSS {
				if !styles[css] {
					return fmt.Errorf("page is missing stylesheet %q", css)
				}
			}
			return nil
		case html.StartTagToken, html.SelfClosingTagToken:
			tok := z.Token()
			// The tokenizer keeps the first occurrence of each attribute,
			// matching the URL a browser will load.
			var src, href, rel string
			for _, a := range tok.Attr {
				switch a.Key {
				case "src", "href", "poster":
					file, ok := strings.CutPrefix(a.Val, "/")
					if !ok || !files[file] {
						return fmt.Errorf("unexpected page dependency %q", a.Val)
					}
					if a.Key == "src" {
						src = file
					} else if a.Key == "href" {
						href = file
					}
				case "rel":
					rel = strings.ToLower(a.Val)
				case "srcset":
					return errors.New("unsupported page source set")
				}
			}
			if tok.Data == "link" && slices.Contains(strings.Fields(rel), "stylesheet") {
				styles[href] = true
			}
			if tok.Data == "script" {
				if src != entry.File {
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

// Pin each directory for both enumeration and reads. A replaced path
// must not redirect one of those operations to a different build.
func webDir(parent *os.Root, name string) (*os.Root, error) {
	lstat, open := os.Lstat, os.OpenRoot
	if parent != nil {
		lstat, open = parent.Lstat, parent.OpenRoot
	}
	info, err := lstat(name)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("expected web build directory %q; rebuild with npm run build --prefix web", name)
	}
	root, err := open(name)
	if err != nil {
		return nil, err
	}
	if st, err := root.Stat("."); err != nil || !os.SameFile(info, st) {
		root.Close()
		return nil, fmt.Errorf("web build directory changed during packaging: %s", name)
	}
	return root, nil
}

func copyWeb(src, dest string) error {
	root, err := webDir(nil, src)
	if err != nil {
		return err
	}
	defer root.Close()
	vite, err := webDir(root, ".vite")
	if err != nil {
		return err
	}
	defer vite.Close()
	assetDir, err := webDir(root, "assets")
	if err != nil {
		return err
	}
	defer assetDir.Close()
	b, err := readWeb(vite, "manifest.json")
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
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	if len(entries) != 3 {
		return errors.New("unexpected files at the root of the web build")
	}
	assets, err := fs.ReadDir(assetDir.FS(), ".")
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
		in, err := openWeb(assetDir, path.Base(name))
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
