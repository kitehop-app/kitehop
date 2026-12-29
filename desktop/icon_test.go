package main

import (
	"bytes"
	"testing"

	"github.com/kitehop-app/kitehop/packaging/icons"
)

func TestBundleKeepsNativeDockIcon(t *testing.T) {
	w := &shell{}
	if w.options(true).Icon != nil {
		t.Fatal("a runtime icon would replace the bundle's Dock icon")
	}
	if !bytes.Equal(w.options(false).Icon, icons.App) {
		t.Fatal("missing standalone launcher icon")
	}
}
