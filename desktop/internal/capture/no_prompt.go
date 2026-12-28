//go:build !darwin || !cgo

package capture

// This platform does not offer a screen recording prompt through this API.
func RequestPermission() bool { return false }

// Preflight is a no-op where the platform checks access at capture time.
func Preflight() error { return nil }
