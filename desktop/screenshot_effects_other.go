//go:build !windows

package main

import "github.com/wailsapp/wails/v3/pkg/application"

func prepareCaptureHide(application.Window) (func(), error) { return nil, nil }
