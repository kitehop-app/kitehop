//go:build darwin && cgo

package screenguide

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// Keep native fixtures out of the application. No AppKit session, Settings
// process or access to actual windows is needed for these checks.
func TestGuideGeometry(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "guide")
	compile := exec.Command("xcrun", "clang", "-fobjc-arc", "-framework", "Cocoa", "-framework", "CoreGraphics",
		"testdata/guide.m", "-o", bin)
	if output, err := compile.CombinedOutput(); err != nil {
		t.Fatalf("build guide checks: %v\n%s", err, output)
	}
	if output, err := exec.Command(bin).CombinedOutput(); err != nil {
		t.Fatalf("guide checks: %v\n%s", err, output)
	}
}
