//go:build linux && !gtk3 && !android

package main

import (
	"github.com/kitehop-app/kitehop/desktop/internal/gtkboard"
	"github.com/kitehop-app/kitehop/internal/clipboard"
)

func init() {
	boardFactory = func() clipboard.Board { return gtkboard.New() }
}
