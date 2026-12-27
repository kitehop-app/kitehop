package transfer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSafeSuggestion(t *testing.T) {
	for raw, want := range map[string]string{
		"../parent\\a\u202etxt\x00. ": "atxt", "D:\\folder\\NUL.txt": "_NUL.txt", "../..": "attachment", "COM¹": "_COM¹", "photo:live?.png": "photo_live_.png", "./一张图.png": "一张图.png",
	} {
		if got := Name(raw); got != want {
			t.Errorf("%q became %q, want %q", raw, got, want)
		}
	}
	if s := Name(strings.Repeat("画🌙", 300)); len(s) > 255 || !utf8.ValidString(s) {
		t.Fatal(s)
	}
}
func TestExportIsExclusiveAndComplete(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "saved")
	ctx := t.Context()
	for _, size := range []int64{2, 4} {
		if Save(ctx, path, strings.NewReader("abc"), size) == nil {
			t.Fatal("saved invalid length")
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if Save(canceled, path, strings.NewReader("abc"), 3) == nil {
		t.Fatal("saved canceled file")
	}
	if err := Save(ctx, path, strings.NewReader("abc"), 3); err != nil {
		t.Fatal(err)
	}
	if err := Save(ctx, path, strings.NewReader("xyz"), 3); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "abc" {
		t.Fatalf("%v: %q", err, b)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatal("temporary files left behind")
	}
}

func TestPublishNeverReplacesExistingTarget(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "from"), filepath.Join(dir, "to")
	for _, p := range []string{src, dst} {
		if err := os.WriteFile(p, []byte(p), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := publish(src, dst); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing target: %v", err)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != dst {
		t.Fatal("replaced target", err)
	}
	link := dst + ".link"
	if os.Symlink("missing", link) == nil {
		if err := publish(src, link); !errors.Is(err, os.ErrExist) {
			t.Fatal("replaced dangling symlink", err)
		}
	}
}
