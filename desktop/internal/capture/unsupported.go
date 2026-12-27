//go:build (darwin && !cgo) || (!darwin && !windows && !linux) || (linux && (android || (!amd64 && !arm64)))

package capture

import "context"

func take(context.Context, []Display) (*Frame, error) { return nil, ErrUnavailable }
