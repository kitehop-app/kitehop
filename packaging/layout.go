package main

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

//go:embed installer.iss
var windowsInstaller string

//go:embed windows-notice.txt
var windowsNotice string

const macInfo = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleName</key><string>KiteHop</string>
<key>CFBundleDisplayName</key><string>KiteHop</string>
<key>CFBundleExecutable</key><string>kitehop-desktop</string>
<key>CFBundleIdentifier</key><string>app.kitehop.desktop</string>
<key>CFBundleIconFile</key><string>KiteHop.icns</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>%[1]s</string>
<key>CFBundleVersion</key><string>%[1]s</string>
<key>NSHighResolutionCapable</key><true/>
<key>NSCameraUsageDescription</key><string>Scan a pairing code on your other device.</string>
<key>NSLocalNetworkUsageDescription</key><string>KiteHop connects to your other devices on this network.</string>
<key>NSBonjourServices</key><array><string>_kitehop._tcp</string></array>
<key>NSAppTransportSecurity</key><dict><key>NSAllowsLocalNetworking</key><true/></dict>
</dict></plist>
`

const debControl = `Package: kitehop
Version: %s
Architecture: %s
Section: net
Priority: optional
Maintainer: KiteHop <kitehop-app@users.noreply.github.com>
Depends: libc6, libgtk-4-1, libwebkitgtk-6.0-4, libx11-6
Recommends: dbus-user-session, gnome-keyring
Description: Share with your devices over the local network
 KiteHop synchronizes your history directly between your computers.
`

const desktopEntry = `[Desktop Entry]
Type=Application
Name=KiteHop
Comment=Share with your devices over the local network
Comment[zh_CN]=通过局域网在自己的设备之间共享内容
Exec=/usr/lib/kitehop/kitehop-desktop
Icon=app.kitehop
Terminal=false
Categories=Network;FileTransfer;
`

func write(path, data string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(data), 0o644)
}

func (t target) binaryDir(root string) string {
	switch t.os {
	case "darwin":
		return filepath.Join(root, "KiteHop.app", "Contents", "MacOS")
	case "linux":
		return filepath.Join(root, "usr", "lib", "kitehop")
	default:
		return root
	}
}

func (t target) layout(work string, o options) error {
	root := filepath.Join(work, "payload")
	bin := t.binaryDir(root)
	resources, license := bin, filepath.Join(root, "LICENSE")
	switch t.os {
	case "darwin":
		contents := filepath.Join(root, "KiteHop.app", "Contents")
		resources = filepath.Join(contents, "Resources")
		license = filepath.Join(resources, "LICENSE")
		if err := write(filepath.Join(contents, "Info.plist"), fmt.Sprintf(macInfo, o.version)); err != nil {
			return err
		}
		if err := os.Symlink("/Applications", filepath.Join(root, "Applications")); err != nil {
			return err
		}
	case "linux":
		license = filepath.Join(root, "usr", "share", "doc", "kitehop", "copyright")
		if err := write(filepath.Join(root, "DEBIAN", "control"), fmt.Sprintf(debControl, o.version, t.arch)); err != nil {
			return err
		}
		if err := write(filepath.Join(root, "usr", "share", "applications", "app.kitehop.desktop"), desktopEntry); err != nil {
			return err
		}
		link := filepath.Join(root, "usr", "bin", "kitehop")
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			return err
		}
		if err := os.Symlink("../lib/kitehop/kitehop", link); err != nil {
			return err
		}
	}
	for _, name := range []string{"kitehop", "kitehop-desktop"} {
		file := name + t.suffix()
		if err := copyFile(filepath.Join(o.bin, file), filepath.Join(bin, file), 0o755); err != nil {
			return err
		}
	}
	if err := copyFile(o.license, license, 0o644); err != nil {
		return err
	}
	if err := copyWeb(o.assets, filepath.Join(resources, "web", "dist")); err != nil {
		return err
	}
	if err := t.installIcon(root, resources); err != nil {
		return err
	}
	// Installer permissions must not depend on the builder's umask.
	if t.os == "windows" {
		if err := write(filepath.Join(root, "THIRD-PARTY-NOTICES.txt"), windowsNotice); err != nil {
			return err
		}
		receipt, err := assetReceipt(root)
		if err != nil {
			return err
		}
		if err := write(filepath.Join(root, "kitehop-assets.txt"), receipt); err != nil {
			return err
		}
		arch := map[string]string{"amd64": "x64compatible", "arm64": "arm64"}[t.arch]
		script := strings.NewReplacer("@VERSION@", o.version, "@NAME@", t.name(o.version), "@ARCH@", arch, "@RECEIPT@", fmt.Sprintf("%x", sha256.Sum256([]byte(receipt)))).Replace(windowsInstaller)
		return write(filepath.Join(work, "installer.iss"), script)
	}
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&os.ModeSymlink != 0 {
			return err
		}
		if d.IsDir() || filepath.Dir(path) == bin && (d.Name() == "kitehop" || d.Name() == "kitehop-desktop") {
			return os.Chmod(path, 0o755)
		}
		return os.Chmod(path, 0o644)
	})
}
