//go:build darwin && cgo

package main

import (
	"github.com/kitehop-app/kitehop/desktop/internal/macboard"
	"github.com/kitehop-app/kitehop/internal/clipboard"
)

func init() {
	boardFactory = func() clipboard.Board { return macboard.New() }
}
