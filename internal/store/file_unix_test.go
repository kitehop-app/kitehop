//go:build unix

package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRejectInsecurePaths(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	keys := &testKeys{dir: t.TempDir()}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.Context(), dir, keys); err == nil {
		t.Fatal("accepted shared directory")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "elsewhere"), filepath.Join(dir, databaseName)); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.Context(), dir, keys); err == nil || keys.sets != 0 {
		t.Fatal("accepted database symlink")
	}
}
