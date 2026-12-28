//go:build windows

package main

import (
	"github.com/kitehop-app/kitehop/desktop/internal/winboard"
	"github.com/kitehop-app/kitehop/internal/clipboard"
)

func init() {
	boardFactory = func() clipboard.Board { return winboard.New() }
}
