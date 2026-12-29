package main

import (
	"embed"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kitehop-app/kitehop/packaging/icons"
)

//go:embed icons/app-*.png
var artwork embed.FS

func iconPNG(size int) ([]byte, error) {
	return artwork.ReadFile(fmt.Sprintf("icons/app-%d.png", size))
}

func macIcon() ([]byte, error) {
	// PNG representations at standard and Retina resolutions.
	layers := []struct {
		tag  string
		size int
	}{
		{"icp4", 16}, {"icp5", 32}, {"ic07", 128}, {"ic08", 256}, {"ic09", 512},
		{"ic11", 32}, {"ic12", 64}, {"ic13", 256}, {"ic14", 512}, {"ic10", 1024},
	}
	data := []byte("icns\x00\x00\x00\x00")
	for _, layer := range layers {
		png, err := iconPNG(layer.size)
		if err != nil {
			return nil, err
		}
		data = append(data, layer.tag...)
		data = binary.BigEndian.AppendUint32(data, uint32(8+len(png)))
		data = append(data, png...)
	}
	binary.BigEndian.PutUint32(data[4:], uint32(len(data)))
	return data, nil
}

func windowsIcon() ([]byte, error) {
	sizes := [...]int{16, 24, 32, 48, 64, 128, 256}
	// Each 16-byte ICONDIRENTRY points to one PNG after the directory.
	data := make([]byte, 6+16*len(sizes))
	binary.LittleEndian.PutUint16(data[2:], 1)
	binary.LittleEndian.PutUint16(data[4:], uint16(len(sizes)))
	for i, size := range sizes {
		png, err := iconPNG(size)
		if err != nil {
			return nil, err
		}
		entry := data[6+16*i:]
		entry[0], entry[1] = byte(size), byte(size) // 256 is encoded as zero.
		binary.LittleEndian.PutUint16(entry[4:], 1)
		binary.LittleEndian.PutUint16(entry[6:], 32)
		binary.LittleEndian.PutUint32(entry[8:], uint32(len(png)))
		binary.LittleEndian.PutUint32(entry[12:], uint32(len(data)))
		data = append(data, png...)
	}
	return data, nil
}

func (t target) installIcon(root, resources string) error {
	switch t.os {
	case "darwin":
		icon, err := macIcon()
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(resources, "KiteHop.icns"), icon, 0o644)
	case "windows":
		icon, err := windowsIcon()
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(resources, "KiteHop.ico"), icon, 0o644)
	default:
		dir := filepath.Join(root, "usr", "share", "icons", "hicolor", "256x256", "apps")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "app.kitehop.png"), icons.App, 0o644)
	}
}
