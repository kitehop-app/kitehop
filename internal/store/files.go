package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/kitehop-app/kitehop/internal/manifest"
	"github.com/kitehop-app/kitehop/internal/seal"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

var (
	ErrFileUnavailable = errors.New("store: file unavailable")
	ErrFileSpace       = errors.New("store: insufficient space for file")
)

// IsSpaceError also detects a full filesystem or quota during an export.
func IsSpaceError(err error) bool { return errors.Is(err, ErrFileSpace) || diskFull(err) }

// CheckFileSpace checks the database volume, allowing for SQLite pages and a
// WAL checkpoint. This is a preflight, not a reservation against other writers.
func (s *Store) CheckFileSpace(n uint64) error { return s.checkFileSpace(n) }

func (s *Store) checkFileSpace(n uint64) error {
	free, err := availableBytes(s.dir)
	if errors.Is(err, ErrFileSpace) {
		return err
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrFileSpace, err)
	}
	if n > free || free-n < (32<<20)+n/32 {
		return ErrFileSpace
	}
	return nil
}

func blockSpace(available, total uint64, unit int64) (uint64, error) {
	if available > total || unit <= 0 || available > math.MaxUint64/uint64(unit) {
		return 0, ErrFileSpace
	}
	return available * uint64(unit), nil
}

func fileWriteError(err error) error {
	var e *sqlite.Error
	if diskFull(err) || errors.As(err, &e) && e.Code()&0xff == sqlite3.SQLITE_FULL {
		return fmt.Errorf("%w: %w", ErrFileSpace, err)
	}
	return err
}

// FileState reports the verified bytes held for one message. Next is the
// first missing block, or the block count once complete.
type FileState struct {
	ID, Author                            [32]byte
	Hash                                  manifest.Hash
	Size, Saved                           uint64
	Next                                  uint32
	HasManifest, Complete, Cleared, Local bool
}

// Message validation belongs to the caller. Only index a signed attachment,
// never an unknown payload or an item that has not yet arrived in full.
func fileHash(r Record) (manifest.Hash, bool) {
	var p pb.Payload
	if r.Kind != Item || r.Payload == nil || proto.Unmarshal(r.Payload, &p) != nil {
		return manifest.Hash{}, false
	}
	h := p.GetItem().GetManifestHash()
	if len(h) != len(manifest.Hash{}) {
		return manifest.Hash{}, false
	}
	return manifest.Hash(h), true
}

func (b *batch) indexFile(ctx context.Context, r Record) error {
	h, ok := fileHash(r)
	if !ok {
		return nil
	}
	digest := b.s.box.Seal("file-hash", r.ID[:], h[:])
	_, err := b.ExecContext(ctx, "INSERT INTO files(record_id, digest) VALUES(?, ?)", r.ID[:], digest)
	return err
}

// Older clients could store a valid attachment message without its file.
func indexExistingFiles(ctx context.Context, tx *sql.Tx, box *seal.Box) error {
	b := batch{Tx: tx, s: &Store{box: box}}
	rows, err := tx.QueryContext(ctx, selectRecords+"WHERE kind = 3 AND deleted = 0 AND payload IS NOT NULL")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		r, err := b.s.scan(rows)
		if err != nil {
			return err
		}
		if err := b.indexFile(ctx, r); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s *Store) openFileHash(id [32]byte, digest []byte) (manifest.Hash, error) {
	h, err := s.box.Open("file-hash", id[:], digest)
	if err != nil {
		return manifest.Hash{}, err
	}
	if len(h) != len(manifest.Hash{}) {
		return manifest.Hash{}, ErrInvalidRecord
	}
	return manifest.Hash(h), nil
}

const selectFileStates = `SELECT f.record_id, r.author, f.digest, f.size, f.saved,
	f.next_block, f.token IS NOT NULL, f.cleared, f.local
	FROM files f JOIN records r ON r.id = f.record_id
	WHERE r.kind = 3 AND r.deleted = 0 AND r.payload IS NOT NULL`

func (s *Store) scanFile(row interface{ Scan(...any) error }) (FileState, error) {
	var f FileState
	var id, author, digest []byte
	err := row.Scan(&id, &author, &digest, &f.Size, &f.Saved, &f.Next, &f.HasManifest, &f.Cleared, &f.Local)
	if errors.Is(err, sql.ErrNoRows) {
		return FileState{}, ErrFileUnavailable
	}
	if err != nil {
		return FileState{}, err
	}
	if len(id) != 32 || len(author) != 32 {
		return FileState{}, ErrInvalidRecord
	}
	f.ID, f.Author = [32]byte(id), [32]byte(author)
	f.Hash, err = s.openFileHash(f.ID, digest)
	if err != nil {
		return FileState{}, err
	}
	f.Complete = f.HasManifest && f.Saved == f.Size
	return f, nil
}

// FileStates is a snapshot of undeleted attachments. The caller applies the
// current membership view to Author before displaying or requesting them.
func (s *Store) FileStates(ctx context.Context) ([]FileState, error) {
	rows, err := s.db.QueryContext(ctx, selectFileStates+" ORDER BY f.record_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var files []FileState
	for rows.Next() {
		f, err := s.scanFile(rows)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, rows.Err()
}

func (s *Store) FileState(ctx context.Context, id [32]byte) (FileState, error) {
	return s.scanFile(s.db.QueryRowContext(ctx, selectFileStates+" AND f.record_id = ?", id[:]))
}

// FileUsage includes partial downloads, excluding local sends.
func (s *Store) FileUsage(ctx context.Context) (uint64, error) {
	var n uint64
	err := s.db.QueryRowContext(ctx, "SELECT coalesce(sum(saved), 0) FROM files WHERE local = 0").Scan(&n)
	return n, err
}

func (a *Archive) FileUsage(ctx context.Context) (uint64, error) {
	if a.version == 2 {
		return 0, nil
	}
	return a.store.FileUsage(ctx)
}

func (a *Archive) FileState(ctx context.Context, id [32]byte) (FileState, error) {
	if a.version == 2 {
		r, err := a.store.Get(ctx, id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return FileState{}, err
		}
		h, ok := fileHash(r)
		if !ok {
			return FileState{}, ErrFileUnavailable
		}
		return FileState{ID: id, Author: r.Author, Hash: h}, nil
	}
	return a.store.FileState(ctx, id)
}

func (a *Archive) FilePart(ctx context.Context, id [32]byte, index *uint32) ([]byte, error) {
	if a.version == 2 {
		return nil, ErrFileUnavailable
	}
	return a.store.FilePart(ctx, id, index)
}

// The token exists before signing. Bind it to the message in the manifest
// object and bind each block to both that token and its exact position.
func manifestID(id [32]byte, token []byte) []byte { return append(id[:], token...) }
func blockID(token []byte, index uint32) []byte {
	return binary.BigEndian.AppendUint32(token[:len(token):len(token)], index)
}

func (s *Store) openManifest(id [32]byte, token, digest, object []byte) (manifest.Manifest, error) {
	want, err := s.openFileHash(id, digest)
	if err != nil {
		return manifest.Manifest{}, err
	}
	data, err := s.box.Open("file-manifest", manifestID(id, token), object)
	if err != nil {
		return manifest.Manifest{}, err
	}
	return manifest.Parse(data, want)
}

// FilePart reads a complete file in a single snapshot. A nil index requests
// the manifest. No caller can read a partially downloaded or cleared file.
func (s *Store) FilePart(ctx context.Context, id [32]byte, index *uint32) ([]byte, error) {
	var token, digest, object []byte
	err := s.db.QueryRowContext(ctx, `SELECT f.token, f.digest, f.manifest FROM files f
		WHERE f.record_id = ? AND f.token IS NOT NULL AND f.saved = f.size`, id[:]).
		Scan(&token, &digest, &object)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrFileUnavailable
	}
	if err != nil {
		return nil, err
	}
	m, err := s.openManifest(id, token, digest, object)
	if err != nil {
		return nil, err
	}
	if index == nil {
		return m.Bytes(), nil
	}
	if *index >= m.Blocks() {
		return nil, manifest.ErrBlock
	}
	data, err := s.readBlock(token, *index)
	if err != nil {
		return nil, err
	}
	if err := m.VerifyBlock(*index, data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Store) SaveFileManifest(ctx context.Context, id [32]byte, data []byte) error {
	return fileWriteError(s.write(ctx, func(b *batch) error {
		var digest []byte
		var present bool
		err := b.QueryRowContext(ctx, `SELECT digest, token IS NOT NULL FROM files
			WHERE record_id = ? AND cleared = 0`, id[:]).Scan(&digest, &present)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrFileUnavailable
		}
		if err != nil {
			return err
		}
		want, err := s.openFileHash(id, digest)
		if err != nil {
			return err
		}
		m, err := manifest.Parse(data, want)
		if err != nil || present {
			return err
		}
		var token [32]byte
		rand.Read(token[:])
		return b.saveManifest(ctx, id, token, m, false)
	}))
}

func (b *batch) saveManifest(ctx context.Context, id, token [32]byte, m manifest.Manifest, local bool) error {
	data := m.Bytes()
	if err := b.s.checkFileSpace(uint64(len(data))); err != nil {
		return err
	}
	var saved uint64
	var next uint32
	var progress []byte
	if local {
		saved, next = m.Size(), m.Blocks()
	} else {
		progress = make([]byte, (m.Blocks()+7)/8)
	}
	object := b.s.box.Seal("file-manifest", manifestID(id, token[:]), data)
	res, err := b.ExecContext(ctx, `UPDATE files SET token = ?, manifest = ?, size = ?, saved = ?, next_block = ?, progress = ?, local = local OR ?
		WHERE record_id = ? AND cleared = 0 AND token IS NULL`, token[:], object, m.Size(), saved, next, progress, local, id[:])
	return fileUpdated(res, err)
}

func fileUpdated(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrFileUnavailable
	}
	return err
}

// SaveFileBlock verifies against the committed manifest before recording
// progress. An identical retry is harmless, including after a restart.
func (s *Store) SaveFileBlock(ctx context.Context, id [32]byte, index uint32, data []byte) error {
	// Authenticate before taking the writer lock. A concurrent clear or
	// redownload changes the token, so recheck it inside the transaction.
	var token, digest, object []byte
	err := s.db.QueryRowContext(ctx, `SELECT token, digest, manifest FROM files
		WHERE record_id = ? AND token IS NOT NULL`, id[:]).Scan(&token, &digest, &object)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrFileUnavailable
	}
	if err != nil {
		return err
	}
	m, err := s.openManifest(id, token, digest, object)
	if err != nil {
		return err
	}
	if err := m.VerifyBlock(index, data); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Keep the writer lock across the filesystem operation even on cancellation.
	// An asynchronous rollback could let a deletion race the block rename.
	return fileWriteError(s.write(context.WithoutCancel(ctx), func(b *batch) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var progress []byte
		var next uint32
		err := b.QueryRowContext(ctx, `SELECT next_block, progress FROM files
			WHERE record_id = ? AND token = ?`, id[:], token).Scan(&next, &progress)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrFileUnavailable
		}
		if err != nil {
			return err
		}
		if index < next {
			return nil
		}
		if len(progress) != int((m.Blocks()+7)/8) {
			return ErrInvalidRecord
		}
		if hasBlock(progress, index) {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.writeBlock(token, index, data); err != nil {
			return err
		}
		progress[index/8] |= 1 << (index % 8)
		for next < m.Blocks() && hasBlock(progress, next) {
			next++
		}
		if next == m.Blocks() {
			progress = nil
		}
		_, err = b.ExecContext(ctx, "UPDATE files SET saved = saved + ?, next_block = ?, progress = ? WHERE record_id = ?", len(data), next, progress, id[:])
		return err
	}))
}

func hasBlock(progress []byte, index uint32) bool {
	return int(index/8) < len(progress) && progress[index/8]&(1<<(index%8)) != 0
}

func (b *batch) removeBlocks(ctx context.Context, id [32]byte) error {
	_, err := b.ExecContext(ctx, `INSERT INTO file_garbage(token)
		SELECT token FROM files WHERE record_id = ? AND token IS NOT NULL`, id[:])
	return err
}

func (b *batch) deleteFile(ctx context.Context, id [32]byte) error {
	if err := b.removeBlocks(ctx, id); err != nil {
		return err
	}
	_, err := b.ExecContext(ctx, "DELETE FROM files WHERE record_id = ?", id[:])
	return err
}

// ClearFile keeps the original item and suppresses automatic downloads.
func (s *Store) ClearFile(ctx context.Context, id [32]byte) error {
	return fileWriteError(s.write(ctx, func(b *batch) error {
		if err := b.removeBlocks(ctx, id); err != nil {
			return err
		}
		b.cleanupID = make([]byte, 32)
		rand.Read(b.cleanupID)
		return fileUpdated(b.ExecContext(ctx, `UPDATE files SET cleared = 1, token = NULL,
			manifest = NULL, progress = NULL, saved = 0, next_block = 0 WHERE record_id = ?`, id[:]))
	}))
}

// AllowFile opts back in after an explicit request to download this item.
func (s *Store) AllowFile(ctx context.Context, id [32]byte) error {
	return fileWriteError(fileUpdated(s.db.ExecContext(ctx, "UPDATE files SET cleared = 0 WHERE record_id = ?", id[:])))
}
