package node

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/kitehop-app/kitehop/internal/syncer"
)

func TestOverflowPreservesClockSkew(t *testing.T) {
	for _, skewAt := range []int{0, 1, 3, -1} {
		n := &Node{events: make(chan Event, 3)}
		for i := range 4 {
			n.emit(Event{Kind: MessageChanged, Message: syncer.Event{Kind: syncer.NewMessage, ClockSkew: i == skewAt}})
		}
		if len(n.events) != 1 {
			t.Fatalf("overflow left %d events", len(n.events))
		}
		if got := <-n.Events(); got.Kind != Refresh || got.Message.ClockSkew != (skewAt >= 0) {
			t.Fatalf("skew at %d: %+v", skewAt, got)
		}
	}
}

func TestConcurrentOverflowKeepsRefresh(t *testing.T) {
	n := &Node{events: make(chan Event, 8)}
	n.emit(Event{Kind: MessageChanged, Message: syncer.Event{ClockSkew: true}})
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 64 {
				n.emit(Event{Kind: DevicesChanged})
			}
		})
	}
	wg.Wait()
	if len(n.events) != 1 {
		t.Fatalf("expected one refresh, got %d events", len(n.events))
	}
	if e := <-n.Events(); e.Kind != Refresh || !e.Message.ClockSkew {
		t.Fatalf("lost refresh: %+v", e)
	}
}

func TestStopSuppressesFailures(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	n := &Node{ctx: ctx, events: make(chan Event, 4)}
	err := errors.New("connection failed")
	n.report("peer", err)
	cancel()
	n.report("peer", ctx.Err())
	n.report("peer", errors.Join(err, ctx.Err()))
	if len(n.events) != 1 || (<-n.Events()).Err != err {
		t.Fatal("expected only the failure before shutdown")
	}
}
