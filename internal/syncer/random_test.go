package syncer

import (
	"context"
	"crypto/sha256"
	"fmt"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/store"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

// Observe the real stream before adding alternate routes. Final equality
// alone cannot distinguish a missing tail from a later ID-based repair.
func exercisePaths(t *testing.T, rng *rand.Rand, a, b *node) int {
	ctx := t.Context()
	// Identical inventories and no live writes: the only source of these
	// fills is an independent content request.
	contentLog := store.NewLogID()
	missing := make(map[ID]bool)
	for i := range 1 + rng.Intn(3) {
		full := item(t, b.key, contentLog, int64(i+1), "content only")
		header := full
		header.Payload = nil
		check(t, a.db.Save(ctx, header))
		check(t, b.db.Save(ctx, full))
		missing[full.ID] = true
	}
	stop := connect(t, a, b)
	fills := 0
	deadline := time.After(5 * time.Second)
	for len(missing) > 0 {
		select {
		case e := <-a.Events():
			if e.Kind != PayloadAdded || !missing[e.ID] {
				t.Fatalf("unexpected payload event: %+v", e)
			}
			delete(missing, e.ID)
			fills++
		case <-deadline:
			t.Fatalf("missing %d payload fills", len(missing))
		}
	}
	stop()

	log := store.NewLogID()
	left, right := item(t, a.key, log, 1, "left"), item(t, b.key, log, 1, "right")
	check(t, a.db.Save(ctx, left))
	rows := []store.Record{right}
	gap := int64(3 + rng.Intn(5))
	for i := range 2 + rng.Intn(5) {
		rows = append(rows, item(t, b.key, log, gap+int64(i), "past gap"))
	}
	check(t, b.db.Save(ctx, rows...))
	var tails, repairs int
	for _, phase := range []string{"interrupt", "resume"} {
		if !t.Run(phase, func(t *testing.T) {
			c := dialClient(t, a, b)
			// Forward events one at a time so the disconnect is inside the
			// tail, not a race against a fast loopback connection.
			events := make(chan link.Event)
			session := *c.Session
			session.Events = events
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			p := peer{Session: &session, ctx: ctx, owner: a.Syncer, feed: newFeed()}
			done := make(chan error, 1)
			go func() { defer close(done); done <- p.round() }()
			defer func() { cancel(); <-done }()
			var pending chan link.Event
			var event link.Event
			var ended, ids bool
			next := 1
			input := c.Events
			for {
				select {
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case err := <-done:
					check(t, err)
					if phase != "resume" || !ids || repairs == 0 {
						t.Fatalf("missing fork repair: tails=%d ids=%v repairs=%d", tails, ids, repairs)
					}
					return
				case pending <- event:
					pending, input = nil, c.Events
				case event = <-input:
					pending, input = events, nil
					packet := event.Packet
					switch {
					case packet.GetSignal() == pb.Signal_SIGNAL_END:
						if !ended && next != len(rows) {
							t.Fatalf("tail END after %d records, want %d", next-1, len(rows)-1)
						}
						ended = true
					case packet.GetIds().GetPurpose() == pb.IdPurpose_IDS_LOG:
						ids = true
					case packet.GetRecord() != nil:
						id := sha256.Sum256(packet.GetRecord().Header)
						if !ended {
							if next >= len(rows) || rows[next].ID != id {
								t.Fatal("tail out of order")
							}
							if phase == "interrupt" && next == 2 {
								wait(t, func() bool { return a.has(t, rows[1].ID, store.Present) }, a, b)
								return
							}
							next++
							tails++
						} else if ids && id == right.ID {
							repairs++
						}
					}
				}
			}
		}) {
			t.FailNow()
		}
	}
	t.Logf("tail records=%d, fork repairs=%d, payload fills=%d", tails, repairs, fills)
	return len(rows) + 1 + fills
}

func TestRandomConvergence(t *testing.T) {
	const seed = 609210
	parallel := make(chan struct{}, 4)
	// Keep history across partitions. Each seed runs five independently
	// checked rounds, including a real shutdown and reopen in each round.
	for i := range 40 {
		t.Run(fmt.Sprint(seed+i), func(t *testing.T) {
			t.Parallel()
			parallel <- struct{}{}
			t.Cleanup(func() { <-parallel })
			rng := rand.New(rand.NewSource(int64(seed + i)))
			chain := nodes(t, 3+rng.Intn(3))
			n := len(chain)
			rng.Shuffle(n, func(i, j int) { chain[i], chain[j] = chain[j], chain[i] })
			join := func(a, b *node) func() {
				if rng.Intn(2) == 0 {
					a, b = b, a
				}
				return connect(t, a, b)
			}
			base := exercisePaths(t, rng, chain[0], chain[1])
			links := make([]func(), n-1)
			for _, j := range rng.Perm(n - 1) {
				links[j] = join(chain[j], chain[j+1])
			}
			ready := chain[0].send(t, "ready")
			wait(t, func() bool { return chain[n-1].has(t, ready, store.Present) }, chain...)
			for round := range 5 {
				if rng.Intn(2) == 0 {
					slices.Reverse(chain)
					slices.Reverse(links)
				}
				leaf := chain[n-1]
				links[n-2]()
				offline := leaf.send(t, "offline")
				online := chain[rng.Intn(n-1)].send(t, "online")
				victim := []ID{offline, online}[rng.Intn(2)]
				chain[rng.Intn(n)].delete(t, victim)
				leaf.stop()
				leaf.open(t)
				if rng.Intn(2) == 0 {
					slices.Reverse(chain[:n-1])
					slices.Reverse(links[:n-2])
				}
				links[n-2] = join(chain[n-2], leaf)
				shortcut := join(chain[rng.Intn(n-2)], leaf)
				chain[rng.Intn(n)].send(t, "during reconnection")
				wait(t, func() bool {
					leaf.mu.Lock()
					defer leaf.mu.Unlock()
					return len(leaf.feeds) == 2
				}, chain...)
				total := base + 1 + 4*(round+1)
				for _, peer := range chain {
					wait(t, func() bool {
						logs, err := peer.db.Logs(t.Context())
						check(t, err)
						count := 0
						for _, l := range logs {
							count += len(l.Positions)
						}
						return count == total && peer.has(t, victim, store.Deleted)
					}, chain...)
				}
				assertEqual(t, chain, total, total-2*(round+1))
				shortcut()
			}
		})
	}
}
