package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kitehop-app/kitehop/internal/manifest"
)

func (s *Store) blockDir(token []byte) string {
	return filepath.Join(s.dir, "blocks-"+hex.EncodeToString(token))
}

func blockName(index uint32) string { return strconv.FormatUint(uint64(index), 10) }

// Only ciphertext touches the filesystem. Make it durable before the
// transaction can mark this block present, even when blocks arrive out of order.
func (s *Store) writeBlock(token []byte, index uint32, data []byte) error {
	if err := s.checkFileSpace(uint64(len(data))); err != nil {
		return err
	}
	dir := s.blockDir(token)
	if err := checkPath(dir, os.ModeDir|0o700); errors.Is(err, os.ErrNotExist) {
		if err := prepareDir(dir); err != nil {
			return err
		}
		if err := syncDir(s.dir); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	object := s.box.Seal("file-block", blockID(token, index), data)
	f, err := os.CreateTemp(dir, ".block-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(object)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), filepath.Join(dir, blockName(index))); err != nil {
		return err
	}
	return syncDir(dir)
}

func (s *Store) readBlock(token []byte, index uint32) ([]byte, error) {
	dir := s.blockDir(token)
	if err := checkPath(dir, os.ModeDir|0o700); err != nil {
		return nil, errors.Join(ErrFileUnavailable, err)
	}
	path := filepath.Join(dir, blockName(index))
	if err := checkPath(path, 0o600); err != nil {
		return nil, errors.Join(ErrFileUnavailable, err)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.Join(ErrFileUnavailable, err)
	}
	// Allow the envelope overhead, never allocate from an untrusted file size.
	object, err := io.ReadAll(io.LimitReader(f, manifest.BlockSize+128))
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	return s.box.Open("file-block", blockID(token, index), object)
}

// A crash can leave a renamed block just before its progress update commits.
// Only incomplete receives can have these orphans. Serialize with writes so
// an opener can never remove another process's in-flight block.
func (s *Store) removeOrphanBlocks(ctx context.Context) error {
	const incomplete = "SELECT token, progress FROM files WHERE token IS NOT NULL AND saved < size"
	var pending bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS("+incomplete+")").Scan(&pending); err != nil || !pending {
		return err
	}
	return s.write(context.WithoutCancel(ctx), func(b *batch) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		rows, err := b.QueryContext(ctx, incomplete)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var token, progress []byte
			if err := rows.Scan(&token, &progress); err != nil {
				return err
			}
			if err := s.cleanPartial(ctx, token, progress); err != nil {
				return err
			}
		}
		return rows.Err()
	})
}

func (s *Store) cleanPartial(ctx context.Context, token, progress []byte) error {
	dir := s.blockDir(token)
	if err := checkPath(dir, os.ModeDir|0o700); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	orphans, err := orphanNames(ctx, d, progress)
	if err = errors.Join(err, d.Close()); err != nil {
		return err
	}
	for _, name := range orphans {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

// Removing entries during enumeration can invalidate the directory cursor.
// Retain only orphan names, not the full list of verified blocks.
func orphanNames(ctx context.Context, d *os.File, progress []byte) ([]string, error) {
	var names []string
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		batch, err := d.Readdirnames(128)
		if err == io.EOF {
			return names, nil
		}
		if err != nil {
			return nil, err
		}
		for _, name := range batch {
			i, parseErr := strconv.ParseUint(name, 10, 32)
			if strings.HasPrefix(name, ".block-") || parseErr == nil && !hasBlock(progress, uint32(i)) {
				names = append(names, name)
			}
		}
	}
}

// A committed deletion makes the random directory unreachable first. Keep
// the tombstone until all handles (notably on Windows) allow removal.
func (s *Store) cleanReleasedBlocks(ctx context.Context) error {
	var after []byte
	var firstErr error
	for {
		var token []byte
		err := s.cleanupDB.QueryRowContext(ctx, `SELECT token FROM file_garbage
			WHERE token > coalesce(?, x'') ORDER BY token LIMIT 1`, after).Scan(&token)
		if errors.Is(err, sql.ErrNoRows) {
			return firstErr
		}
		if err != nil {
			return errors.Join(firstErr, err)
		}
		if len(token) != 32 {
			return ErrInvalidRecord
		}
		after = token
		if err = os.RemoveAll(s.blockDir(token)); err == nil {
			err = syncDir(s.dir)
		}
		if err == nil {
			_, err = s.cleanupDB.ExecContext(ctx, "DELETE FROM file_garbage WHERE token = ?", token)
		}
		if firstErr == nil {
			firstErr = err
		}
	}
}
