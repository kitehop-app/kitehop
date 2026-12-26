package syncer

import (
	"runtime"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/store"
)

// BenchmarkUnchangedInventory measures the local work of an equal-hash round.
func BenchmarkUnchangedInventory(b *testing.B) {
	n := nodes(b, 1)[0]
	for i := range 10 {
		rows := make([]store.Record, 10_000)
		for j := range rows {
			rows[j] = item(b, n.key, logID{byte(i)}, int64(j+1), "history")
		}
		check(b, n.db.Save(b.Context(), rows...))
	}
	recheck := func() ID {
		x, err := n.db.Inventory(b.Context())
		check(b, err)
		_, err = n.db.Missing(b.Context())
		check(b, err)
		return x.Hash
	}
	want := recheck()
	b.ReportAllocs()
	for b.Loop() {
		if recheck() != want {
			b.Fatal("unchanged inventory differs")
		}
	}
}

// BenchmarkInitialSync includes TLS setup and both peers, but not seeding or
// the final history comparison. Sample live heap separately from allocations.
func BenchmarkInitialSync(b *testing.B) {
	b.StopTimer()
	b.ReportAllocs()
	const count = 10_000
	var peak uint64
	for range b.N {
		ns := nodes(b, 2)
		src, dst := ns[0], ns[1]
		log := store.NewLogID()
		var last ID
		for start := 0; start < count; start += 100 {
			rows := make([]store.Record, 100)
			for j := range rows {
				rows[j] = item(b, src.key, log, int64(start+j+1), "A short message for initial synchronization.")
			}
			check(b, src.db.Save(b.Context(), rows...))
			last = rows[len(rows)-1].ID
		}
		runtime.GC()
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		base := mem.HeapAlloc
		deadline := time.Now().Add(2 * time.Minute)
		b.StartTimer()
		stop := connect(b, dst, src)
		for !dst.has(b, last, store.Present) {
			if time.Now().After(deadline) {
				b.Fatal("initial synchronization stalled")
			}
			runtime.ReadMemStats(&mem)
			if mem.HeapAlloc > base {
				peak = max(peak, mem.HeapAlloc-base)
			}
			time.Sleep(5 * time.Millisecond)
		}
		b.StopTimer()
		assertEqual(b, ns, count, count)
		stop()
		src.stop()
		dst.stop()
	}
	b.ReportMetric(float64(peak)/(1<<20), "MiB-peak-heap-delta")
}
