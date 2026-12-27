package node_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/keystore"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/pair"
	"github.com/kitehop-app/kitehop/internal/syncer"
	"github.com/kitehop-app/kitehop/internal/wire"
)

// Only the OS keyring is replaced. Each device keeps its own keyring across
// restarts and uses its own on-disk database and loopback TLS listener.
type keys map[string][]byte

func (k keys) Get(name string) ([]byte, error) {
	if b, ok := k[name]; ok {
		return bytes.Clone(b), nil
	}
	return nil, keystore.ErrNotFound
}
func (k keys) Set(name string, b []byte) error { k[name] = bytes.Clone(b); return nil }
func (k keys) Delete(name string) error        { delete(k, name); return nil }
func (k keys) IsFallback() bool                { return false }

type prompts struct {
	code    chan string
	matched atomic.Bool
	onAdded func()
}

func (p *prompts) ShowCode(code string) { p.code <- code }
func (p *prompts) Input(ctx context.Context) (string, error) {
	select {
	case code := <-p.code:
		return code, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
func (p *prompts) Matched(context.Context) error         { p.matched.Store(true); return nil }
func (p *prompts) Confirm(context.Context) (bool, error) { return p.matched.Load(), nil }
func (p *prompts) Result(out pair.Outcome) {
	if out.Status == pair.Added && p.onAdded != nil {
		p.onAdded()
	}
}

func config(t *testing.T) node.Config {
	return node.Config{Dir: t.TempDir(), Keys: make(keys), Listen: "127.0.0.1:0", NoDiscovery: true,
		PairUI: &prompts{code: make(chan string, 1)}}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func start(t *testing.T, cfg node.Config) *node.Node {
	t.Helper()
	n, err := node.Start(t.Context(), cfg)
	check(t, err)
	t.Cleanup(func() { check(t, n.Stop()) })
	return n
}

func wait(t *testing.T, what string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func device(n *node.Node, id node.ID) link.Device {
	for _, d := range n.Devices() {
		if d.ID == id {
			return d
		}
	}
	return link.Device{}
}

func history(t *testing.T, n *node.Node) []node.Message {
	t.Helper()
	rows, err := n.History(t.Context(), nil, 10)
	check(t, err)
	return rows
}

func TestThreeDevices(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ca, cb, cc := config(t), config(t), config(t)
	a, b, c := start(t, ca), start(t, cb), start(t, cc)
	addr, events := a.Addr(), a.Events()
	group, err := a.CreateGroup(ctx, "A")
	check(t, err)
	if a.Addr() != addr || a.Events() != events {
		t.Fatal("listener or event stream changed on group creation")
	}
	check(t, a.OpenWindow(ctx))
	check(t, b.Join(ctx, addr, "B", ca.PairUI.(*prompts)))
	check(t, b.OpenWindow(ctx))
	check(t, c.Join(ctx, b.Addr(), "C", cb.PairUI.(*prompts)))
	aID, bID, cID := a.ID(), b.ID(), c.ID()
	wait(t, "C's addition to reach A and both sync sessions to open", func() bool {
		return device(a, cID).Current && device(b, aID).Online && device(b, cID).Online
	})

	// C must not see the original push or connect directly to A.
	check(t, c.Stop())
	check(t, b.SetManual(nil))
	id, err := a.SendText(ctx, "from A")
	check(t, err)
	for {
		select {
		case e := <-b.Events():
			if e.Kind == node.MessageChanged && e.Message.Kind == syncer.NewMessage && e.Message.ID == id {
				goto received
			}
		case <-ctx.Done():
			t.Fatal("B did not report the message")
		}
	}
received:
	check(t, a.Stop())
	c = start(t, cc)
	if len(history(t, c)) != 0 {
		t.Fatal("C had a copy before reconnecting to B")
	}
	check(t, c.SetManual([]string{b.Addr()}))
	wait(t, "B to relay A's message to C", func() bool {
		h := history(t, c)
		return len(h) == 1 && h[0].ID == id && h[0].Author == aID && h[0].Item.GetText() == "from A"
	})

	ca.Manual = []string{b.Addr()}
	a = start(t, ca)
	wait(t, "A to reconnect", func() bool { return device(a, bID).Online })
	_, err = c.Delete(ctx, id)
	check(t, err)
	wait(t, "deletion on all devices", func() bool {
		return len(history(t, a))+len(history(t, b))+len(history(t, c)) == 0
	})
	removal, err := a.RemoveDevice(ctx, cID)
	check(t, err)
	wait(t, "A and B to confirm the removal directly", func() bool {
		return device(a, cID).Removed && device(b, cID).Removed &&
			slices.Contains(device(a, bID).Confirmations, removal) && slices.Contains(device(b, aID).Confirmations, removal)
	})
	// C's next dial must get a removal proof rather than a sync session.
	wait(t, "C to learn its removal on reconnect", func() bool { return device(c, cID).Removed })
	if device(b, cID).Online || device(c, bID).Online {
		t.Fatal("revoked session still online")
	}
	if _, err := c.SendText(ctx, "not allowed"); !errors.Is(err, wire.Membership) {
		t.Fatalf("removed writer: %v", err)
	}
	kept, err := a.SendText(ctx, "kept")
	check(t, err)
	wait(t, "remaining members to sync", func() bool {
		h := history(t, b)
		return len(h) == 1 && h[0].ID == kept
	})
	if len(history(t, c)) != 0 {
		t.Fatal("C received a message after removal")
	}
	check(t, a.Stop())
	ca.Manual = nil // prove local persistence without help from B
	a = start(t, ca)
	if got, ok := a.Group(); !ok || got != group || a.ID() != aID {
		t.Fatal("identity or group changed on restart")
	}
	if h := history(t, a); len(h) != 1 || h[0].ID != kept || h[0].Item.GetText() != "kept" {
		t.Fatal("history changed on restart")
	}
	if len(a.Devices()) != 3 || !device(a, aID).Current || device(a, bID).Name != "B" || !device(a, bID).Current ||
		device(a, cID).Name != "C" || !device(a, cID).Removed || !slices.Contains(device(a, cID).Removals, removal) {
		t.Fatal("device list changed on restart")
	}
}

func TestPendingTransitions(t *testing.T) {
	for _, action := range []string{"query", "abandon"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			attempt, interrupt := context.WithCancel(ctx)
			defer interrupt()
			cfg := config(t)
			ui := cfg.PairUI.(*prompts)
			ui.onAdded = interrupt // lose the reply after the durable decision
			a, b := start(t, cfg), start(t, config(t))
			_, err := a.CreateGroup(ctx, "A")
			check(t, err)
			check(t, a.OpenWindow(ctx))
			id, addr := b.ID(), b.Addr()
			if err := b.Join(attempt, a.Addr(), "B", ui); err == nil {
				t.Fatal("expected interrupted response")
			}
			if _, waiting := b.Pending(); !waiting {
				t.Fatal("missing pending result")
			}
			if action == "query" {
				check(t, b.Query(ctx, ui))
				wait(t, "sync after query", func() bool { return device(a, id).Online })
			} else {
				check(t, b.Abandon(ctx))
				if b.ID() == id {
					t.Fatal("abandon kept the old identity")
				}
				g, err := b.CreateGroup(ctx, "fresh")
				check(t, err)
				if g.RootID != b.ID() || !device(b, b.ID()).Current {
					t.Fatal("new group used the old identity")
				}
			}
			if _, waiting := b.Pending(); waiting || b.Addr() != addr {
				t.Fatal("transition lost listener or left pending state")
			}
			_, err = b.SendText(ctx, "ready")
			check(t, err)
		})
	}
}
