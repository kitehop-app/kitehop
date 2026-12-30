//go:build darwin && cgo

package applock

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// Keep the test authenticator out of the application. Only an offscreen
// AppKit window is created, and no actual authentication is requested.
func TestNativeWindowLock(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "window")
	compile := exec.Command("xcrun", "clang", "-fobjc-arc", "-fblocks", "-framework", "Cocoa",
		"-framework", "WebKit", "-framework", "LocalAuthentication", "testdata/window.m", "-o", bin)
	if out, err := compile.CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v\n%s", err, out)
	}
	if out, err := exec.Command(bin).CombinedOutput(); err != nil {
		t.Fatalf("run fixture: %v\n%s", err, out)
	}
}
