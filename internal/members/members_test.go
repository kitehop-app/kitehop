package members

import (
	"encoding/hex"
	"encoding/json"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"testing"
)

// Scan all edges to a fixed point. Check each edge against every removal
// directly, without building an adjacency index or intersecting keep lists.
func reference(root ID, adds []Add, removes []Remove) Result {
	closure := func(allow func(Add) bool) Set {
		seen := Set{root: true}
		for {
			before := len(seen)
			for _, edge := range adds {
				if seen[edge.Author] && allow(edge) {
					seen[edge.Target] = true
				}
			}
			if len(seen) == before {
				return seen
			}
		}
	}

	ever := closure(func(Add) bool { return true })
	removed := make(Set)
	for _, r := range removes {
		if ever[r.Author] {
			removed[r.Target] = true
		}
	}
	reachable := closure(func(edge Add) bool {
		for _, r := range removes {
			if r.Target == edge.Author && ever[r.Author] && !slices.Contains(r.KeepIDs, edge.Target) {
				return false
			}
		}
		return true
	})
	current := maps.Clone(reachable)
	for id := range removed {
		delete(current, id)
	}
	return Result{Ever: ever, Removed: removed, Reachable: reachable, Current: current}
}

func equal(a, b Result) bool {
	return maps.Equal(a.Ever, b.Ever) && maps.Equal(a.Removed, b.Removed) &&
		maps.Equal(a.Reachable, b.Reachable) && maps.Equal(a.Current, b.Current)
}

func duplicateAndShuffle[T any](rng *rand.Rand, records []T) []T {
	n := len(records)
	if n == 0 {
		return records
	}
	for range 1 + rng.IntN(n) {
		records = append(records, records[rng.IntN(n)])
	}
	rng.Shuffle(len(records), func(i, j int) {
		records[i], records[j] = records[j], records[i]
	})
	return records
}

func TestRandomGraphs(t *testing.T) {
	const cases = 100_000
	rng := rand.New(rand.NewPCG(42, 17))
	for i := range cases {
		n := 1 + rng.IntN(10)
		device := func() ID { return ID{31: byte(rng.IntN(n))} }
		root := device()
		adds := []Add{{Author: root, Target: root}}
		for range rng.IntN(3*n + 1) {
			adds = append(adds, Add{Author: device(), Target: device()})
		}
		var removes []Remove
		for range rng.IntN(2*n + 1) {
			// Device n is never added, but can be named by a removal.
			r := Remove{Author: device(), Target: ID{31: byte(rng.IntN(n + 1))}}
			for j := range n + 1 {
				if rng.IntN(2) == 0 {
					r.KeepIDs = append(r.KeepIDs, ID{31: byte(j)})
				}
			}
			removes = append(removes, r)
		}
		want := reference(root, adds, removes)
		if got := Compute(root, adds, removes); !equal(got, want) {
			t.Fatalf("case %d: got %+v, want %+v", i, got, want)
		}
		adds = duplicateAndShuffle(rng, adds)
		removes = duplicateAndShuffle(rng, removes)
		if got := Compute(root, adds, removes); !equal(got, want) {
			t.Fatalf("case %d after redelivery: got %+v, want %+v", i, got, want)
		}
	}
	t.Logf("matched %d random graphs before and after shuffled redelivery", cases)
}

func TestVectors(t *testing.T) {
	data, err := os.ReadFile("../../testdata/vectors/members.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Devices map[string]string
		Cases   []struct {
			Name, Root string
			Adds       []struct{ Author, Target string }
			Removes    []struct {
				Author, Target string
				KeepIDs        []string `json:"keep_ids"`
			}
			Ever, Removed, Reachable, Current []string
		}
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.Cases) == 0 {
		t.Fatal("no membership vectors")
	}
	for _, tc := range vectors.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			id := func(name string) ID {
				b, err := hex.DecodeString(vectors.Devices[name])
				if err != nil || len(b) != len(ID{}) {
					t.Fatalf("invalid device %q", name)
				}
				return ID(b)
			}
			set := func(names []string) Set {
				out := make(Set)
				for _, name := range names {
					out[id(name)] = true
				}
				return out
			}
			var adds []Add
			for _, a := range tc.Adds {
				adds = append(adds, Add{Author: id(a.Author), Target: id(a.Target)})
			}
			var removes []Remove
			for _, r := range tc.Removes {
				rem := Remove{Author: id(r.Author), Target: id(r.Target)}
				for _, name := range r.KeepIDs {
					rem.KeepIDs = append(rem.KeepIDs, id(name))
				}
				removes = append(removes, rem)
			}
			want := Result{Ever: set(tc.Ever), Removed: set(tc.Removed), Reachable: set(tc.Reachable), Current: set(tc.Current)}
			if got := reference(id(tc.Root), adds, removes); !equal(got, want) {
				t.Fatalf("reference: got %+v, want %+v", got, want)
			}
			if got := Compute(id(tc.Root), adds, removes); !equal(got, want) {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}
