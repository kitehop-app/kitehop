//go:build !linux && !darwin && !windows

package transfer

import "os"

func publish(from, to string) error { return os.Link(from, to) }
