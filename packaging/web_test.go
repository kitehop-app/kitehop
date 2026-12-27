package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestManifestIncludesLazyChunksAndWorker(t *testing.T) {
	o := fixture(t, target{"windows", "amd64"})
	// Import keys identify modules, and need not be output paths. Vite can
	// generate a cycle back to index.html from a lazily loaded chunk.
	m := `{
  "index.html":{"file":"assets/index-A1.js","isEntry":true,"css":["assets/index-A2.css"],"imports":["_shared-x.js"],"dynamicImports":["src/view.ts"]},
  "_shared-x.js":{"file":"assets/shared-x.js"},
  "src/view.ts":{"file":"assets/view-B.js","imports":["index.html","_shared-x.js"],"css":["assets/view-B.css"],"assets":["assets/pdf.worker.min-C.mjs","assets/face-D.woff2"],"dynamicImports":["src/nested.ts"]},
  "src/nested.ts":{"file":"assets/nested-Ab_C.js"},
  "node_modules/pdfjs-dist/build/pdf.worker.min.mjs":{"file":"assets/pdf.worker.min-C.mjs"}
 }`
	manifest := filepath.Join(o.assets, ".vite", "manifest.json")
	must(t, write(manifest, m))
	files := []string{"shared-x.js", "view-B.js", "view-B.css", "pdf.worker.min-C.mjs", "face-D.woff2", "nested-Ab_C.js"}
	for _, name := range files {
		must(t, write(filepath.Join(o.assets, "assets", name), name))
	}
	page := filepath.Join(o.assets, "index.html")
	must(t, write(page, string(read(t, page))+`<link rel="modulepreload" href="/assets/shared-x.js">`))
	dest := t.TempDir()
	must(t, copyWeb(o.assets, dest))
	for _, name := range append(files, "index-A1.js", "index-A2.css") {
		p := filepath.Join("assets", name)
		if !bytes.Equal(read(t, filepath.Join(dest, p)), read(t, filepath.Join(o.assets, p))) {
			t.Fatalf("changed asset %s", name)
		}
	}
	for _, name := range []string{".vite", "assets/index-A1.js.map", "assets/notes.md"} {
		if _, err := os.Lstat(filepath.Join(dest, name)); !os.IsNotExist(err) {
			t.Errorf("packaged non-runtime file %s", name)
		}
	}
	// Without the dependency edge, a detached manifest entry must not
	// authorize shipping another file from the build directory.
	must(t, write(manifest, strings.Replace(m, `"assets/pdf.worker.min-C.mjs",`, "", 1)))
	if err := copyWeb(o.assets, t.TempDir()); err == nil {
		t.Fatal("accepted a disconnected worker")
	}
	must(t, write(manifest, m))
	must(t, os.Remove(filepath.Join(o.assets, "assets", files[3])))
	if err := copyWeb(o.assets, t.TempDir()); err == nil {
		t.Fatal("missing worker did not fail the build")
	}
}

func TestInvalidManifest(t *testing.T) {
	for _, name := range []string{
		"", "assets/../index-X.js", "../assets/app-X.js", "assets/./app-X.js",
		"assets/a%2Fb-X.js", "/assets/app-X.js", "C:/assets/app-X.js", "assets/target-X.js:stream",
		`assets\index-X.js`, "assets/app-X.js.map", "assets/secret-X.db", "assets/a-X.html",
		"assets/sub/app-X.mjs", "assets/index-X.js?mode=raw", "assets/test.js",
		"assets/CoN.worker-X.js", "assets/nul.min-X.mjs", "assets/PRN.extra-X.png", "assets/aux.font-X.woff2",
		"assets/cOm1.a-X.js", "assets/LpT9.a-X.css",
	} {
		m := basicBuild()
		e := m["index.html"]
		e.Assets = []string{name}
		m["index.html"] = e
		if _, err := inventory(m); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	o := fixture(t, target{"windows", "amd64"})
	manifest := filepath.Join(o.assets, ".vite", "manifest.json")
	for _, content := range []string{"", "{", "null", "{}", `{"index.html":{"file":"assets/index-A1.js"}}`, strings.Repeat(" ", 2<<20) + "{}"} {
		must(t, write(manifest, content))
		if err := copyWeb(o.assets, t.TempDir()); err == nil {
			t.Fatal("accepted incomplete manifest")
		}
	}
	must(t, os.Remove(manifest))
	if err := copyWeb(o.assets, t.TempDir()); err == nil {
		t.Fatal("accepted a build without a manifest")
	}
}

func TestNoLinkedBuildInputs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink privileges are not guaranteed")
	}
	for _, name := range []string{"index.html", ".vite", ".vite/manifest.json", "assets", "assets/index-A1.js", "assets/index-A2.css", "."} {
		t.Run(name, func(t *testing.T) {
			o := fixture(t, target{"windows", "amd64"})
			p := filepath.Join(o.assets, name)
			other := filepath.Join(t.TempDir(), "outside")
			must(t, os.Rename(p, other))
			must(t, os.Symlink(other, p))
			if err := copyWeb(o.assets, t.TempDir()); err == nil {
				t.Fatal("packaged a link")
			}
		})
	}
}

func TestPortableAssetNames(t *testing.T) {
	for _, tc := range []struct {
		names []string
		ok    bool
	}{
		{[]string{"assets/Icon-A1.svg", "assets/icon-a1.svg"}, false},
		{[]string{"assets/INDEX-A1.js"}, false},
		{[]string{"assets/index-a2.css"}, false},
		{[]string{"assets/worker-Ab.mjs", "assets/worker-aB.mjs"}, false},
		{[]string{"assets/worker-Ab.mjs", "assets/worker-Ab.mjs"}, true},
		{[]string{"assets/CON-X.js", "assets/com10.worker-X.js", "assets/null.min-X.mjs"}, true},
	} {
		m := basicBuild()
		e := m["index.html"]
		e.Assets = tc.names
		m["index.html"] = e
		if _, err := inventory(m); (err == nil) != tc.ok {
			t.Errorf("assets %q: %v", tc.names, err)
		}
	}
}

func TestPageReferencesEntryAssets(t *testing.T) {
	m := basicBuild()
	e := m["index.html"]
	e.Assets = []string{"assets/other-B.js", "assets/extra-C.css"}
	m["index.html"] = e
	files, err := inventory(m)
	must(t, err)
	const (
		title  = `<title>KiteHop</title>`
		script = `<script src="/assets/index-A1.js"></script>`
		style  = `<link rel="stylesheet" href="/assets/index-A2.css">`
	)
	for _, invalid := range []string{
		script,
		script + `<link rel="stylesheet" href="/assets/extra-C.css">`,
		script + `<link rel="preload" href="/assets/index-A2.css">`,
		script + `<link rel="stylesheet" href="/assets/extra-C.css" HREF="/assets/index-A2.css">`,
		style + `<script src="/assets/other-B.js" SRC="/assets/index-A1.js"></script>`,
	} {
		if err := checkPage([]byte(title+invalid), e, files); err == nil {
			t.Errorf("accepted malformed entry %q", invalid)
		}
	}
	must(t, checkPage([]byte(title+script+style), e, files))
	// A later duplicate doesn't replace the first browser-visible URL.
	must(t, checkPage([]byte(title+style+`<script src="/assets/index-A1.js" src="/assets/other-B.js"></script>`), e, files))
}

func TestWebDirectoryHandlesSurviveReplacement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows may prohibit renaming an open directory")
	}
	o := fixture(t, target{"windows", "amd64"})
	root, err := webDir(nil, o.assets)
	must(t, err)
	defer root.Close()
	assets, err := webDir(root, "assets")
	must(t, err)
	defer assets.Close()
	// Both old paths now resolve to different directories. Enumeration and
	// copying should still use the same original, pinned asset directory.
	must(t, os.Rename(o.assets, o.assets+"-old"))
	must(t, write(filepath.Join(o.assets, "assets", "foreign-A.js"), "foreign"))
	old := filepath.Join(o.assets+"-old", "assets")
	must(t, os.Rename(old, old+"-old"))
	must(t, write(filepath.Join(old, "foreign-B.js"), "foreign"))
	entries, err := fs.ReadDir(assets.FS(), ".")
	must(t, err)
	if len(entries) != 4 || entries[0].Name() != "index-A1.js" {
		t.Fatalf("enumerated replacement: %v", entries)
	}
	data, err := readWeb(assets, "index-A1.js")
	must(t, err)
	if string(data) != "index-A1.js" {
		t.Fatal("copied a replacement")
	}
}
