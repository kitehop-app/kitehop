package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"
	"time"

	"github.com/kitehop-app/kitehop/internal/manifest"
	"github.com/kitehop-app/kitehop/internal/seal"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

func fileOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func attachment(t *testing.T, seq, ms int64, h manifest.Hash) Record {
	t.Helper()
	p, err := proto.Marshal(&pb.Payload{Nonce: make([]byte, 32), Body: &pb.Payload_Item{Item: &pb.Item{
		ManifestHash: h[:], FileName: proto.String("attachment.txt"), MediaType: proto.String("text/plain"),
	}}})
	fileOK(t, err)
	return record(testLog, seq, ms, Item, p)
}

func fileMessage(t *testing.T, seq int64, data []byte) (Record, manifest.Manifest) {
	t.Helper()
	m, err := manifest.Build(bytes.NewReader(data), nil)
	fileOK(t, err)
	return attachment(t, seq, seq, m.Hash()), m
}

func localFile(t *testing.T, s *Store, data []byte) (Record, *StagedFile) {
	t.Helper()
	ctx := t.Context()
	stage, err := s.StageFile(ctx, bytes.NewReader(data))
	fileOK(t, err)
	var r Record
	id, change, err := s.AppendFile(ctx, testLog, func(seq, ms int64) (Record, error) {
		r = attachment(t, seq, ms, stage.Manifest.Hash())
		return r, nil
	}, stage)
	fileOK(t, err)
	if id != r.ID || !change.Inserted {
		t.Fatalf("missing published item %x: %+v", id, change)
	}
	fileOK(t, stage.Discard(ctx))
	return r, stage
}

func fileToken(t *testing.T, s *Store, id [32]byte) []byte {
	t.Helper()
	var token []byte
	fileOK(t, s.db.QueryRow("SELECT token FROM files WHERE record_id = ?", id[:]).Scan(&token))
	return token
}

func requireMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected file at %q: %v", path, err)
	}
}

func TestFileReceiveAndResume(t *testing.T) {
	ctx := t.Context()
	dir, keys := filepath.Join(t.TempDir(), "data"), &testKeys{dir: t.TempDir()}
	s := openTest(t, dir, keys)
	data := append(bytes.Repeat([]byte{'A'}, manifest.BlockSize), []byte("last")...)
	first, last := data[:manifest.BlockSize], data[manifest.BlockSize:]
	r, m := fileMessage(t, 2, data)
	save(t, s, item(1, "text"), absent(r))
	if _, err := s.FileState(ctx, r.ID); !errors.Is(err, ErrFileUnavailable) {
		t.Fatalf("indexed missing payload: %v", err)
	}
	if err := s.SaveFileManifest(ctx, r.ID, m.Bytes()); !errors.Is(err, ErrFileUnavailable) {
		t.Fatal(err)
	}
	if change, err := s.SaveMessage(ctx, r); err != nil || !change.Filled {
		t.Fatalf("late payload: %+v %v", change, err)
	}
	want := FileState{ID: r.ID, Author: r.Author, Hash: m.Hash()}
	check := func() {
		t.Helper()
		rows, err := s.FileStates(ctx)
		if err != nil || len(rows) != 1 || rows[0] != want {
			t.Fatalf("want %+v, got %+v (%v)", want, rows, err)
		}
		if state, err := s.FileState(ctx, r.ID); err != nil || state != want {
			t.Fatalf("state %+v, %v", state, err)
		}
		if usage, err := s.FileUsage(ctx); err != nil || usage != want.Saved {
			t.Fatalf("usage %d, %v", usage, err)
		}
	}
	check()
	if err := s.SaveFileManifest(ctx, r.ID, m.Bytes()[1:]); !errors.Is(err, manifest.ErrHash) {
		t.Fatalf("invalid manifest: %v", err)
	}
	if err := s.SaveFileBlock(ctx, r.ID, 0, first); !errors.Is(err, ErrFileUnavailable) {
		t.Fatalf("block without manifest: %v", err)
	}
	check()
	fileOK(t, s.SaveFileManifest(ctx, r.ID, m.Bytes()))
	want.HasManifest, want.Size = true, m.Size()
	for _, bad := range []struct {
		i uint32
		p []byte
	}{{0, last}, {1, []byte("xxxx")}, {2, last}} {
		if err := s.SaveFileBlock(ctx, r.ID, bad.i, bad.p); !errors.Is(err, manifest.ErrBlock) {
			t.Fatalf("invalid block %d: %v", bad.i, err)
		}
	}
	check()
	token := fileToken(t, s, r.ID)
	requireMissing(t, s.blockDir(token))
	fileOK(t, s.SaveFileBlock(ctx, r.ID, 1, last))
	fileOK(t, s.SaveFileBlock(ctx, r.ID, 1, last))
	fileOK(t, s.SaveFileManifest(ctx, r.ID, m.Bytes()))
	want.Saved = uint64(len(last))
	check()
	if data, err := s.FilePart(ctx, r.ID, nil); !errors.Is(err, ErrFileUnavailable) || data != nil {
		t.Fatalf("served a partial download: %v", err)
	}
	// Simulate crashes before rename and immediately before the index commit.
	tmp := filepath.Join(s.blockDir(token), ".block-abandoned")
	fileOK(t, os.WriteFile(tmp, []byte("temporary"), 0o600))
	fileOK(t, s.writeBlock(token, 0, first))
	fileOK(t, s.Close())
	s = openTest(t, dir, keys)
	requireMissing(t, tmp)
	requireMissing(t, filepath.Join(s.blockDir(token), "0"))
	check()
	fileOK(t, s.SaveFileBlock(ctx, r.ID, 0, first))
	fileOK(t, s.SaveFileBlock(ctx, r.ID, 1, last))
	want.Complete, want.Next, want.Saved = true, 2, want.Size
	check()
	if raw, err := s.FilePart(ctx, r.ID, nil); err != nil || !bytes.Equal(raw, m.Bytes()) {
		t.Fatalf("manifest: %v", err)
	}
	for i, block := range [][]byte{first, last} {
		idx := uint32(i)
		if got, err := s.FilePart(ctx, r.ID, &idx); err != nil || !bytes.Equal(got, block) {
			t.Fatalf("block %d: %v", idx, err)
		}
	}
	n := m.Blocks()
	if _, err := s.FilePart(ctx, r.ID, &n); !errors.Is(err, manifest.ErrBlock) {
		t.Fatalf("out of range: %v", err)
	}
}

func TestFileStagePublicationAndRecovery(t *testing.T) {
	ctx := t.Context()
	dir, keys := filepath.Join(t.TempDir(), "data"), &testKeys{dir: t.TempDir()}
	s := openTest(t, dir, keys)
	fail := errors.New("source moved")
	if f, err := s.StageFile(ctx, io.MultiReader(bytes.NewReader(make([]byte, manifest.BlockSize)), iotest.ErrReader(fail))); !errors.Is(err, fail) || f != nil {
		t.Fatalf("failed read produced a stage: %v", err)
	}
	if dirs, err := filepath.Glob(filepath.Join(dir, "blocks-*")); err != nil || len(dirs) != 0 {
		t.Fatalf("failed read leaked files: %v %v", dirs, err)
	}
	f, err := s.StageFile(ctx, bytes.NewReader([]byte("hello")))
	fileOK(t, err)
	other := openTest(t, dir, keys)
	parallel, err := other.StageFile(ctx, bytes.NewReader([]byte("other send")))
	fileOK(t, err)
	fileOK(t, parallel.Discard(ctx))
	if rows, err := other.FileStates(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("stage was published: %v, %v", rows, err)
	}
	build := func(seq, ms int64) (Record, error) {
		if seq != 1 {
			t.Fatalf("failed append consumed a sequence: %d", seq)
		}
		return attachment(t, seq, ms, f.Manifest.Hash()), nil
	}
	if _, _, err := other.AppendFile(ctx, testLog, build, f); !errors.Is(err, ErrFileUnavailable) {
		t.Fatal("stage crossed stores", err)
	}
	if _, _, err := s.AppendFile(ctx, testLog, func(seq, ms int64) (Record, error) {
		return attachment(t, seq, ms, manifest.Hash{1}), nil
	}, f); !errors.Is(err, manifest.ErrHash) {
		t.Fatalf("accepted mismatched signed manifest: %v", err)
	}
	if _, _, err := s.AppendFile(ctx, testLog, func(seq, ms int64) (Record, error) {
		return Record{}, fail
	}, f); !errors.Is(err, fail) {
		t.Fatal(err)
	}
	id, _, err := s.AppendFile(ctx, testLog, build, f)
	fileOK(t, err)
	fileOK(t, f.Discard(ctx))
	if state, err := other.FileState(ctx, id); err != nil || !state.Complete || !state.Local || state.Next != 1 || state.Saved != 5 {
		t.Fatal(state, err)
	}
	if n, err := s.FileUsage(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	orphan, err := s.StageFile(ctx, bytes.NewReader([]byte("orphan")))
	fileOK(t, err)
	fileOK(t, s.Close())
	s = openTest(t, dir, keys)
	requireMissing(t, s.blockDir(orphan.token[:]))
	idx := uint32(0)
	if got, err := s.FilePart(ctx, id, &idx); err != nil || string(got) != "hello" {
		t.Fatal("lost published block", err)
	}
	gone, err := s.StageFile(ctx, bytes.NewReader([]byte("discard")))
	fileOK(t, err)
	fileOK(t, gone.Discard(ctx))
	fileOK(t, gone.Discard(ctx))
	if _, _, err := s.AppendFile(ctx, testLog, func(seq, ms int64) (Record, error) {
		return attachment(t, seq, ms, gone.Manifest.Hash()), nil
	}, gone); !errors.Is(err, ErrFileUnavailable) {
		t.Fatal("reused discarded stage", err)
	}
}

func TestFileClearAndDeletion(t *testing.T) {
	ctx := t.Context()
	dir, keys := filepath.Join(t.TempDir(), "data"), &testKeys{dir: t.TempDir()}
	s := openTest(t, dir, keys)
	data := []byte("attachment")
	r, m := fileMessage(t, 1, data)
	save(t, s, r)
	fill := func() {
		t.Helper()
		fileOK(t, s.SaveFileManifest(ctx, r.ID, m.Bytes()))
		fileOK(t, s.SaveFileBlock(ctx, r.ID, 0, data))
	}
	reject := func() {
		t.Helper()
		if err := s.SaveFileManifest(ctx, r.ID, m.Bytes()); !errors.Is(err, ErrFileUnavailable) {
			t.Fatalf("late manifest accepted: %v", err)
		}
		if err := s.SaveFileBlock(ctx, r.ID, 0, data); !errors.Is(err, ErrFileUnavailable) {
			t.Fatalf("late block accepted: %v", err)
		}
		if _, err := s.FilePart(ctx, r.ID, nil); !errors.Is(err, ErrFileUnavailable) {
			t.Fatalf("served missing file: %v", err)
		}
	}
	fill()
	oldToken := fileToken(t, s, r.ID)
	fileOK(t, s.ClearFile(ctx, r.ID))
	requireMissing(t, s.blockDir(oldToken))
	checkRecord(t, s, r, Present)
	fileOK(t, s.Close())
	s = openTest(t, dir, keys)
	save(t, s, r)
	reject()
	state, err := s.FileState(ctx, r.ID)
	if err != nil || !state.Cleared || state.HasManifest || state.Size != m.Size() || state.Saved != 0 {
		t.Fatalf("lost suppression: %+v, %v", state, err)
	}
	fileOK(t, s.AllowFile(ctx, r.ID))
	fill()
	token := fileToken(t, s, r.ID)
	if bytes.Equal(token, oldToken) {
		t.Fatal("reused retired token")
	}
	del := deletion(2, r)
	if err := s.Save(ctx, del, Record{}); !errors.Is(err, ErrInvalidRecord) {
		t.Fatal(err)
	}
	if _, err := s.FilePart(ctx, r.ID, new(uint32)); err != nil {
		t.Fatalf("rolled-back deletion removed data: %v", err)
	}
	reader := openTest(t, dir, keys)
	rows, err := reader.db.QueryContext(ctx, "SELECT manifest FROM files")
	if err != nil || !rows.Next() {
		t.Fatal("pin WAL", err)
	}
	defer rows.Close()
	if change, err := s.SaveMessage(ctx, del); !errors.Is(err, ErrCleanupPending) || !change.Deleted {
		t.Fatalf("deferred cleanup: %+v, %v", change, err)
	}
	requireMissing(t, s.blockDir(token))
	reject()
	fileOK(t, rows.Close())
	fileOK(t, s.Cleanup(ctx))
	save(t, s, absent(r), r, del)
	checkRecord(t, s, r, Deleted)
	reject()
	if err := s.AllowFile(ctx, r.ID); !errors.Is(err, ErrFileUnavailable) {
		t.Fatalf("enabled deleted file: %v", err)
	}
	r, m = fileMessage(t, 3, data)
	save(t, s, deletion(4, r), absent(r), r)
	reject()
	// A full item can also arrive directly after its deletion, with no
	// previous header-only copy. Check the underlying index as well as reads.
	r, m = fileMessage(t, 5, data)
	save(t, s, deletion(6, r), r)
	checkRecord(t, s, r, Deleted)
	reject()
	if err := s.AllowFile(ctx, r.ID); !errors.Is(err, ErrFileUnavailable) {
		t.Fatal("allowed a deleted file", err)
	}
	var count int
	fileOK(t, s.db.QueryRow("SELECT count(*) FROM files WHERE record_id = ?", r.ID[:]).Scan(&count))
	if count != 0 {
		t.Fatal("indexed a deleted attachment")
	}
	if files, err := s.FileStates(ctx); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func TestFileAuthenticatedStorage(t *testing.T) {
	s := newTest(t)
	data := []byte(rand.Text())
	a, _ := localFile(t, s, data)
	b, _ := localFile(t, s, data)
	x, y := fileToken(t, s, a.ID), fileToken(t, s, b.ID)
	first := filepath.Join(s.blockDir(x), "0")
	second := filepath.Join(s.blockDir(y), "0")
	one, two := readFile(t, first), readFile(t, second)
	if bytes.Equal(x, y) || bytes.Equal(one, two) || bytes.Contains(one, data) {
		t.Fatal("file plaintext or shared content")
	}
	h, _ := fileHash(a)
	fileOK(t, s.Close())
	for _, p := range []string{databaseName, "stages.lock"} {
		raw := readFile(t, filepath.Join(s.dir, p))
		if bytes.Contains(raw, h[:]) || bytes.Contains(raw, data) {
			t.Fatal("raw file or manifest hash in storage")
		}
	}
}

func TestFileTamperDetection(t *testing.T) {
	ctx, s := t.Context(), newTest(t)
	data := []byte(rand.Text())
	a, _ := localFile(t, s, data)
	b, _ := localFile(t, s, data)
	x, y := fileToken(t, s, a.ID), fileToken(t, s, b.ID)
	path := filepath.Join(s.blockDir(x), "0")
	other := readFile(t, filepath.Join(s.blockDir(y), "0"))
	for _, replacement := range [][]byte{other, s.box.Seal("file-block", blockID(x, 1), data)} {
		fileOK(t, os.WriteFile(path, replacement, 0o600))
		if got, err := s.FilePart(ctx, a.ID, new(uint32)); !errors.Is(err, seal.ErrInvalid) || got != nil {
			t.Fatalf("accepted block substitution: %v", err)
		}
	}
	_, err := s.db.Exec("UPDATE files SET manifest = (SELECT manifest FROM files WHERE record_id = ?) WHERE record_id = ?", b.ID[:], a.ID[:])
	fileOK(t, err)
	if got, err := s.FilePart(ctx, a.ID, nil); !errors.Is(err, seal.ErrInvalid) || got != nil {
		t.Fatalf("accepted manifest substitution: %v", err)
	}
}

func TestFileArchivesAndMigration(t *testing.T) {
	ctx := t.Context()
	dir, keys := filepath.Join(t.TempDir(), "data"), &testKeys{dir: t.TempDir()}
	s := openTest(t, dir, keys)
	text := item(1, "previous history")
	empty, m := fileMessage(t, 2, nil)
	r, other := fileMessage(t, 3, []byte("archive"))
	save(t, s, text, empty, r)
	_, err := s.db.Exec("DROP TABLE files; DROP TABLE file_garbage; DROP TABLE file_stages; PRAGMA user_version=2")
	fileOK(t, err)
	closeArchiveSource(t, s)
	path := filepath.Join(dir, databaseName)
	before := readFile(t, path)
	a := openArchiveTest(t, dir, keys)
	if state, err := a.FileState(ctx, r.ID); err != nil || state.HasManifest || state.Hash != other.Hash() {
		t.Fatal(state, err)
	}
	if _, err := a.FilePart(ctx, r.ID, nil); !errors.Is(err, ErrFileUnavailable) {
		t.Fatal(err)
	}
	if n, err := a.FileUsage(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	fileOK(t, a.Close())
	if !bytes.Equal(before, readFile(t, path)) {
		t.Fatal("v2 archive was modified")
	}
	s = openTest(t, dir, keys)
	checkRecord(t, s, text, Present)
	if states, err := s.FileStates(ctx); err != nil || len(states) != 2 {
		t.Fatal(states, err)
	}
	fileOK(t, s.SaveFileManifest(ctx, empty.ID, m.Bytes()))
	fileOK(t, s.SaveFileManifest(ctx, r.ID, other.Bytes()))
	fileOK(t, s.SaveFileBlock(ctx, r.ID, 0, []byte("archive")))
	local, _ := localFile(t, s, nil)
	fileOK(t, s.PrepareArchive(ctx))
	closeArchiveSource(t, s)
	before = readFile(t, path)
	a = openArchiveTest(t, dir, keys)
	for _, row := range []Record{empty, local} {
		if state, err := a.FileState(ctx, row.ID); err != nil || !state.Complete || state.Size != 0 {
			t.Fatal(state, err)
		}
		if raw, err := a.FilePart(ctx, row.ID, nil); err != nil || !bytes.Equal(raw, m.Bytes()) {
			t.Fatal(raw, err)
		}
		if _, err := a.FilePart(ctx, row.ID, new(uint32)); !errors.Is(err, manifest.ErrBlock) {
			t.Fatal(err)
		}
	}
	if n, err := a.FileUsage(ctx); err != nil || n != 7 {
		t.Fatal(n, err)
	}
	if data, err := a.FilePart(ctx, r.ID, new(uint32)); err != nil || string(data) != "archive" {
		t.Fatal("failed to reopen archived attachment", err)
	}
	fileOK(t, a.Close())
	if !bytes.Equal(before, readFile(t, path)) {
		t.Fatal("archive changed")
	}
}

func TestFileSpacePreflight(t *testing.T) {
	for _, n := range []uint64{math.MaxUint64, math.MaxUint64/4096 + 1} {
		if _, err := blockSpace(n, n, 4096); !IsSpaceError(err) {
			t.Fatalf("capacity overflow for %d blocks: %v", n, err)
		}
	}
	if n, err := blockSpace(7, 8, 4096); err != nil || n != 7*4096 {
		t.Fatal(n, err)
	}
	if IsSpaceError(os.ErrPermission) || !IsSpaceError(errors.Join(ErrFileSpace, os.ErrNotExist)) {
		t.Fatal("wrong space error classification")
	}
	s := newTest(t)
	fileOK(t, s.CheckFileSpace(0))
	if err := s.CheckFileSpace(math.MaxUint64); !errors.Is(err, ErrFileSpace) {
		t.Fatal("overflow bypassed preflight", err)
	}
	s.dir = filepath.Join(t.TempDir(), "missing")
	if err := s.CheckFileSpace(1); !errors.Is(err, ErrFileSpace) || !errors.Is(err, os.ErrNotExist) {
		t.Fatal("lost preflight error", err)
	}
}

func TestFileDeleteDuringDownload(t *testing.T) {
	ctx := t.Context()
	dir, keys := filepath.Join(t.TempDir(), "data"), &testKeys{dir: t.TempDir()}
	writer, remover := openTest(t, dir, keys), openTest(t, dir, keys)
	data := []byte("unpublished incoming block")
	r, m := fileMessage(t, 1, data)
	save(t, writer, r)
	fileOK(t, writer.SaveFileManifest(ctx, r.ID, m.Bytes()))
	token := fileToken(t, writer, r.ID)
	start := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		<-start
		result <- writer.SaveFileBlock(ctx, r.ID, 0, data)
	}()
	close(start)
	removeErr := remover.Save(ctx, deletion(2, r))
	if err := <-result; err != nil && !errors.Is(err, ErrFileUnavailable) {
		t.Fatalf("receiving in flight: %v", err)
	}
	if removeErr != nil && !errors.Is(removeErr, ErrCleanupPending) {
		t.Fatal(removeErr)
	}
	fileOK(t, writer.Cleanup(ctx))
	requireMissing(t, writer.blockDir(token))
	checkRecord(t, writer, r, Deleted)
	if _, err := writer.FileState(ctx, r.ID); !errors.Is(err, ErrFileUnavailable) {
		t.Fatal(err)
	}
}

func TestFileCleanupResumesAfterCommit(t *testing.T) {
	ctx := t.Context()
	dir, keys := filepath.Join(t.TempDir(), "data"), &testKeys{dir: t.TempDir()}
	s := openTest(t, dir, keys)
	r, stage := localFile(t, s, []byte("discard next time"))
	path := filepath.Join(s.blockDir(stage.token[:]), "0")
	// Stop after the deletion transaction commits, before any filesystem work.
	tx, err := s.db.BeginTx(ctx, nil)
	fileOK(t, err)
	defer tx.Rollback()
	b := batch{Tx: tx, s: s}
	fileOK(t, b.put(ctx, deletion(2, r), true))
	_, err = tx.Exec("UPDATE settings SET cleanup_id = ?", b.cleanupID)
	fileOK(t, err)
	fileOK(t, tx.Commit())
	if _, err := s.FilePart(ctx, r.ID, nil); !errors.Is(err, ErrFileUnavailable) {
		t.Fatal("unlinked file still served", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	fileOK(t, s.Close())
	s = openTest(t, dir, keys)
	requireMissing(t, path)
	checkRecord(t, s, r, Deleted)
	checkCleanupID(t, s, nil)
}

func TestFileRetriedCleanupNeverRemovesNewCopy(t *testing.T) {
	ctx, s := t.Context(), newTest(t)
	r, m := fileMessage(t, 1, []byte("content"))
	save(t, s, r)
	download := func() {
		fileOK(t, s.SaveFileManifest(ctx, r.ID, m.Bytes()))
		fileOK(t, s.SaveFileBlock(ctx, r.ID, 0, []byte("content")))
	}
	download()
	_, err := s.db.Exec(`CREATE TRIGGER hold_tombstone BEFORE DELETE ON file_garbage
		BEGIN SELECT RAISE(ABORT, 'cleanup deferred'); END`)
	fileOK(t, err)
	if err := s.ClearFile(ctx, r.ID); !errors.Is(err, ErrCleanupPending) {
		t.Fatal("failed cleanup should be retried", err)
	}
	fileOK(t, s.AllowFile(ctx, r.ID))
	download()
	_, err = s.db.Exec("DROP TRIGGER hold_tombstone")
	fileOK(t, err)
	fileOK(t, s.Cleanup(ctx))
	if got, err := s.FilePart(ctx, r.ID, new(uint32)); err != nil || string(got) != "content" {
		t.Fatalf("replacement lost after cleanup: %v", err)
	}
}

func TestFileCleanupContinuesPastOneFailure(t *testing.T) {
	ctx, s := t.Context(), newTest(t)
	a, first := localFile(t, s, []byte("one"))
	b, second := localFile(t, s, []byte("two"))
	_, err := s.db.Exec(`CREATE TRIGGER busy_first BEFORE DELETE ON file_garbage
		WHEN OLD.token = (SELECT min(token) FROM file_garbage)
		BEGIN SELECT RAISE(ABORT, 'busy'); END`)
	fileOK(t, err)
	del := deletion(4, b)
	if err := s.Save(ctx, deletion(3, a), del); !errors.Is(err, ErrCleanupPending) {
		t.Fatal("expected pending cleanup", err)
	}
	requireMissing(t, s.blockDir(first.token[:]))
	requireMissing(t, s.blockDir(second.token[:]))
	var count int
	fileOK(t, s.db.QueryRow("SELECT count(*) FROM file_garbage").Scan(&count))
	if count != 1 {
		t.Fatalf("left %d tombstones", count)
	}
	checkCleanupID(t, s, del.ID[:])
	if st, err := os.Stat(filepath.Join(s.dir, databaseName+"-wal")); err == nil && st.Size() != 0 || err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("checkpoint skipped: %v %v", st, err)
	}
	_, err = s.db.Exec("DROP TRIGGER busy_first")
	fileOK(t, err)
	fileOK(t, s.Cleanup(ctx))
	checkCleanupID(t, s, nil)
}

func TestFileOrphansAcrossDirectoryPages(t *testing.T) {
	s := newTest(t)
	token := make([]byte, 32)
	dir := s.blockDir(token)
	fileOK(t, prepareDir(dir))
	progress := make([]byte, 40)
	keep := map[string]bool{}
	for i := range uint32(320) {
		name := blockName(i)
		switch i % 5 {
		case 0:
			name = ".block-" + name
		case 1:
			// Renamed but never committed.
		default:
			progress[i/8] |= 1 << (i % 8)
			keep[name] = true
		}
		fileOK(t, os.WriteFile(filepath.Join(dir, name), []byte("ciphertext"), 0o600))
	}
	fileOK(t, s.cleanPartial(t.Context(), token, progress))
	left, err := os.ReadDir(dir)
	fileOK(t, err)
	for _, e := range left {
		if !keep[e.Name()] {
			t.Fatalf("left orphan %s", e.Name())
		}
		delete(keep, e.Name())
	}
	if len(keep) != 0 {
		t.Fatalf("lost %d committed blocks", len(keep))
	}
}

func TestFileStageLockCancellation(t *testing.T) {
	s := newTest(t)
	lock, err := OpenLockFile(filepath.Join(s.dir, "stages.lock"))
	fileOK(t, err)
	defer lock.Close()
	ok, err := tryStageLock(lock, true)
	if err != nil || !ok {
		t.Fatal("failed to pin staging cleanup", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := s.StageFile(ctx, bytes.NewReader([]byte("cancelled")))
		result <- err
	}()
	select {
	case err := <-result:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stage waited on cleanup after cancellation")
	}
}

func TestFileFailedStageFreesSpaceWithoutDatabaseWrite(t *testing.T) {
	s := newTest(t)
	_, err := s.db.Exec(`CREATE TRIGGER block_discard BEFORE INSERT ON file_garbage
		BEGIN SELECT RAISE(ABORT, 'cannot commit'); END`)
	fileOK(t, err)
	_, err = s.StageFile(t.Context(), io.MultiReader(bytes.NewReader(make([]byte, manifest.BlockSize)), iotest.ErrReader(ErrFileSpace)))
	if !IsSpaceError(err) {
		t.Fatal(err)
	}
	if dirs, err := filepath.Glob(filepath.Join(s.dir, "blocks-*")); err != nil || len(dirs) != 0 {
		t.Fatalf("staging data still occupies space: %v, %v", dirs, err)
	}
}

func TestFileCancelWhileWaitingForConnection(t *testing.T) {
	s := newTest(t)
	data := []byte("ready")
	r, m := fileMessage(t, 1, data)
	save(t, s, r)
	fileOK(t, s.SaveFileManifest(t.Context(), r.ID, m.Bytes()))
	token := fileToken(t, s, r.ID)
	conn, err := s.db.Conn(t.Context())
	fileOK(t, err)
	defer conn.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- s.SaveFileBlock(ctx, r.ID, 0, data) }()
	select {
	case err := <-result:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled transfer still waiting for the database")
	}
	requireMissing(t, s.blockDir(token))
}
