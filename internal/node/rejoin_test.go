package node_test

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/pair"
)

type recoveryUI struct {
	*prompts
	out    pair.Outcome
	refuse bool
}

func (u *recoveryUI) Result(out pair.Outcome) { u.out = out }
func (u *recoveryUI) Confirm(ctx context.Context) (bool, error) {
	if u.refuse {
		return false, nil
	}
	return u.prompts.Confirm(ctx)
}

type chat struct {
	host, device       *node.Node
	hostCfg, deviceCfg node.Config
}

func newChat(t *testing.T) chat {
	t.Helper()
	a, b := config(t), config(t)
	host, device := start(t, a), start(t, b)
	_, err := host.CreateGroup(t.Context(), "Desk")
	check(t, err)
	check(t, host.OpenWindow(t.Context()))
	check(t, device.Join(t.Context(), host.Addr(), "Phone", a.PairUI.(*prompts)))
	wait(t, "initial connection", func() bool { return deviceOnline(host, device) })
	return chat{host, device, a, b}
}

func deviceOnline(a, b *node.Node) bool { return device(a, b.ID()).Online && device(b, a.ID()).Online }

func (c chat) revoke(t *testing.T) {
	t.Helper()
	_, err := c.host.RemoveDevice(t.Context(), c.device.ID())
	check(t, err)
	wait(t, "revocation", func() bool { return device(c.device, c.device.ID()).Removed })
}

func (c chat) window(t *testing.T) *recoveryUI {
	t.Helper()
	c.host.CloseWindow()
	ui := &recoveryUI{prompts: c.hostCfg.PairUI.(*prompts)}
	ui.matched.Store(false)
	check(t, c.host.OpenWindow(t.Context()))
	return ui
}

func archived(t *testing.T, n *node.Node) []node.Message {
	t.Helper()
	var messages []node.Message
	check(t, n.ArchivedHistory(t.Context(), func(m node.Message) error { messages = append(messages, m); return nil }))
	return messages
}

func TestRejoinIsScopedToOneConversation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	a, b, c := newChat(t), newChat(t), newChat(t)
	active := b.device
	old, addr := active.ID(), active.Addr()
	original := active.Bind(ctx)
	if active.RejoinToken() != "" {
		t.Fatal("token for current member")
	}
	if err := active.Rejoin(ctx, b.host.Addr(), "Phone", &recoveryUI{}); !errors.Is(err, home.ErrState) {
		t.Fatalf("active member offered recovery: %v", err)
	}
	b.revoke(t)
	firstToken := active.RejoinToken()
	if firstToken == "" {
		t.Fatal("no confirmation token")
	}
	wrong := a.window(t)
	if err := active.Rejoin(ctx, a.host.Addr(), "Phone", wrong); !errors.Is(err, node.ErrRejoinPeer) || len(wrong.code) > 0 {
		t.Fatalf("accepted different conversation: %v", err)
	}
	if len(a.host.Devices()) != 2 {
		t.Fatal("wrong destination admitted an identity")
	}
	if active.RejoinToken() == firstToken {
		t.Fatal("attempt reused confirmation token")
	}
	ui := b.window(t)
	ui.refuse = true
	if err := active.Rejoin(ctx, b.host.Addr(), "Phone", ui); err == nil || ui.out.Status == pair.Joined {
		t.Fatal("accepted refusal")
	}
	if active.ID() != old || active.Addr() != addr || active.RejoinPending() || len(archived(t, active)) != 0 {
		t.Fatal("refusal changed local state")
	}

	// Keep two independent histories live through the switch. Both sides
	// intentionally have the same human-readable names in all three.
	left, right := a.device.ID(), c.device.ID()
	laddr, raddr := a.device.Addr(), c.device.Addr()
	leftRequest, rightRequest := a.device.Bind(ctx), c.device.Bind(ctx)
	_, err := a.host.SendText(ctx, "left")
	check(t, err)
	_, err = c.host.SendText(ctx, "right")
	check(t, err)
	ui = b.window(t)
	check(t, active.Rejoin(ctx, b.host.Addr(), "Phone", ui))
	if ui.out.Status != pair.Joined || ui.out.Name != "Desk" || active.ID() == old || active.Addr() != addr || active.RejoinPending() {
		t.Fatalf("unexpected replacement: %+v", ui.out)
	}
	wait(t, "new connection", func() bool { return deviceOnline(b.host, active) })
	if active.RejoinToken() != "" {
		t.Fatal("token remains after recovery")
	}
	select {
	case <-active.Changed(original):
	default:
		t.Fatal("active request was not retired")
	}
	if err := active.ArchivedHistory(original, func(node.Message) error { return nil }); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("stale access to empty archive: %v", err)
	}
	if _, err := active.SendText(original, "stale"); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("stale write: %v", err)
	}
	if _, err := active.History(original, nil, 1); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("stale read: %v", err)
	}
	if err := active.Connect(original, a.host.Addr()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("stale address: %v", err)
	}
	if _, err := a.device.SendText(leftRequest, "left reply"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.device.SendText(rightRequest, "right reply"); err != nil {
		t.Fatal(err)
	}
	if _, err := active.SendText(ctx, "middle"); err != nil {
		t.Fatal(err)
	}
	wait(t, "three independent histories", func() bool {
		return len(history(t, a.host)) == 2 && len(history(t, c.host)) == 2 && len(history(t, b.host)) == 1
	})
	if a.device.ID() != left || a.device.Addr() != laddr || c.device.ID() != right || c.device.Addr() != raddr ||
		!deviceOnline(a.host, a.device) || !deviceOnline(c.host, c.device) {
		t.Fatal("another conversation changed")
	}
	for _, side := range []struct {
		n    *node.Node
		text string
	}{{a.device, "left"}, {b.device, "middle"}, {c.device, "right"}} {
		for _, m := range history(t, side.n) {
			if got := m.Item.GetText(); got != side.text && got != side.text+" reply" {
				t.Fatalf("crossed histories: %s", got)
			}
		}
	}
}

func TestRejoinLostResponse(t *testing.T) {
	for _, abandon := range []bool{false, true} {
		name := "query"
		if abandon {
			name = "abandon"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			c := newChat(t)
			id := c.device.ID()
			c.revoke(t)
			interrupted, stop := context.WithCancel(ctx)
			defer stop()
			ui := c.window(t)
			ui.onAdded = stop
			err := c.device.Rejoin(interrupted, c.host.Addr(), "Phone", ui)
			if err == nil || ui.out.Status != pair.Waiting || !c.device.RejoinPending() || c.device.ID() != id {
				t.Fatalf("lost response: %v %+v", err, ui.out)
			}
			check(t, c.device.Stop())
			c.device = start(t, c.deviceCfg)
			if c.device.ID() != id || !c.device.RejoinPending() || len(archived(t, c.device)) != 0 {
				t.Fatal("restart switched pending identity")
			}
			if err := c.device.Rejoin(ctx, c.host.Addr(), "Phone", ui); !errors.Is(err, home.ErrState) {
				t.Fatal("allowed another handshake")
			}
			if abandon {
				check(t, c.device.AbandonRejoin(ctx))
				check(t, c.device.Stop())
				c.device = start(t, c.deviceCfg)
				if c.device.ID() != id || c.device.RejoinPending() || len(archived(t, c.device)) != 0 {
					t.Fatal("abandon changed old identity")
				}
				return
			}
			check(t, c.device.Rejoin(ctx, "", "Phone", ui))
			if c.device.ID() == id || c.device.RejoinPending() || len(c.host.Devices()) != 3 {
				t.Fatal("query did not activate original candidate")
			}
			wait(t, "recovered", func() bool { return deviceOnline(c.host, c.device) })
		})
	}
}

// D was offline when a third device removed C. A new admission by D must
// not restore C's old key, even if D still considers that key active.
func TestRejoinWithOfflineSponsor(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	c := newChat(t)
	thirdCfg := config(t)
	third := start(t, thirdCfg)
	check(t, c.host.OpenWindow(ctx))
	check(t, third.Join(ctx, c.host.Addr(), "Other", c.hostCfg.PairUI.(*prompts)))
	old := c.device.ID()
	wait(t, "all members", func() bool { return device(c.device, third.ID()).Current && device(third, old).Current })
	check(t, c.host.Stop())
	check(t, c.device.SetManual([]string{third.Addr()}))
	wait(t, "other path", func() bool { return deviceOnline(c.device, third) })
	_, err := third.RemoveDevice(ctx, old)
	check(t, err)
	wait(t, "removal by third device", func() bool { return device(c.device, old).Removed })
	check(t, third.Stop())
	c.host = start(t, c.hostCfg)
	if !device(c.host, old).Current {
		t.Fatal("offline sponsor already knew removal")
	}
	ui := c.window(t)
	check(t, c.device.Rejoin(ctx, c.host.Addr(), "Phone", ui))
	wait(t, "sponsor learns revocation", func() bool { return device(c.host, old).Removed && deviceOnline(c.device, c.host) })
	if !device(c.device, old).Removed {
		t.Fatal("revoked identity restored")
	}
}

// Fail only the local publication check, after the host has admitted a new
// key. Admission must be resumable without a second pairing window.
type unavailableKeys struct {
	keys
	refuse atomic.Bool
}

func (k *unavailableKeys) Get(name string) ([]byte, error) {
	if k.refuse.Load() {
		return nil, home.ErrKey
	}
	return k.keys.Get(name)
}

func TestRejoinInterruptedPublication(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	a, b := config(t), config(t)
	vault := &unavailableKeys{keys: make(keys)}
	b.Keys = vault
	c := chat{start(t, a), start(t, b), a, b}
	_, err := c.host.CreateGroup(ctx, "Desk")
	check(t, err)
	check(t, c.host.OpenWindow(ctx))
	check(t, c.device.Join(ctx, c.host.Addr(), "Phone", a.PairUI.(*prompts)))
	_, err = c.host.SendText(ctx, "local history")
	check(t, err)
	wait(t, "initial message", func() bool { return len(history(t, c.device)) == 1 })
	oldID := c.device.ID()
	c.revoke(t)
	ui := c.window(t)
	ui.onAdded = func() { vault.refuse.Store(true) }
	err = c.device.Rejoin(ctx, c.host.Addr(), "Phone", ui)
	vault.refuse.Store(false)
	if !errors.Is(err, home.ErrKey) || ui.out.Status != pair.Waiting || !c.device.RejoinPending() || c.device.ID() != oldID {
		t.Fatalf("interrupted publication: %v %+v", err, ui.out)
	}
	if len(history(t, c.device)) != 1 || len(archived(t, c.device)) != 0 {
		t.Fatal("failure archived existing history")
	}
	check(t, c.device.Stop())
	c.device = start(t, b)
	if !c.device.RejoinPending() || c.device.ID() != oldID {
		t.Fatal("startup changed identity")
	}
	check(t, c.device.Rejoin(ctx, "", "Phone", ui))
	if ui.out.Status != pair.Joined || len(c.host.Devices()) != 3 || c.device.ID() == oldID {
		t.Fatal("wrong replacement")
	}
	wait(t, "resume dials original peer", func() bool { return deviceOnline(c.device, c.host) })
	if got := archived(t, c.device); len(got) != 1 || got[0].Item.GetText() != "local history" {
		t.Fatal("missing local history")
	}

	// Stop must cancel the reader, but cannot return until even a blocked
	// visitor has finished using the archived database.
	bound := c.device.Bind(ctx)
	entered, release := make(chan struct{}), make(chan struct{})
	read, stopped := make(chan error, 1), make(chan error, 1)
	go func() {
		read <- c.device.ArchivedHistory(bound, func(node.Message) error {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
			return nil
		})
	}()
	select {
	case <-entered:
	case err := <-read:
		t.Fatalf("archive did not reach visitor: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	go func() { stopped <- c.device.Stop() }()
	select {
	case <-c.device.Changed(bound):
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-stopped:
		t.Fatal("stopped with open archive visitor")
	case <-time.After(25 * time.Millisecond):
	}
	close(release)
	if err := <-read; !errors.Is(err, context.Canceled) && !errors.Is(err, net.ErrClosed) {
		t.Fatalf("read after stop: %v", err)
	}
	check(t, <-stopped)
}
