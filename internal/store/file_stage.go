package store

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/kitehop-app/kitehop/internal/manifest"
)

// StagedFile owns an unpublished copy. Call Discard on every exit path,
// including after a successful AppendFile.
type StagedFile struct {
	Manifest manifest.Manifest
	store    *Store
	token    [32]byte
	hash     manifest.Hash
}

// A shared lock lets independent processes stage concurrently. An opener
// can reclaim crashed sends only when no writer still owns a staging area.
func (s *Store) stageLease(ctx context.Context, token [32]byte) error {
	f, err := OpenLockFile(filepath.Join(s.dir, "stages.lock"))
	if err != nil {
		return err
	}
	for {
		s.stageMu.Lock()
		if s.closed || ctx.Err() != nil {
			s.stageMu.Unlock()
			f.Close()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return os.ErrClosed
		}
		ok, err := tryStageLock(f, false)
		if ok {
			if s.stages == nil {
				s.stages = make(map[[32]byte]*os.File)
			}
			s.stages[token] = f
		}
		s.stageMu.Unlock()
		if err != nil {
			f.Close()
			return err
		}
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (f *StagedFile) release() {
	s := f.store
	s.stageMu.Lock()
	defer s.stageMu.Unlock()
	if lease := s.stages[f.token]; lease != nil {
		lease.Close()
		delete(s.stages, f.token)
	}
}

func (s *Store) removeAbandonedStages(ctx context.Context) error {
	var pending bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM file_stages)").Scan(&pending); err != nil || !pending {
		return err
	}
	f, err := OpenLockFile(filepath.Join(s.dir, "stages.lock"))
	if err != nil {
		return err
	}
	if ok, err := tryStageLock(f, true); err != nil || !ok {
		f.Close()
		return err
	}
	id, err := s.discardStages(ctx, nil)
	f.Close()
	if err != nil {
		return err
	}
	return s.finishCleanup(ctx, id)
}

func (s *Store) StageFile(ctx context.Context, r io.Reader) (*StagedFile, error) {
	if err := s.checkFileSpace(0); err != nil {
		return nil, err
	}
	f := &StagedFile{store: s}
	rand.Read(f.token[:])
	if err := s.stageLease(ctx, f.token); err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx, "INSERT INTO file_stages(token) VALUES(?)", f.token[:]); err != nil {
		f.release()
		return nil, fileWriteError(err)
	}
	m, err := manifest.Build(r, func(index uint32, data []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.stageMu.RLock()
		defer s.stageMu.RUnlock()
		if s.closed {
			return os.ErrClosed
		}
		return fileWriteError(s.writeBlock(f.token[:], index, data))
	})
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		// No caller has seen this token. Free the private copy even if a full
		// volume would prevent the transaction that retires the stage.
		removeErr := os.RemoveAll(s.blockDir(f.token[:]))
		return nil, errors.Join(err, removeErr, f.Discard(context.WithoutCancel(ctx)))
	}
	f.Manifest, f.hash = m, m.Hash()
	return f, nil
}

func (f *StagedFile) Discard(ctx context.Context) error {
	id, err := f.store.discardStages(ctx, f.token[:])
	f.release()
	if err != nil {
		return err
	}
	return f.store.finishCleanup(ctx, id)
}

// Once published, a token no longer belongs to file_stages. Discard can
// neither invalidate that file nor race a successful commit.
func (s *Store) discardStages(ctx context.Context, token []byte) ([]byte, error) {
	return s.commit(ctx, func(b *batch) error {
		res, err := b.ExecContext(ctx, `INSERT INTO file_garbage(token)
			SELECT token FROM file_stages WHERE ? IS NULL OR token = ?`, token, token)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		b.cleanupID = make([]byte, 32)
		rand.Read(b.cleanupID)
		_, err = b.ExecContext(ctx, "DELETE FROM file_stages WHERE ? IS NULL OR token = ?", token, token)
		return err
	})
}

// AppendFile atomically publishes the signed item and its already durable
// blocks. A failed signing or commit leaves the stage available for Discard.
func (s *Store) AppendFile(ctx context.Context, logID [16]byte, build func(seq, ms int64) (Record, error), file *StagedFile) ([32]byte, Change, error) {
	if file == nil || file.store != s || file.Manifest.Hash() != file.hash {
		return [32]byte{}, Change{}, ErrFileUnavailable
	}
	stage := *file
	id, change, err := s.appendMessage(ctx, logID, build, &stage)
	if err == nil {
		file.release()
	}
	return id, change, fileWriteError(err)
}

func (b *batch) publishFile(ctx context.Context, r Record, file *StagedFile) error {
	h, ok := fileHash(r)
	if !ok || h != file.hash {
		return manifest.ErrHash
	}
	if err := fileUpdated(b.ExecContext(ctx, "DELETE FROM file_stages WHERE token = ?", file.token[:])); err != nil {
		return err
	}
	return b.saveManifest(ctx, r.ID, file.token, file.Manifest, true)
}
