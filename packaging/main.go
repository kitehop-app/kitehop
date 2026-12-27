// Command packaging assembles one local desktop installer from a matching
// CLI and production desktop build. Run it from the project root.
package main

import (
	"debug/buildinfo"
	"debug/pe"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
)

type options struct {
	bin, assets, license, version, out string
	stageOnly                          bool
}

func main() {
	var opts options
	flag.StringVar(&opts.bin, "bin", "", "directory with the production kitehop and kitehop-desktop binaries")
	flag.StringVar(&opts.assets, "assets", "web/dist", "Vite production output")
	flag.StringVar(&opts.license, "license", "LICENSE", "product license file")
	flag.StringVar(&opts.version, "version", "", "three-part product version, e.g. 0.1.0")
	flag.StringVar(&opts.out, "out", "", "directory for the new installer")
	flag.BoolVar(&opts.stageOnly, "stage-only", false, "write the isolated installer layout without running native tools")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	path, err := assemble(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "packaging:", err)
		os.Exit(1)
	}
	fmt.Println(path)
}

var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})$`)

type target struct{ os, arch string }

func (t target) suffix() string {
	if t.os == "windows" {
		return ".exe"
	}
	return ""
}

func (t target) name(version string) string {
	return "KiteHop-" + version + "-" + t.os + "-" + t.arch
}

func assemble(o options) (string, error) {
	if o.bin == "" || o.out == "" || o.assets == "" || o.license == "" || !versionPattern.MatchString(o.version) {
		return "", errors.New("provide nonempty paths and a numeric -version X.Y.Z")
	}
	t, err := inspect(o.bin)
	if err != nil {
		return "", err
	}
	ext := map[string]string{"darwin": ".dmg", "linux": ".deb", "windows": ".exe"}[t.os]
	if o.stageOnly {
		ext = ".stage"
	}
	name := t.name(o.version) + ext
	out := filepath.Join(o.out, name)
	if _, err := os.Lstat(out); err == nil {
		return "", fmt.Errorf("%s already exists", out)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := os.MkdirAll(o.out, 0o755); err != nil {
		return "", err
	}
	work, err := os.MkdirTemp(o.out, ".kitehop-package-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)
	if err := t.layout(work, o); err != nil {
		return "", err
	}
	// A concurrent rebuild can replace the input between inspection and
	// copying. Validate the actual private copies before invoking any tools.
	staged, err := inspect(t.binaryDir(filepath.Join(work, "payload")))
	if err != nil {
		return "", fmt.Errorf("checking copied programs: %w", err)
	}
	if staged != t {
		return "", errors.New("the build target changed during packaging")
	}
	if o.stageOnly {
		return out, os.Rename(work, out)
	}
	var command *exec.Cmd
	switch t.os {
	case "darwin":
		command = exec.Command("hdiutil", "create", "-quiet", "-volname", "KiteHop", "-srcfolder", "payload", "-fs", "HFS+", "-format", "UDZO", name)
	case "linux":
		command = exec.Command("dpkg-deb", "--root-owner-group", "--build", "payload", name)
	case "windows":
		compiler, err := innoCompiler()
		if err != nil {
			return "", err
		}
		command = exec.Command(compiler, "/Qp", "installer.iss")
	}
	command.Dir = work
	command.Stdout, command.Stderr = os.Stderr, os.Stderr
	if err := command.Run(); err != nil {
		return "", fmt.Errorf("building %s: %w", name, err)
	}
	artifact := filepath.Join(work, name)
	if err := regular(artifact); err != nil {
		return "", err
	}
	// Publish only a finished installer and never replace a previous one.
	if err := os.Link(artifact, out); err != nil {
		return "", fmt.Errorf("publish in a local directory supporting hard links: %w", err)
	}
	return out, nil
}

// Inno Setup may be installed for all users or just the builder. Never
// resolve a compiler from the working directory or a relative PATH entry.
func innoCompiler() (string, error) {
	here, err := os.Stat(".")
	if err != nil {
		return "", err
	}
	dirs := []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Inno Setup 6"),
		filepath.Join(os.Getenv("ProgramFiles"), "Inno Setup 6"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Inno Setup 6"),
	}
	for _, dir := range append(dirs, filepath.SplitList(os.Getenv("PATH"))...) {
		if !filepath.IsAbs(dir) {
			continue
		}
		st, err := os.Stat(dir)
		if err != nil || !st.IsDir() || os.SameFile(here, st) {
			continue
		}
		path := filepath.Join(dir, "ISCC.exe")
		if regular(path) == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("ISCC.exe (Inno Setup 6.3 or later): %w", exec.ErrNotFound)
}

func regular(path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() == 0 {
		return fmt.Errorf("expected a nonempty regular file at %s", path)
	}
	return nil
}

func inspect(dir string) (target, error) {
	var t target
	suffix := ""
	if _, err := os.Lstat(filepath.Join(dir, "kitehop.exe")); err == nil {
		if _, err := os.Lstat(filepath.Join(dir, "kitehop")); !errors.Is(err, os.ErrNotExist) {
			return t, errors.New("use a separate binary directory per platform")
		}
		suffix = ".exe"
	}
	for _, name := range []string{"kitehop", "kitehop-desktop"} {
		path := filepath.Join(dir, name+suffix)
		if err := regular(path); err != nil {
			return t, err
		}
		info, err := buildinfo.ReadFile(path)
		if err != nil {
			return t, err
		}
		platform, err := production(name, info)
		if err != nil {
			return t, err
		}
		if name == "kitehop" {
			t = platform
		}
		if t != platform || t.suffix() != suffix {
			return t, errors.New("binaries must match the same platform and architecture")
		}
		if t.os == "windows" {
			p, err := pe.Open(path)
			if err != nil {
				return t, err
			}
			defer p.Close()
			h, ok := p.OptionalHeader.(*pe.OptionalHeader64)
			if !ok || name == "kitehop" && h.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_CUI {
				return t, errors.New("expected a Windows console CLI")
			}
			if name == "kitehop-desktop" && h.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI {
				return t, errors.New("build the Windows desktop with -ldflags=-H=windowsgui")
			}
		}
	}
	return t, nil
}

func production(name string, info *debug.BuildInfo) (target, error) {
	settings := make(map[string]string)
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	t := target{settings["GOOS"], settings["GOARCH"]}
	if (t.os != "darwin" && t.os != "linux" && t.os != "windows") || (t.arch != "arm64" && t.arch != "amd64") {
		return t, fmt.Errorf("unsupported target %s/%s", t.os, t.arch)
	}
	const module = "github.com/kitehop-app/kitehop/"
	path, tags, cgo := module+"cmd/kitehop", "", "0"
	if name == "kitehop-desktop" {
		path, tags = module+"desktop", "production"
		switch t.os {
		case "darwin":
			cgo = "1"
		case "linux":
			tags = "production,purego"
		}
	}
	gotTags := settings["-tags"]
	if gotTags == "purego,production" {
		gotTags = "production,purego"
	}
	for _, flag := range []string{"-race", "-cover", "-asan", "-msan"} {
		if settings[flag] == "true" {
			return t, fmt.Errorf("unexpected instrumentation %s on %s", flag, name)
		}
	}
	if info.Path != path || settings["-trimpath"] != "true" || gotTags != tags || settings["CGO_ENABLED"] != cgo {
		return t, fmt.Errorf("expected a production %s with -trimpath, CGO_ENABLED=%s and tags %q", name, cgo, tags)
	}
	return t, nil
}

func copyFile(src, dest string, mode os.FileMode) error {
	if err := regular(src); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// This target accepts the two entry bundles emitted by the current Vite
// build. Refuse additional generated files so a changed layout can't ship
// without the matching assets. Source maps and notes aren't runtime files.
var pageRefs = regexp.MustCompile(`(?i)\b(?:href|src|srcset|poster)\s*=`)
var scriptImports = regexp.MustCompile(`(?:^|[^.$\w])import\s*[({"'*]|\bfrom\s*["']\.`)
var styleRefs = regexp.MustCompile(`(?i)@import\b|\burl\s*\(\s*["']?([^\s)"']*)`)
var entryName = regexp.MustCompile(`^index-[a-zA-Z0-9_-]+\.(js|css)$`)

func externalAsset(name string, data []byte) bool {
	if filepath.Ext(name) == ".js" {
		return scriptImports.Match(data)
	}
	for _, match := range styleRefs.FindAllSubmatch(data, -1) {
		ref := strings.ToLower(string(match[1]))
		if !strings.HasPrefix(ref, "data:") && !strings.HasPrefix(ref, "#") {
			return true
		}
	}
	return false
}

func copyWeb(src, dest string) error {
	root, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if len(root) != 2 {
		return errors.New("unexpected files in web build, rebuild in a clean directory")
	}
	index := filepath.Join(src, "index.html")
	if err := regular(index); err != nil {
		return err
	}
	page, err := os.ReadFile(index)
	if err != nil {
		return err
	}
	if !strings.Contains(string(page), "<title>KiteHop</title>") {
		return errors.New("expected the KiteHop production page")
	}
	if len(pageRefs.FindAll(page, 3)) != 2 {
		return errors.New("expected one script and one stylesheet on the production page")
	}
	dir := filepath.Join(src, "assets")
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return errors.New("expected a regular Vite assets directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || (!entryName.MatchString(name) && filepath.Ext(name) != ".map" && filepath.Ext(name) != ".md") {
			return fmt.Errorf("unsupported asset %q", name)
		}
	}
	for _, ref := range []string{`src="/assets/(index-[a-zA-Z0-9_-]+\.js)"`, `href="/assets/(index-[a-zA-Z0-9_-]+\.css)"`} {
		matches := regexp.MustCompile(ref).FindAllSubmatch(page, -1)
		if len(matches) != 1 {
			return errors.New("rebuild the web interface with npm run build --prefix web")
		}
		name := string(matches[0][1])
		copied := filepath.Join(dest, "assets", name)
		if err := copyFile(filepath.Join(dir, name), copied, 0o644); err != nil {
			return err
		}
		data, err := os.ReadFile(copied)
		if err != nil {
			return err
		}
		if externalAsset(name, data) {
			return fmt.Errorf("unsupported additional web dependency in %s", name)
		}
	}
	return os.WriteFile(filepath.Join(dest, "index.html"), page, 0o644)
}
