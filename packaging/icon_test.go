package main

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/kitehop-app/kitehop/packaging/icons"
)

func checkFrame(t *testing.T, frame []byte, size int) image.Image {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(frame))
	must(t, err)
	if img.Bounds().Dx() != size || img.Bounds().Dy() != size {
		t.Fatalf("unexpected %dpx icon dimensions: %v", size, img.Bounds())
	}
	_, _, _, outside := img.At(0, 0).RGBA()
	// Check the blue tile and white leading kite at both artwork sizes.
	r, g, b, a := img.At(size/3, size/8).RGBA()
	if outside != 0 || r != 0x2f2f || g != 0x6666 || b != 0xeeee || a != 0xffff {
		t.Fatalf("missing transparent corners or blue background at %dpx", size)
	}
	r, g, b, a = img.At(2*size/3, size/3).RGBA()
	if r != 0xffff || g != 0xffff || b != 0xffff || a != 0xffff {
		t.Fatalf("missing white kite at %dpx", size)
	}
	// The trailing kite is lighter than the tile, darker than the leading
	// kite, and remains blue even in the antialiased 16px layer.
	r, g, b, a = img.At(5*size/16, 5*size/8).RGBA()
	if !(0x2f2f < r && r < g && g < b && b >= 0xeeee && a == 0xffff) {
		t.Fatalf("missing trailing kite at %dpx", size)
	}
	return img
}

func checkWindowsIcon(t *testing.T, ico []byte) {
	t.Helper()
	sizes := []int{16, 24, 32, 48, 64, 128, 256}
	order := binary.LittleEndian
	offset := 6 + 16*len(sizes)
	if len(ico) < offset || !bytes.Equal(ico[:4], []byte{0, 0, 1, 0}) || int(order.Uint16(ico[4:])) != len(sizes) {
		t.Fatal("invalid icon directory")
	}
	for i, size := range sizes {
		entry := ico[6+i*16:]
		end := offset + int(order.Uint32(entry[8:]))
		if int(order.Uint32(entry[12:])) != offset || end > len(ico) || end <= offset ||
			entry[0] != byte(size) || entry[1] != byte(size) || order.Uint16(entry[6:]) != 32 {
			t.Fatalf("invalid %dpx icon entry", size)
		}
		checkFrame(t, ico[offset:end], size)
		offset = end
	}
	if offset != len(ico) {
		t.Fatal("invalid icon offsets")
	}
}

func checkDockFrame(t *testing.T, tag string, frame []byte, size int) {
	t.Helper()
	img := checkFrame(t, frame, size)
	// The 824px face is centered on a 1024px canvas. Allow one
	// partially covered pixel at either edge when scaling down.
	margin := size * 100 / 1024
	solid := (size*100 + 1023) / 1024
	for i := range size {
		for _, c := range []color.Color{img.At(i, size/2), img.At(size/2, i)} {
			_, _, _, a := c.RGBA()
			distance := min(i, size-1-i)
			if (distance < margin && a != 0) || (distance >= solid && a != 0xffff) {
				t.Fatalf("%s: unexpected Dock margin at pixel %d (alpha %d)", tag, i, a)
			}
		}
	}
}

// Test the OS decoder too. A PNG payload that decodes in Go can still
// display as corrupt artwork if the ICNS type is wrong.
func TestMacIconSet(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("iconutil is a macOS tool")
	}
	out := filepath.Join(t.TempDir(), "KiteHop.iconset")
	if log, err := exec.Command("/usr/bin/iconutil", "-c", "iconset", "icons/dock.icns", "-o", out).CombinedOutput(); err != nil {
		t.Fatalf("iconutil: %v: %s", err, log)
	}
	for _, size := range []int{16, 32, 128, 256, 512} {
		base := fmt.Sprintf("icon_%dx%d", size, size)
		for suffix, pixels := range map[string]int{".png": size, "@2x.png": size * 2} {
			name := base + suffix
			checkDockFrame(t, name, read(t, filepath.Join(out, name)), pixels)
		}
	}
}

func TestDockAndTrayIcons(t *testing.T) {
	data := dockIcon
	if len(data) < 8 || string(data[:4]) != "icns" || int(binary.BigEndian.Uint32(data[4:])) != len(data) {
		t.Fatal("invalid icon header")
	}
	expected := map[string]int{
		"ic04": 16, "ic05": 32, "ic07": 128, "ic08": 256, "ic09": 512,
		"ic11": 32, "ic12": 64, "ic13": 256, "ic14": 512, "ic10": 1024,
	}
	for rest := data[8:]; len(rest) > 0; {
		if len(rest) < 8 {
			t.Fatal("short icon chunk")
		}
		tag, end := string(rest[:4]), int(binary.BigEndian.Uint32(rest[4:]))
		if end <= 8 || end > len(rest) || (tag != "info" && expected[tag] == 0) {
			t.Fatal("invalid icon chunk", tag)
		}
		switch tag {
		case "info":
			// Optional asset metadata.
		case "ic04", "ic05":
			if !bytes.HasPrefix(rest[8:end], []byte("ARGB")) {
				t.Fatalf("invalid native icon layer %s", tag)
			}
		default:
			checkDockFrame(t, tag, rest[8:end], expected[tag])
		}
		delete(expected, tag)
		rest = rest[end:]
	}
	if len(expected) > 0 {
		t.Fatal("missing icon sizes", expected)
	}
	checkFrame(t, icons.App, 256)
	checkFrame(t, icons.Tray, 32)
	template, err := png.Decode(bytes.NewReader(icons.Template))
	must(t, err)
	_, _, _, outside := template.At(0, 0).RGBA()
	_, _, _, inside := template.At(22, 22).RGBA()
	if outside != 0 || inside == 0 {
		t.Fatal("status bar icon must have a visible shape on transparent background")
	}
}

func TestMissingResourceCompiler(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := filepath.Join(t.TempDir(), "icon")
	if _, err := windowsIconResource(dir, "amd64"); err == nil {
		t.Fatal("missing compiler did not fail")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("partial output prevents retry", err)
	}
}

func TestWindowsIconResource(t *testing.T) {
	dir := t.TempDir()
	if _, err := windowsIconResource(dir, "amd64"); !os.IsExist(err) {
		t.Fatal("must not overwrite a build directory", err)
	}
	for _, tool := range []string{"llvm-rc", "llvm-cvtres"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("LLVM is required to compile Windows resources")
		}
	}
	for arch, machine := range map[string]uint16{"amd64": pe.IMAGE_FILE_MACHINE_AMD64, "arm64": pe.IMAGE_FILE_MACHINE_ARM64} {
		path, err := windowsIconResource(filepath.Join(dir, arch), arch)
		must(t, err)
		compiled := read(t, path)
		if len(compiled) < 2 || binary.LittleEndian.Uint16(compiled) != machine {
			t.Fatal("unexpected resource architecture", arch)
		}
		for _, size := range []int{16, 24, 32, 48, 64, 128, 256} {
			layer, err := iconPNG(size)
			must(t, err)
			if !bytes.Contains(compiled, layer) {
				t.Fatalf("missing %dpx icon in %s resources", size, arch)
			}
		}
	}
}
