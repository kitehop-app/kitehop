package store

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/keystore"
)

// A private test credential directory shared by child processes.
type testKeys struct {
	dir            string
	getErr, setErr error
	sets           int
}

func (k *testKeys) path(name string) string {
	return filepath.Join(k.dir, fmt.Sprintf("%x", sha256.Sum256([]byte(name))))
}

func (k *testKeys) Get(name string) ([]byte, error) {
	if k.getErr != nil {
		return nil, k.getErr
	}
	p, err := os.ReadFile(k.path(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, keystore.ErrNotFound
	}
	return p, err
}

func (k *testKeys) Set(name string, value []byte) error {
	k.sets++
	if k.setErr != nil {
		return k.setErr
	}
	return os.WriteFile(k.path(name), value, 0o600)
}

func (k *testKeys) Delete(name string) error { return os.Remove(k.path(name)) }
func (k *testKeys) IsFallback() bool         { return false }

func openTest(t *testing.T, dir string, keys keystore.Store) *Store {
	t.Helper()
	s, err := Open(t.Context(), dir, keys)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func newTest(t *testing.T) *Store {
	t.Helper()
	return openTest(t, filepath.Join(t.TempDir(), "data"), &testKeys{dir: t.TempDir()})
}

var testLog = [16]byte{1}

func record(logID [16]byte, seq, ms int64, kind Kind, payload []byte) Record {
	hash := sha256.Sum256(payload)
	header := fmt.Appendf(nil, "\xff\x00%x:%d:%d:%d:%x", logID, seq, ms, kind, hash)
	return Record{ID: sha256.Sum256(header), Header: header, Signature: []byte("signature\x00"),
		Payload: payload, PayloadHash: hash, LogID: logID, Seq: seq, Kind: kind,
		Author: [32]byte{logID[0]}, TimeMS: ms, State: Present}
}

func item(seq int64, p string) Record {
	return record(testLog, seq, seq, Item, []byte(p))
}

func deletion(seq int64, target Record) Record {
	r := record([16]byte{2}, seq, seq, Delete, append([]byte("delete\x00"), target.ID[:]...))
	r.DeleteTarget = &target.ID
	return r
}

func absent(r Record) Record {
	r.Payload, r.DeleteTarget, r.State = nil, nil, Missing
	return r
}

func save(t *testing.T, s *Store, records ...Record) {
	t.Helper()
	if err := s.Save(t.Context(), records...); err != nil {
		t.Fatal(err)
	}
}

func checkRecord(t *testing.T, s *Store, r Record, state ContentState) {
	t.Helper()
	if state != Present {
		r = absent(r)
		r.State = state
	}
	got, err := s.Get(t.Context(), r.ID)
	if err != nil || !reflect.DeepEqual(got, r) {
		t.Fatalf("Get %x: want state %d and original bytes, got state %d: %v", r.ID, state, got.State, err)
	}
}

func TestLogsAndPayloadFill(t *testing.T) {
	ctx, s := t.Context(), newTest(t)
	a, b, c := item(1, "first"), item(4, "fork b"), item(4, "fork c")
	if bytes.Compare(b.ID[:], c.ID[:]) > 0 {
		b, c = c, b
	}
	future := record([16]byte{255}, 9, 8, 123, []byte("\xff\x00unknown"))
	dev := record([16]byte{}, 0, 42, DeviceAdd, []byte("device"))
	save(t, s, dev, absent(future), absent(c), b, a, absent(b), a)
	want := []Log{
		{ID: testLog, Positions: []Position{{1, a.ID}, {4, b.ID}, {4, c.ID}}},
		{ID: future.LogID, Positions: []Position{{9, future.ID}}},
	}
	logs, err := s.Logs(ctx)
	if err != nil || !reflect.DeepEqual(logs, want) || !slices.Equal(logs[0].After(1), want[0].Positions[1:]) {
		t.Fatalf("snapshot: %v, %v", logs, err)
	}
	missing, err := s.Missing(ctx)
	ids := [][32]byte{future.ID, c.ID}
	slices.SortFunc(ids, func(a, b [32]byte) int { return bytes.Compare(a[:], b[:]) })
	if err != nil || !slices.Equal(missing, ids) {
		t.Fatalf("missing: %v, %v", missing, err)
	}
	checkRecord(t, s, b, Present)
	checkRecord(t, s, c, Missing)
	bad := c
	bad.Payload, bad.PayloadHash = b.Payload, b.PayloadHash
	if err := s.Save(ctx, bad); !errors.Is(err, ErrInvalidRecord) {
		t.Fatalf("replaced payload hash: %v", err)
	}
	copyC := c
	copyC.Signature = []byte("another signature")
	save(t, s, copyC, future, absent(c))
	checkRecord(t, s, c, Present)
	checkRecord(t, s, future, Present)
	if got, err := s.Missing(ctx); err != nil || len(got) != 0 {
		t.Fatalf("missing after fill: %v, %v", got, err)
	}
	if got, err := s.Logs(ctx); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("fill changed the snapshot: %v, %v", got, err)
	}
	if got, err := s.Devices(ctx); err != nil || !reflect.DeepEqual(got, []Record{dev}) {
		t.Fatalf("device records: %v, %v", got, err)
	}
	var tail []Record
	err = s.After(ctx, testLog, 1, func(r Record) error {
		tail = append(tail, r)
		if r.ID == b.ID {
			save(t, s, deletion(10, c))
		}
		return nil
	})
	deleted := absent(c)
	deleted.State = Deleted
	if err != nil || !reflect.DeepEqual(tail, []Record{b, deleted}) {
		t.Fatalf("tail returned stale content or wrong order: %v, %v", tail, err)
	}
}

func TestDevicesQueryPlan(t *testing.T) {
	s := newTest(t)
	var id, parent, unused int
	var detail string
	if err := s.db.QueryRow("EXPLAIN QUERY PLAN "+selectDevices).Scan(&id, &parent, &unused, &detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, "device_records") {
		t.Fatalf("expected a scan of the device index: %s", detail)
	}
}

func TestDeleteTargetMetadata(t *testing.T) {
	s := newTest(t)
	a, b := item(1, "first"), item(2, "second")
	da, db := deletion(1, a), deletion(2, b)
	save(t, s, da, absent(db))
	checkRecord(t, s, db, Missing)
	save(t, s, db)
	for _, deletion := range []Record{da, db} {
		var target, object []byte
		if err := s.db.QueryRow("SELECT target_id, payload FROM records WHERE id = ?", deletion.ID[:]).Scan(&target, &object); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(target, deletion.DeleteTarget[:]) || bytes.Contains(object, deletion.Payload) {
			t.Fatal("expected a plaintext target ID and an encrypted payload")
		}
		checkRecord(t, s, deletion, Present)
	}
	save(t, s, a, b)
	checkRecord(t, s, a, Deleted)
	checkRecord(t, s, b, Deleted)
}

func TestPermanentDeletion(t *testing.T) {
	ctx := t.Context()
	dir, keys := filepath.Join(t.TempDir(), "data"), &testKeys{dir: t.TempDir()}
	s := openTest(t, dir, keys)
	a, b, c := item(1, "early"), item(2, "late"), item(3, "absent")
	da, db, dc := deletion(1, a), deletion(2, b), deletion(3, c)
	save(t, s, a, absent(da), db, absent(c), dc)
	checkRecord(t, s, a, Present)
	checkRecord(t, s, da, Missing)
	save(t, s, da)
	checkRecord(t, s, a, Deleted)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, dir, keys)
	save(t, s, b, a, absent(a), absent(b), c, da, db)
	for _, r := range []Record{a, b, c} {
		checkRecord(t, s, r, Deleted)
		bad := r
		bad.Payload = []byte("wrong hash")
		if err := s.Save(ctx, bad); !errors.Is(err, ErrInvalidRecord) {
			t.Fatalf("invalid late payload: %v", err)
		}
	}
	if ids, err := s.Missing(ctx); err != nil || len(ids) != 0 {
		t.Fatalf("deleted target requested: %v, %v", ids, err)
	}
	dev := record([16]byte{}, 0, 0, DeviceRemove, []byte("device"))
	future := record(testLog, 4, 4, 5, []byte("unknown"))
	save(t, s, deletion(4, da), deletion(5, dev), dev, future, deletion(6, future))
	for _, r := range []Record{da, db, dc, dev, future} {
		checkRecord(t, s, r, Present)
	}
	if page, err := s.History(ctx, nil, 10, nil); err != nil || len(page) != 0 {
		t.Fatalf("unexpected history: %v, %v", page, err)
	}
}

func TestHistory(t *testing.T) {
	ctx, s := t.Context(), newTest(t)
	a := record(testLog, 1, math.MinInt64, Item, []byte("a"))
	b, c := item(2, "b"), item(2, "c")
	if bytes.Compare(b.ID[:], c.ID[:]) > 0 {
		b, c = c, b
	}
	d := record(testLog, 3, math.MaxInt64, Item, []byte("d"))
	other := record([16]byte{3}, 1, 0, Item, []byte("other"))
	save(t, s, d, other, c, b, absent(item(1, "missing")), a)
	reachable := func(author [32]byte) bool { return author == a.Author }
	page, err := s.History(ctx, nil, 2, reachable)
	if err != nil || !reflect.DeepEqual(page, []Record{a, b}) {
		t.Fatalf("first page: %v, %v", page, err)
	}
	save(t, s, item(1, "backfill"), deletion(5, b))
	page, err = s.History(ctx, &Cursor{b.TimeMS, b.ID}, 2, reachable)
	if err != nil || !reflect.DeepEqual(page, []Record{c, d}) {
		t.Fatalf("second page: %v, %v", page, err)
	}
	if page, err := s.History(ctx, &Cursor{d.TimeMS, d.ID}, 1, nil); err != nil || len(page) != 0 {
		t.Fatalf("end of history: %v, %v", page, err)
	}
}

func TestAtomicBatch(t *testing.T) {
	ctx, s := t.Context(), newTest(t)
	a, b := item(1, "one"), item(2, "two")
	save(t, s, a)
	dev := record([16]byte{}, 0, 42, DeviceAdd, []byte("device"))
	badID := b
	badID.ID[0] ^= 1
	for _, bad := range []Record{badID, absent(dev), item(0, "seq"), item(2, ""), record(testLog, 1, 0, 0, nil)} {
		if err := s.Save(ctx, b, deletion(1, a), bad); !errors.Is(err, ErrInvalidRecord) {
			t.Fatalf("invalid batch returned %v", err)
		}
		checkRecord(t, s, a, Present)
		if _, err := s.Get(ctx, b.ID); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("partial batch visible: %v", err)
		}
	}
}

func TestAppend(t *testing.T) {
	ctx, s := t.Context(), newTest(t)
	logID := NewLogID()
	if NewLogID() == logID {
		t.Fatal("repeated log ID")
	}
	if !canAdvance(600000, 0) || canAdvance(600001, 0) || !canAdvance(math.MaxInt64, math.MaxInt64-1) || canAdvance(math.MaxInt64, math.MinInt64) {
		t.Fatal("clock skew comparison")
	}
	seen := time.Now().UnixMilli() + 300000
	save(t, s, record(testLog, 1, seen, Item, []byte("accepted")), record(testLog, 2, math.MaxInt64, Item, []byte("ignored by clock")))
	stop := errors.New("signing failed")
	if _, err := s.Append(ctx, logID, func(int64, int64) (Record, error) { return Record{}, stop }); !errors.Is(err, stop) {
		t.Fatalf("build error: %v", err)
	}
	var first Record
	for i := int64(1); i <= 2; i++ {
		id, err := s.Append(ctx, logID, func(seq, ms int64) (Record, error) {
			if seq != i || ms != seen+i {
				t.Fatalf("got (%d, %d), want (%d, %d)", seq, ms, i, seen+i)
			}
			if i == 1 {
				first = record(logID, seq, ms, Item, []byte("local"))
				return first, nil
			}
			r := record(logID, seq, ms, Delete, first.ID[:])
			r.DeleteTarget = &first.ID
			return r, nil
		})
		if err != nil || id == [32]byte{} {
			t.Fatalf("append: %x, %v", id, err)
		}
	}
	checkRecord(t, s, first, Deleted)
	save(t, s, record(logID, math.MaxInt64, 0, Item, []byte("last")))
	if _, err := s.Append(ctx, logID, nil); !errors.Is(err, ErrSeqExhausted) {
		t.Fatalf("sequence overflow: %v", err)
	}
}
