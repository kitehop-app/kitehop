package core

import (
	"context"
	"errors"
	"net"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/pair"
	"github.com/kitehop-app/kitehop/internal/wire"
)

func stalled(t *testing.T) *net.TCPListener {
	t.Helper()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	check(t, err)
	t.Cleanup(func() { l.Close() })
	check(t, l.SetDeadline(time.Now().Add(8*time.Second)))
	return l
}

func TestNearbyRefreshDuringDial(t *testing.T) {
	d := phone(t, t.TempDir(), &vault{})
	h := oldDevice(t, nil)
	stale := stalled(t)
	addr := stale.Addr().String()
	if d.JoinNearby(" ") != errInput || d.Join("", "Phone") != errInvalidState {
		t.Fatal("ambiguous discovery request")
	}
	check(t, d.JoinNearby("Phone"))
	if snapshot(t, d).Step != "searching" || d.JoinNearby("Other") != errBusy || d.Join(h.Addr(), "Phone") != errBusy {
		t.Fatal("search did not own pairing")
	}
	check(t, d.SetPeers(addr))
	conn, err := stale.Accept()
	check(t, err)
	defer conn.Close()
	// A complete replacement arrives while TLS is awaiting its first reply.
	// Only the newest snapshot is valid, and it still lists the first address.
	check(t, d.SetPeers(""))
	check(t, d.SetPeers(addr+"\n"+h.Addr()))
	redialed := make(chan bool, 1)
	go func() {
		extra, err := stale.Accept()
		if err == nil {
			extra.Close()
		}
		redialed <- err == nil
	}()
	check(t, conn.Close())
	code := wait(t, d, func(v view) bool { return v.Step == "code" })
	// Stop counting before sync starts its own independent connections.
	check(t, stale.Close())
	if <-redialed {
		t.Fatal("repeated a failed discovery candidate")
	}
	if len(code.Code) != 6 || code.Token != "" || d.Confirm("", true) == nil {
		t.Fatal("discovery bypassed confirmation")
	}
	h.digits <- code.Code
	confirm := wait(t, d, func(v view) bool { return v.Step == "confirm" })
	if confirm.Code != code.Code || confirm.Token == "" || d.Confirm("stale", true) == nil {
		t.Fatal("confirmation not bound to visible code")
	}
	check(t, d.Confirm(confirm.Token, true))
	wait(t, d, func(v view) bool { return v.Step == "joined" && v.Online == 1 })
	if len(h.Devices()) != 2 || d.JoinNearby("Again") != errUnavailable {
		t.Fatal("unexpected membership after nearby join")
	}
}

func TestNearbySkipsStalledHandshake(t *testing.T) {
	d := phone(t, t.TempDir(), &vault{})
	stale := stalled(t)
	h := oldDevice(t, nil)
	check(t, d.SetPeers(stale.Addr().String()+"\n"+h.Addr()))
	check(t, d.JoinNearby("Phone"))
	conn, err := stale.Accept()
	check(t, err)
	defer conn.Close()
	wait(t, d, func(v view) bool { return v.Step == "code" })
	d.Cancel()
	wait(t, d, func(v view) bool { return v.Step == "failed" && v.Error == "canceled" })
}

func TestNearbyNeverSwitchesAfterCode(t *testing.T) {
	for _, cancel := range []bool{true, false} {
		mode := "connection lost"
		if cancel {
			mode = "canceled"
		}
		t.Run(mode, func(t *testing.T) {
			d := phone(t, t.TempDir(), &vault{})
			first, second := oldDevice(t, nil), oldDevice(t, nil)
			check(t, d.SetPeers(first.Addr()+"\n"+second.Addr()))
			if snapshot(t, d).Step != "idle" {
				t.Fatal("discovery initiated pairing")
			}
			check(t, d.JoinNearby("Phone"))
			wait(t, d, func(v view) bool { return v.Step == "code" })
			check(t, d.SetPeers(second.Addr()))
			if cancel {
				d.Cancel()
			} else {
				first.CloseWindow()
			}
			v := wait(t, d, func(v view) bool { return v.Step == "failed" })
			if v.Pending || v.Grouped || v.Token != "" || v.Code != "" || cancel && v.Error != "canceled" {
				t.Fatal("lost the end of the original attempt")
			}
			// The second address can only be used by a fresh user action.
			check(t, d.JoinNearby("Phone"))
			v = wait(t, d, func(v view) bool { return v.Step == "code" })
			second.digits <- v.Code
			confirm := wait(t, d, func(v view) bool { return v.Step == "confirm" })
			check(t, d.Confirm(confirm.Token, false))
			wait(t, d, func(v view) bool { return v.Step == "failed" && v.Error == "canceled" })
			if len(first.Devices()) != 1 || len(second.Devices()) != 1 {
				t.Fatal("rejected pairing committed")
			}
		})
	}
}

func TestNearbyPendingStaysWithOriginalDevice(t *testing.T) {
	dir, keys := t.TempDir(), &vault{}
	d := phone(t, dir, keys)
	first, other := oldDevice(t, d.Cancel), oldDevice(t, nil)
	check(t, d.SetPeers(first.Addr()+"\n"+other.Addr()))
	check(t, d.JoinNearby("Phone"))
	code := wait(t, d, func(v view) bool { return v.Step == "code" })
	first.digits <- code.Code
	confirm := wait(t, d, func(v view) bool { return v.Step == "confirm" })
	check(t, d.Confirm(confirm.Token, true))
	wait(t, d, func(v view) bool { return v.Pending && v.Step == "waiting" })
	check(t, d.Close())
	next := phone(t, dir, keys)
	check(t, next.SetPeers(other.Addr()))
	if next.JoinNearby("Phone") != errInvalidState {
		t.Fatal("nearby search replaced a pending decision")
	}
	check(t, next.Join("", ""))
	wait(t, next, func(v view) bool { return v.Step == "joined" && v.Online == 1 })
	if len(first.Devices()) != 2 || len(other.Devices()) != 1 {
		t.Fatal("queried another device")
	}
}

func TestNearbyTimeoutAndClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &attempt{ctx: t.Context(), device: &Device{}, refresh: make(chan struct{}, 1)}
		if !errors.Is(a.search("Phone", nil), context.DeadlineExceeded) {
			t.Fatal("empty search did not expire")
		}
	})
	d := phone(t, t.TempDir(), &vault{})
	check(t, d.JoinNearby("Phone"))
	d.Cancel()
	wait(t, d, func(v view) bool { return v.Step == "failed" && v.Error == "canceled" })
	slow := stalled(t)
	check(t, d.SetPeers(slow.Addr().String()))
	check(t, d.JoinNearby("Phone"))
	conn, err := slow.Accept()
	check(t, err)
	defer conn.Close()
	done := make(chan error, 1)
	go func() { done <- d.Close() }()
	select {
	case err := <-done:
		check(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("close waited for stalled handshake")
	}
	if d.JoinNearby("Phone") != errClosed {
		t.Fatal("join while closed")
	}
}

// Run the real search loop with a controlled Join callback at the exact
// points that are hard to schedule on an actual TLS connection.
func searchFixture(t *testing.T) *attempt {
	d := &Device{ctx: t.Context(), state: progress{Step: "searching"}, peers: []string{"first", "second", "third"}}
	ctx, cancel := context.WithCancel(d.ctx)
	t.Cleanup(cancel)
	a := &attempt{ctx: ctx, cancel: cancel, device: d, refresh: make(chan struct{}, 1)}
	d.active = a
	return a
}

func TestNearbyCodeBoundary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := searchFixture(t)
		calls := 0
		err := a.search("Phone", func(ctx context.Context, addr, _ string, ui pair.NewUI) error {
			calls++
			switch addr {
			case "first":
				<-ctx.Done()
				ui.ShowCode("late")
				ui.Result(pair.Outcome{Status: pair.Interrupted})
				if a.device.state.Step != "searching" || a.device.state.Code != "" {
					t.Fatal("undisplayed digits stopped search")
				}
				return ctx.Err()
			case "second":
				ui.ShowCode("current")
				// Neither the single dial nor the overall search deadline
				// may interrupt the human confirmation after digits appear.
				time.Sleep(31 * time.Second)
				if ctx.Err() != nil || a.device.state.Code != "current" {
					t.Fatal("lost active code")
				}
				ui.Result(pair.Outcome{Status: pair.Interrupted})
				return wire.PairFailed
			default:
				t.Fatal("retried after publishing digits")
				return nil
			}
		})
		if calls != 2 || !errors.Is(err, wire.PairFailed) {
			t.Fatal("wrong stopping point", calls, err)
		}
	})
}

func TestNearbyDialErrorPrecedence(t *testing.T) {
	for _, want := range []error{context.Canceled, home.ErrKey, home.ErrState, home.ErrBusy, errStorage, pair.ErrDuplicate} {
		synctest.Test(t, func(t *testing.T) {
			a := searchFixture(t)
			calls := 0
			err := a.search("Phone", func(ctx context.Context, _, _ string, ui pair.NewUI) error {
				calls++
				<-ctx.Done()
				if want == context.Canceled {
					a.device.Cancel()
					return context.DeadlineExceeded
				}
				return want
			})
			if calls != 1 || !errors.Is(err, want) {
				t.Fatalf("calls=%d, got %v, want %v", calls, err, want)
			}
		})
	}
}

func TestNearbyCandidateOutcomeAndBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := searchFixture(t)
		err := a.search("Phone", func(ctx context.Context, addr, _ string, ui pair.NewUI) error {
			switch addr {
			case "first":
				// Only a query should report this before any code. Even
				// unexpected candidate-local outcomes must not carry over.
				ui.Result(pair.Outcome{Status: pair.NotCommitted})
			case "second":
				if a.result != 0 || a.device.state.Step != "searching" {
					t.Fatal("prior outcome carried over")
				}
				ui.Result(pair.Outcome{Status: pair.Waiting})
			default:
				t.Fatal("retried a pending enrollment")
			}
			return wire.PairFailed
		})
		if !errors.Is(err, wire.PairFailed) || a.result != pair.Waiting {
			t.Fatal("lost pending outcome", err)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		a := searchFixture(t)
		a.device.peers = nil
		for i := range wire.MaxCandidates {
			a.device.peers = append(a.device.peers, strconv.Itoa(i))
		}
		start := time.Now()
		calls := 0
		err := a.search("Phone", func(context.Context, string, string, pair.NewUI) error { calls++; return wire.Busy })
		if calls != wire.MaxCandidates || time.Since(start) != 0 || !errors.Is(err, errUnavailable) {
			t.Fatal("exhausted search kept waiting", calls, err)
		}
	})
}
