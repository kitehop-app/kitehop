package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// Compile the installer icon as a Go linker resource. Copy the result into
// desktop for the Windows production build and remove it afterwards.
func windowsIconResource(dir, arch string) (string, error) {
	machine := map[string]string{"amd64": "X64", "arm64": "ARM64"}[arch]
	if machine == "" {
		return "", errors.New("specify -arch amd64 or arm64 for the Windows icon")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	name := "icon_windows_" + arch + ".syso"
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", err
	}
	complete := false
	defer func() {
		if !complete {
			for _, file := range []string{name, "icon.res", "icon.rc", "KiteHop.ico"} {
				_ = os.Remove(filepath.Join(dir, file))
			}
			_ = os.Remove(dir)
		}
	}()
	icon, err := windowsIcon()
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "KiteHop.ico"), icon, 0o600); err != nil {
		return "", err
	}
	// Wails loads the window icon from resource ID 3.
	if err := os.WriteFile(filepath.Join(dir, "icon.rc"), []byte("3 ICON \"KiteHop.ico\"\n"), 0o600); err != nil {
		return "", err
	}
	for _, cmd := range []*exec.Cmd{
		exec.Command("llvm-rc", "/no-preprocess", "/FO", "icon.res", "icon.rc"),
		exec.Command("llvm-cvtres", "/machine:"+machine, "/timestamp:0", "/OUT:"+name, "icon.res"),
	} {
		cmd.Dir, cmd.Stderr = dir, os.Stderr
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("building Windows icon with LLVM: %w", err)
		}
	}
	complete = true
	return filepath.Join(dir, name), nil
}
