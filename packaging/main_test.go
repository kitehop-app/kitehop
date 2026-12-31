package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

func TestProductionInputs(t *testing.T) {
	const project = "github.com/kitehop-app/kitehop/"
	for _, row := range []struct {
		platform, tags, cgo string
	}{
		{"darwin", "production", "1"},
		{"linux", "production,purego", "0"},
		{"windows", "production", "0"},
	} {
		for _, name := range []string{"kitehop", "kitehop-desktop"} {
			path, tags, cgo := project+"desktop", row.tags, row.cgo
			if name == "kitehop" {
				path, tags, cgo = project+"cmd/kitehop", "", "0"
			}
			info := &debug.BuildInfo{Path: path, Settings: []debug.BuildSetting{
				{Key: "GOOS", Value: row.platform}, {Key: "GOARCH", Value: "amd64"},
				{Key: "-trimpath", Value: "true"}, {Key: "-tags", Value: tags}, {Key: "CGO_ENABLED", Value: cgo},
			}}
			if got, err := production(name, info); err != nil || got != (target{row.platform, "amd64"}) {
				t.Fatalf("%s/%s: %v, %v", row.platform, name, got, err)
			}
			badTags := "kitehop_testkeys"
			if name == "kitehop-desktop" {
				badTags = ""
			}
			for key, bad := range map[string]string{"-tags": badTags, "-race": "true", "-cover": "true", "-trimpath": "false", "GOARCH": "386", "CGO_ENABLED": "invalid"} {
				info.Settings = append(info.Settings, debug.BuildSetting{Key: key, Value: bad})
				if _, err := production(name, info); err == nil {
					t.Errorf("accepted %s %s=%q", name, key, bad)
				}
				info.Settings = info.Settings[:len(info.Settings)-1]
			}
			if row.platform == "linux" && name == "kitehop-desktop" {
				info.Settings[3].Value = "purego,production"
				if _, err := production(name, info); err != nil {
					t.Fatal(err)
				}
				info.Settings[3].Value = tags
			}
			info.Path += "-web"
			if _, err := production(name, info); err == nil {
				t.Fatal("accepted the wrong binary")
			}
		}
	}
	for _, bad := range []string{"0.2", "01.0.0", "../0.1.0", "1.2.3\n[Run]", "1.2.3; bad", "1.2.99999"} {
		if versionPattern.MatchString(bad) {
			t.Fatalf("accepted invalid product version %q", bad)
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	return data
}

func basicBuild() map[string]chunk {
	return map[string]chunk{"index.html": {File: "assets/index-A1.js", IsEntry: true, CSS: []string{"assets/index-A2.css"}}}
}

func writeManifest(t *testing.T, o options, m map[string]chunk) {
	t.Helper()
	b, err := json.Marshal(m)
	must(t, err)
	must(t, write(filepath.Join(o.assets, ".vite", "manifest.json"), string(b)))
}

func fixture(t *testing.T, target target) options {
	t.Helper()
	root := t.TempDir()
	t.Chdir(root)
	o := options{bin: "built programs", assets: "web/dist", license: "LICENSE", version: "0.4.2"}
	for _, name := range []string{"kitehop", "kitehop-desktop", "kitehop-web"} {
		must(t, write(filepath.Join(o.bin, name+target.suffix()), name))
	}
	must(t, write("LICENSE", "License text"))
	must(t, write("web/dist/index.html", `<title>KiteHop</title><script src="/assets/index-A1.js"></script><link rel="stylesheet" href="/assets/index-A2.css">`))
	writeManifest(t, o, basicBuild())
	for _, file := range []string{"index-A1.js", "index-A2.css", "index-A1.js.map", "notes.md"} {
		must(t, write(filepath.Join(o.assets, "assets", file), file))
	}
	return o
}

func TestInstallerLayout(t *testing.T) {
	for _, target := range []target{{"darwin", "arm64"}, {"windows", "amd64"}, {"linux", "amd64"}} {
		t.Run(target.os, func(t *testing.T) {
			if runtime.GOOS == "windows" && target.os != "windows" {
				t.Skip("Unix layouts require symlink privileges")
			}
			o := fixture(t, target)
			work := t.TempDir()
			must(t, target.layout(work, o))
			root := filepath.Join(work, "payload")
			bin, dist := root, root
			switch target.os {
			case "darwin":
				contents := filepath.Join(root, "KiteHop.app", "Contents")
				bin, dist = filepath.Join(contents, "MacOS"), filepath.Join(contents, "Resources")
				if info := string(read(t, filepath.Join(contents, "Info.plist"))); !strings.Contains(info, "<string>kitehop-desktop</string>") || !strings.Contains(info, o.version) || !strings.Contains(info, "NSLocalNetworkUsageDescription") {
					t.Fatal("missing app metadata")
				}
				link, err := os.Readlink(filepath.Join(root, "Applications"))
				if err != nil || link != "/Applications" {
					t.Fatal(link, err)
				}
				icns := read(t, filepath.Join(dist, "KiteHop.icns"))
				if string(icns[:4]) != "icns" || int(binary.BigEndian.Uint32(icns[4:])) != len(icns) {
					t.Fatal("invalid icon container")
				}
			case "windows":
				setup := string(read(t, filepath.Join(work, "installer.iss")))
				for _, token := range []string{"PrivilegesRequired=lowest", `{localappdata}\Programs\KiteHop`, `{userprograms}\KiteHop`, "ArchitecturesAllowed=x64compatible", "ArchitecturesInstallIn64BitMode=x64compatible", "AppMutex=wails-app-app.kitehop.desktop-sim", "function InitializeUninstall", "function PrepareToInstall", "AppVersion=0.4.2", "OutputBaseFilename=" + target.name(o.version)} {
					if !strings.Contains(setup, token) {
						t.Fatalf("missing setup value %q", token)
					}
				}
				if strings.Contains(setup, "filesandordirs") || strings.Contains(setup, "CloseApplications=force") || strings.Contains(setup, "[UninstallDelete]") {
					t.Fatal("unexpected destructive installer operation")
				}
				if strings.Contains(setup, "[InstallDelete]") || strings.Contains(setup, "index-*") {
					t.Fatal("must not clean up web files by wildcard")
				}
				for _, token := range []string{"kitehop-assets.txt", "ssPostInstall", "GetSHA256OfFile(Path)", "not IsCurrent(Name, Installed)", "not SafeTree"} {
					if !strings.Contains(setup, token) {
						t.Fatalf("missing upgrade guard %q", token)
					}
				}
				notices := string(read(t, filepath.Join(root, "THIRD-PARTY-NOTICES.txt")))
				if !strings.Contains(notices, "github.com/wailsapp/go-webview2") || !strings.Contains(notices, "webviewloader") ||
					!strings.Contains(setup, `Source: "payload\THIRD-PARTY-NOTICES.txt"`) {
					t.Fatal("missing web preview notices")
				}
				_, sources, ok := strings.Cut(setup, "[Files]")
				sources, _, end := strings.Cut(sources, "[Icons]")
				if !ok || !end || strings.Count(sources, `Source: "payload\kitehop-assets.txt"`) != 1 ||
					!strings.Contains(sources, `Source: "payload\web\dist\*"`) ||
					!strings.HasSuffix(strings.TrimSpace(sources), `Source: "payload\kitehop-assets.txt"; DestDir: "{app}"; Flags: ignoreversion`) {
					t.Fatal("upgrade receipt must be the last file installed")
				}
				receipt := string(read(t, filepath.Join(root, "kitehop-assets.txt")))
				if !strings.Contains(setup, fmt.Sprintf("%x", sha256.Sum256([]byte(receipt)))) || strings.Contains(setup, "@RECEIPT@") {
					t.Fatal("inconsistent installer receipt")
				}
				var expected []string
				for _, name := range []string{"index-A1.js", "index-A2.css"} {
					expected = append(expected, fmt.Sprintf("%x %s", sha256.Sum256([]byte(name)), name))
				}
				if receipt != expected[0]+"\r\n"+expected[1]+"\r\n" && receipt != expected[1]+"\r\n"+expected[0]+"\r\n" {
					t.Fatalf("bad upgrade receipt %q", receipt)
				}
				ico := read(t, filepath.Join(root, "KiteHop.ico"))
				checkWindowsIcon(t, ico)
			case "linux":
				bin = filepath.Join(root, "usr", "lib", "kitehop")
				dist = bin
				link, err := os.Readlink(filepath.Join(root, "usr", "bin", "kitehop"))
				if err != nil || link != "../lib/kitehop/kitehop" {
					t.Fatal("broken CLI link", link, err)
				}
				_, err = png.DecodeConfig(bytes.NewReader(read(t, filepath.Join(root, "usr", "share", "icons", "hicolor", "256x256", "apps", "app.kitehop.png"))))
				must(t, err)
				if control := string(read(t, filepath.Join(root, "DEBIAN", "control"))); !strings.Contains(control, "Architecture: amd64") || !strings.Contains(control, "libwebkitgtk-6.0-4") {
					t.Fatal("incorrect package metadata")
				}
				if entry := string(read(t, filepath.Join(root, "usr", "share", "applications", "app.kitehop.desktop"))); !strings.Contains(entry, "Exec=/usr/lib/kitehop/kitehop-desktop") {
					t.Fatal("invalid desktop command")
				}
			}
			license := filepath.Join(dist, "LICENSE")
			if target.os == "linux" {
				license = filepath.Join(root, "usr", "share", "doc", "kitehop", "copyright")
			}
			if string(read(t, license)) != "License text" {
				t.Fatal("missing product license")
			}
			for _, name := range []string{"kitehop", "kitehop-desktop"} {
				path := filepath.Join(bin, name+target.suffix())
				if string(read(t, path)) != name {
					t.Fatalf("wrong content in %s", path)
				}
				if target.os != "windows" {
					st, err := os.Stat(path)
					must(t, err)
					if st.Mode().Perm() != 0o755 {
						t.Fatalf("unexpected executable permissions %v", st.Mode())
					}
				}
			}
			if _, err := os.Stat(filepath.Join(bin, "kitehop-web"+target.suffix())); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("unexpected extra executable")
			}
			files, err := os.ReadDir(filepath.Join(dist, "web", "dist", "assets"))
			if err != nil || len(files) != 2 || files[0].Name() != "index-A1.js" || files[1].Name() != "index-A2.css" {
				t.Fatal("unexpected web assets", files, err)
			}
		})
	}
}

func TestRejectBadAssets(t *testing.T) {
	o := fixture(t, target{"windows", "amd64"})
	entry := filepath.Join(o.assets, "assets", "index-A1.js")
	must(t, os.Remove(entry))
	if err := copyWeb(o.assets, t.TempDir()); err == nil {
		t.Fatal("accepted an incomplete build")
	}
	if runtime.GOOS != "windows" {
		must(t, os.Symlink(filepath.Join("..", "..", "..", "LICENSE"), entry))
		if err := copyWeb(o.assets, t.TempDir()); err == nil {
			t.Fatal("followed a linked asset")
		}
	}
	must(t, write(filepath.Join(o.assets, "index.html"), `<title>KiteHop</title><script src="/src/main.tsx"></script>`))
	if err := copyWeb(o.assets, t.TempDir()); err == nil {
		t.Fatal("accepted a development page")
	}
}

func TestCompilerSearch(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	for _, key := range []string{"ProgramFiles(x86)", "ProgramFiles", "LOCALAPPDATA"} {
		t.Setenv(key, "")
	}
	must(t, write("ISCC.exe", "ignore"))
	must(t, write(filepath.Join("relative", "ISCC.exe"), "ignore"))
	t.Setenv("PATH", strings.Join([]string{".", "", cwd, "relative"}, string(os.PathListSeparator)))
	if path, err := innoCompiler(); err == nil {
		t.Fatalf("accepted a compiler in the current directory: %q", path)
	}
	tools := t.TempDir()
	t.Setenv("PATH", tools)
	check := func(dir string) {
		t.Helper()
		want := filepath.Join(dir, "ISCC.exe")
		must(t, write(want, "fixture"))
		if got, err := innoCompiler(); err != nil || got != want {
			t.Fatalf("want %s, got %s: %v", want, got, err)
		}
	}
	check(tools)
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	check(filepath.Join(local, "Programs", "Inno Setup 6"))
	all := t.TempDir()
	t.Setenv("ProgramFiles(x86)", all)
	check(filepath.Join(all, "Inno Setup 6"))
}

func TestRejectUnbundledDependencies(t *testing.T) {
	for _, tc := range []struct{ file, extra, dependency string }{
		{"index.html", `<link rel="modulepreload" href="/assets/chunk-X.js">`, ""},
		{"index.html", `<img src='/logo.svg'>`, ""},
		{"assets/index-A1.js", `import("./chunk-X.js")`, "dynamic"},
		{"assets/index-A1.js", `import{a}from"./chunk.js"`, "static"},
		{"assets/index-A2.css", `@font-face{src:url(/assets/font-A.woff2)}`, "font"},
	} {
		o := fixture(t, target{"windows", "amd64"})
		// The dependency edges come from Vite, even when the emitted code is minified.
		manifest := basicBuild()
		entry := manifest["index.html"]
		switch tc.dependency {
		case "dynamic":
			entry.DynamicImports = []string{"src/lazy.ts"}
			manifest["src/lazy.ts"] = chunk{File: "assets/chunk-X.js"}
		case "static":
			entry.Imports = []string{"_chunk.js"}
		case "font":
			entry.Assets = []string{"assets/font-A.woff2"}
		}
		manifest["index.html"] = entry
		writeManifest(t, o, manifest)
		path := filepath.Join(o.assets, tc.file)
		must(t, write(path, string(read(t, path))+";\n"+tc.extra))
		if err := copyWeb(o.assets, t.TempDir()); err == nil {
			t.Errorf("silently dropped %q", tc.extra)
		}
	}
}

func TestInspectAndAssemble(t *testing.T) {
	// Cross-compile two inert executables. Use the real Go and PE readers on
	// every host without building Wails or executing either fixture.
	win := target{"windows", "amd64"}
	o := fixture(t, win)
	o.out, o.stageOnly = t.TempDir(), true
	t.Setenv("GOOS", win.os)
	t.Setenv("GOARCH", win.arch)
	t.Setenv("CGO_ENABLED", "0")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	must(t, write("go.mod", "module github.com/kitehop-app/kitehop\n\ngo 1.25\n"))
	build := func(pkg, exe string, flags ...string) {
		t.Helper()
		must(t, write(filepath.Join(pkg, "main.go"), "package main\nfunc main() {}\n"))
		args := append([]string{"build", "-trimpath", "-buildvcs=false", "-o", exe}, flags...)
		cmd := exec.CommandContext(t.Context(), "go", append(args, "./"+pkg)...)
		if log, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("building fixture: %v\n%s", err, log)
		}
	}
	cli := filepath.Join(o.bin, "kitehop.exe")
	desktop := filepath.Join(o.bin, "kitehop-desktop.exe")
	must(t, os.Remove(cli))
	must(t, os.Remove(desktop))
	build("cmd/kitehop", cli)
	build("desktop", desktop, "-tags=production", "-ldflags=-H=windowsgui")
	if got, err := inspect(o.bin); err != nil || got != win {
		t.Fatal(got, err)
	}
	out, err := assemble(o)
	must(t, err)
	if !bytes.Equal(read(t, filepath.Join(out, "payload", "kitehop.exe")), read(t, cli)) {
		t.Fatal("published unexpected program")
	}
	if _, err := assemble(o); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatal("allowed overwrite", err)
	}
	o.out = t.TempDir()
	o.assets = "missing"
	if _, err := assemble(o); err == nil {
		t.Fatal("accepted missing assets")
	}
	if entries, err := os.ReadDir(o.out); err != nil || len(entries) != 0 {
		t.Fatalf("left incomplete staging contents: %v, %v", entries, err)
	}
	mixed := filepath.Join(o.bin, "kitehop")
	must(t, write(mixed, "other build"))
	if _, err := inspect(o.bin); err == nil {
		t.Fatal("mixed binary directories accepted")
	}
	must(t, os.Remove(mixed))
	t.Setenv("GOARCH", "arm64")
	build("desktop", desktop, "-tags=production", "-ldflags=-H=windowsgui")
	t.Setenv("GOARCH", win.arch)
	if _, err := inspect(o.bin); err == nil || !strings.Contains(err.Error(), "architecture") {
		t.Fatal("mixed architectures accepted", err)
	}
	build("desktop", desktop, "-tags=production")
	if _, err := inspect(o.bin); err == nil || !strings.Contains(err.Error(), "windowsgui") {
		t.Fatal("console desktop accepted", err)
	}
	build("cmd/kitehop", cli, "-tags=kitehop_testkeys")
	if _, err := inspect(o.bin); err == nil || !strings.Contains(err.Error(), "production kitehop ") {
		t.Fatal("test credential binary accepted", err)
	}
}

func TestSelfContainedBundleAndExtraOutputs(t *testing.T) {
	o := fixture(t, target{"windows", "amd64"})
	must(t, write(filepath.Join(o.assets, "assets", "index-A1.js"), `new URL(location.href);obj.import("Import (JSON)");const label="import"`))
	must(t, write(filepath.Join(o.assets, "assets", "index-A2.css"), `.logo{fill:url(#kite); background:url("data:image/png;base64,AAA=")}`))
	must(t, copyWeb(o.assets, t.TempDir()))
	for _, extra := range []string{"logo.svg", "assets/logo-123.svg", "assets/chunk-extra.js", "assets/index-stale.js"} {
		path := filepath.Join(o.assets, extra)
		must(t, write(path, "new output"))
		if err := copyWeb(o.assets, t.TempDir()); err == nil {
			t.Fatalf("silently omitted %s", extra)
		}
		must(t, os.Remove(path))
	}
}
