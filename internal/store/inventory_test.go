package store

import (
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kitehop-app/kitehop/internal/logset"
)

func TestInventoryFenceAndCache(t *testing.T) {
	ctx := t.Context()
	dir, keys := filepath.Join(t.TempDir(), "data"), &testKeys{dir: t.TempDir()}
	s, other := openTest(t, dir, keys), openTest(t, dir, keys)
	snapshot := func() Inventory {
		t.Helper()
		x, err := s.Inventory(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	check := func(x Inventory, records ...Record) {
		t.Helper()
		rows := make(map[[16]byte][]logset.Row)
		for _, r := range records {
			rows[r.LogID] = append(rows[r.LogID], logset.Row{Seq: r.Seq, RecordID: r.ID})
		}
		want := make(map[[16]byte]logset.Summary)
		for id, list := range rows {
			summary, ids := logset.Summarize(list)
			want[id] = summary
			log, err := x.Log(ctx, id)
			if err != nil || log.ID != id || len(log.Positions) != len(ids) {
				t.Fatalf("log %x: %+v, %v", id, log, err)
			}
			for i, pos := range log.Positions {
				if pos.ID != ids[i] {
					t.Fatalf("log %x position %d: %x, want %x", id, i, pos.ID, ids[i])
				}
			}
		}
		if !maps.Equal(x.Summaries(), want) || x.Hash != logset.InventoryHash(want) {
			t.Fatalf("inventory %v, want %v", x.Summaries(), want)
		}
	}
	check(snapshot())
	a, b, c := item(1, "one"), item(3, "three"), item(3, "fork")
	zero := record([16]byte{}, 1, 5, 99, []byte("unknown"))
	save(t, s, b, zero, absent(a), c)
	first := snapshot()
	check(first, a, b, c, zero)
	clear(first.Summaries())
	save(t, s, a, c)
	if filled := snapshot(); filled.through != first.through || filled.Hash != first.Hash {
		t.Fatal("payload fill or duplicate invalidated the inventory")
	}
	middle, fork := item(2, "two"), item(1, "another one")
	del := deletion(1, a)
	save(t, other, middle, fork, del)
	check(snapshot(), zero, a, b, c, middle, fork, del)
	check(first, a, b, c, zero)
	if log, err := first.Log(ctx, del.LogID); err != nil || len(log.Positions) != 0 {
		t.Fatal("new log entered old snapshot", err)
	}
	checkRecord(t, s, a, Deleted)
}

func TestWarmInventoryAllocations(t *testing.T) {
	s := newTest(t)
	batch := make([]Record, 256)
	for i := range batch {
		batch[i] = item(int64(i+1), "message")
	}
	slices.Reverse(batch)
	save(t, s, batch...)
	allocs := testing.AllocsPerRun(5, func() {
		x, err := s.Inventory(t.Context())
		if err != nil || x.Hash == [32]byte{} {
			t.Fatal("inventory", err)
		}
	})
	if allocs > 100 {
		t.Fatalf("warm lookup allocated %.0f objects for %d headers", allocs, len(batch))
	}
}
