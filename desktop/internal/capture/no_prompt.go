//go:build !darwin || !cgo

package capture

// This platform does not offer a screen recording prompt through this API.
func RequestPermission() bool { return false }
