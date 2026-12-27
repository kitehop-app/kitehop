package main

import (
	"errors"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestCompileWindowsInstaller(t *testing.T) {
	compiler, err := innoCompiler()
	if errors.Is(err, exec.ErrNotFound) {
		t.Skip("Inno Setup is not installed")
	}
	must(t, err)
	win := target{"windows", "amd64"}
	o := fixture(t, win)
	work := t.TempDir()
	must(t, win.layout(work, o))
	// Compile a disposable installer with inert inputs. Never run the result.
	cmd := exec.CommandContext(t.Context(), compiler, "/Qp", "installer.iss")
	cmd.Dir = work
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compiling the Windows installer: %v\n%s", err, output)
	}
	must(t, regular(filepath.Join(work, win.name(o.version)+".exe")))
}
