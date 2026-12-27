package transfer

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// Save writes only to a user-selected path. Publish the complete file with
// an exclusive rename to avoid a check-then-overwrite race at the destination.
func Save(ctx context.Context, path string, src io.Reader, size int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := os.Lstat(path); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".kitehop-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	n, err := io.Copy(f, io.LimitReader(src, size+1))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if n != size {
		return io.ErrUnexpectedEOF
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return publish(f.Name(), path)
}
