package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxBrowserLauncher(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	const addr = "https://example.org/test?a=1&b=2#here"
	if openExternal(nil, addr, false) {
		t.Fatal("unexpected launcher")
	}
	for _, tc := range []struct {
		run  string
		want bool
	}{
		{"exit 3", false},
		{"exit 0", true},
	} {
		script := "#!/bin/sh\n[ \"$#\" -eq 1 ] && [ \"$1\" = '" + addr + "' ] || exit 1\n" + tc.run + "\n"
		if err := os.WriteFile(filepath.Join(bin, "xdg-open"), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		if openExternal(nil, addr, false) != tc.want {
			t.Errorf("unexpected launcher result with %s", tc.run)
		}
	}
}
