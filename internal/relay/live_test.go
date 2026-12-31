package relay

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

func openLease(t *testing.T, x *Exchange) *Lease {
	t.Helper()
	l, err := x.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)
	return l
}

func (l *Lease) copyText(t *testing.T, s string) {
	t.Helper()
	if _, err := l.Copy(time.Now().UnixNano(), Text, []byte(s)); err != nil {
		t.Fatal(err)
	}
}

func TestClipboardOptInAndLifetime(t *testing.T) {
	synctest.Test(t, checkOptIn)
}

func checkOptIn(t *testing.T) {
	var a, b Exchange
	e, f := a.Attach(t.Context()), b.Attach(t.Context())
	if e.Next() != nil || f.Next() != nil {
		t.Fatal("automatic by default")
	}
	left := openLease(t, &a)
	f.Receive(e.Next())
	before := left.since
	left.copyText(t, "one side")
	if e.Next() != nil {
		t.Fatal("sent unilaterally")
	}
	time.Sleep(time.Second) // advance only the virtual clock before the second grant
	right := openLease(t, &b)
	e.Receive(f.Next())
	if _, err := left.Copy(before, Text, []byte("prior copy")); err != nil || e.Next() != nil {
		t.Fatal("sent before grant")
	}
	left.copyText(t, "first")
	old := e.Next()
	if old == nil {
		t.Fatal("missing")
	}
	right.Close()
	f.Receive(old)
	if right.Take() != nil || b.Lookup(right.ID) != nil {
		t.Fatal("delivery after stop")
	}
	right = openLease(t, &b)
	f.Receive(old)
	if right.Take() != nil {
		t.Fatal("old grant accepted")
	}
	e.Receive(f.Next())
	left.copyText(t, "current")
	f.Receive(e.Next())
	right.Close()
	if right.Take() != nil {
		t.Fatal("retained on stop")
	}
	left.copyText(t, "in flight")
	e.Receive(f.Next())
	if e.Next() != nil {
		t.Fatal("queued after withdraw")
	}
	left.Close()
	if _, err := left.Copy(time.Now().UnixNano(), Text, []byte("late")); err != ErrUnavailable {
		t.Fatal(err)
	}
}

func TestClipboardBroadcastNewestNoForward(t *testing.T) {
	var a, b, c Exchange
	l, r, d := openLease(t, &a), openLease(t, &b), openLease(t, &c)
	pair := func(x, y *Exchange) (*Endpoint, *Endpoint) {
		u, v := x.Attach(t.Context()), y.Attach(t.Context())
		u.Receive(v.Next())
		v.Receive(u.Next())
		return u, v
	}
	ab, ba := pair(&a, &b)
	ab2, ba2 := pair(&a, &b)
	ac, ca := pair(&a, &c)
	bc, _ := pair(&b, &c)
	l.copyText(t, "first")
	delayed := ab.Next()
	l.copyText(t, "second")
	l.copyText(t, "third")
	ba.Receive(ab.Next())
	ca.Receive(ac.Next())
	for _, s := range []*Lease{r, d} {
		if v := s.Take(); v == nil || string(v.Data) != "third" || s.Take() != nil {
			t.Fatal("not latest")
		}
	}
	ba2.Receive(ab2.Next())
	ba.Receive(delayed)
	if r.Take() != nil || ba.Next() != nil || bc.Next() != nil {
		t.Fatal("duplicate, stale or forwarded")
	}
	l.copyText(t, "third")
	ba.Receive(ab.Next())
	if r.Take() == nil {
		t.Fatal("identical new copy ignored")
	}
	l.copyText(t, "next")
	delayed = ab.Next()
	r.copyText(t, "local")
	ba.Receive(delayed)
	if r.Take() != nil {
		t.Fatal("older update won")
	}
	ab.Receive(ba.Next())
	if v := l.Take(); v == nil || string(v.Data) != "local" {
		t.Fatal("reverse copy")
	}
	l.copyText(t, "gone")
	ba.Receive(ab.Next())
	ba.Close()
	if r.Take() != nil {
		t.Fatal("retired route delivered")
	}
}

func TestClipboardRetirementAndStaleWrite(t *testing.T) {
	var x Exchange
	ctx, cancel := context.WithCancel(t.Context())
	e := x.Attach(ctx)
	l := openLease(t, &x)
	if _, err := x.Open(t.Context()); err != ErrBusy {
		t.Fatal(err)
	}
	flag := e.Next()
	e.Receive(&pb.Clipboard{Kind: pb.Clipboard_ENABLE, Sequence: 1})
	send := func(stamp uint64, s string) {
		e.Receive(&pb.Clipboard{Kind: pb.Clipboard_COPY_TEXT, Sequence: stamp, Target: flag.Sequence, Event: 1, Data: []byte(s)})
	}
	send(^uint64(0), "future")
	send(1, "first")
	send(2, "second")
	if v := l.Take(); v == nil || string(v.Data) != "second" {
		t.Fatal("latest not delivered")
	}
	send(3, "revoked")
	cancel()
	if l.Take() != nil {
		t.Fatal("canceled route")
	}
	l.copyText(t, "offline")
	if e.Next() != nil {
		t.Fatal("wrote to revoked route")
	}
}

func TestClipboardAlternatePath(t *testing.T) {
	for _, duplicateFirst := range []bool{false, true} {
		var a, b Exchange
		left, right := openLease(t, &a), openLease(t, &b)
		first, second := a.Attach(t.Context()), a.Attach(t.Context())
		p, q := b.Attach(t.Context()), b.Attach(t.Context())
		first.Receive(p.Next())
		p.Receive(first.Next())
		second.Receive(q.Next())
		q.Receive(second.Next())
		left.copyText(t, "same event")
		p.Receive(first.Next())
		if duplicateFirst {
			q.Receive(second.Next())
		}
		p.Close()
		if !duplicateFirst {
			q.Receive(second.Next())
		}
		if v := right.Take(); v == nil || string(v.Data) != "same event" || right.Take() != nil {
			t.Fatal("alternate path lost")
		}
	}
}

func TestClipboardWithdrawBeforeCommit(t *testing.T) {
	var x Exchange
	early, live := x.Attach(t.Context()), x.Attach(t.Context())
	for _, e := range []*Endpoint{early, live} {
		e.Receive(&pb.Clipboard{Kind: pb.Clipboard_ENABLE, Sequence: 1})
	}
	l := openLease(t, &x)
	earlyGrant, liveGrant := early.Next(), live.Next()
	live.since = l.since - 2
	prior := func() {
		t.Helper()
		if serial, err := l.Copy(l.since-1, Text, []byte("prior")); err != ErrInvalid || serial != 0 {
			t.Fatal("pre-enable sample was accepted")
		}
	}
	update := func(e *Endpoint, g *pb.Clipboard, at time.Time, data string) {
		e.Receive(&pb.Clipboard{Kind: pb.Clipboard_COPY_TEXT, Target: g.Sequence, Event: 7, Sequence: uint64(at.UnixNano()), Data: []byte(data)})
	}
	update(early, earlyGrant, time.Now().Add(45*time.Second), "retired")
	early.Close()
	update(live, liveGrant, time.Now().Add(-5*time.Second), "current")
	prior()
	if v := l.Take(); v == nil || string(v.Data) != "current" || v.Serial != 2 {
		t.Fatal("lost authorized copy")
	}
	l.copyText(t, "send")
	prior()
	if packet := live.Next(); packet == nil || string(packet.Data) != "send" || l.serial != 3 {
		t.Fatal("lost local copy")
	}
}

func TestSlowCopyDoesNotOvertakeNewerPeer(t *testing.T) {
	for _, take := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			var a, b Exchange
			left, right := openLease(t, &a), openLease(t, &b)
			out, in := a.Attach(t.Context()), b.Attach(t.Context())
			out.Receive(in.Next())
			in.Receive(out.Next())
			started := time.Now().UnixNano()
			time.Sleep(time.Millisecond)
			right.copyText(t, "new")
			packet := in.Next()
			// An ahead-of-time peer must not prevent the next local copy.
			packet.Sequence += uint64(20 * time.Second)
			out.Receive(packet)
			var update *Update
			if take {
				update = left.Take()
			}
			time.Sleep(time.Millisecond)
			through, err := left.Copy(started, Text, []byte("late"))
			if err != nil || out.Next() != nil {
				t.Fatal("slow local read replaced a newer peer event", take, err)
			}
			if !take {
				update = left.Take()
			}
			if update == nil || through >= update.Serial || string(update.Data) != "new" {
				t.Fatal("response discarded the new inbound event", take)
			}
			left.copyText(t, "later")
			in.Receive(out.Next())
			if u := right.Take(); u == nil || string(u.Data) != "later" {
				t.Fatal("fast clock suppressed a subsequent local copy", take)
			}
		})
	}
}

func TestDelayedPeerDoesNotOvertakeLocalRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var a, b Exchange
		left, right := openLease(t, &a), openLease(t, &b)
		out, in := a.Attach(t.Context()), b.Attach(t.Context())
		out.Receive(in.Next())
		in.Receive(out.Next())
		right.copyText(t, "old")
		time.Sleep(time.Millisecond)
		started := time.Now().UnixNano()
		time.Sleep(time.Millisecond)
		out.Receive(in.Next())
		if _, err := left.Copy(started, Text, []byte("new")); err != nil || left.Take() != nil {
			t.Fatal("older in-flight event blocked a later copy", err)
		}
		if p := out.Next(); p == nil || string(p.Data) != "new" {
			t.Fatal("missing new event")
		}
	})
}
