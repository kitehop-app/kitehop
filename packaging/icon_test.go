package main

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/kitehop-app/kitehop/packaging/icons"
)

func checkFrame(t *testing.T, frame []byte, size int) {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(frame))
	must(t, err)
	if img.Bounds().Dx() != size || img.Bounds().Dy() != size {
		t.Fatalf("unexpected %dpx icon dimensions: %v", size, img.Bounds())
	}
	_, _, _, outside := img.At(0, 0).RGBA()
	// At 16px the ear already reaches the upper center. Sample left of it.
	r, g, b, a := img.At(size/3, size/8).RGBA()
	if outside != 0 || r != 0xffff || g != 0xbebe || b != 0x4d4d || a != 0xffff {
		t.Fatalf("missing transparent corners or amber background at %dpx", size)
	}
	r, g, b, a = img.At(size/2, size/2).RGBA()
	if r != 0x2727 || g != 0x2121 || b != 0x2222 || a != 0xffff {
		t.Fatalf("missing dark rabbit at %dpx", size)
	}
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

func TestDockAndTrayIcons(t *testing.T) {
	data, err := macIcon()
	must(t, err)
	if len(data) < 8 || string(data[:4]) != "icns" || int(binary.BigEndian.Uint32(data[4:])) != len(data) {
		t.Fatal("invalid icon header")
	}
	expected := map[string]int{
		"icp4": 16, "icp5": 32, "ic07": 128, "ic08": 256, "ic09": 512,
		"ic11": 32, "ic12": 64, "ic13": 256, "ic14": 512, "ic10": 1024,
	}
	for rest := data[8:]; len(rest) > 0; {
		if len(rest) < 8 {
			t.Fatal("short icon chunk")
		}
		tag, end := string(rest[:4]), int(binary.BigEndian.Uint32(rest[4:]))
		if end <= 8 || end > len(rest) || expected[tag] == 0 {
			t.Fatal("invalid icon chunk", tag)
		}
		checkFrame(t, rest[8:end], expected[tag])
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
