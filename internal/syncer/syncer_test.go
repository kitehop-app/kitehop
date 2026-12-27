package syncer

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/keystore"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/logset"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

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

var group = [16]byte{7}

type node struct {
	*Syncer
	key  *record.Key
	root ID
	dir  string
	keys keys
	stop func()
	errs chan error
}

func check(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newKey(t testing.TB) *record.Key {
	t.Helper()
	k, err := record.GenerateKey()
	check(t, err)
	return k
}

func add(t testing.TB, root, k *record.Key) *pb.Record {
	t.Helper()
	r, err := root.NewDeviceAdd(group, 1, k.SPKI(), "test")
	check(t, err)
	return r.Proto()
}

func nodes(t testing.TB, count int) []*node {
	t.Helper()
	all := make([]*node, count)
	dir := t.TempDir()
	var adds []*pb.Record
	for i := range all {
		all[i] = &node{key: newKey(t), keys: make(keys), dir: filepath.Join(dir, fmt.Sprint(i))}
		all[i].root = all[0].key.ID()
		adds = append(adds, add(t, all[0].key, all[i].key))
	}
	for _, n := range all {
		n.open(t)
		check(t, n.Links.ApplyDevices(t.Context(), adds...))
	}
	return all
}

func launch(run func() error) <-chan error {
	done := make(chan error, 1)
	go func() { defer close(done); done <- run() }()
	return done
}

func (n *node) open(t testing.TB) {
	t.Helper()
	ctx := t.Context()
	db, err := store.Open(ctx, n.dir, n.keys)
	check(t, err)
	errs := make(chan error, 32)
	s, err := New(ctx, link.Config{Key: n.key, Store: db, RootID: n.root, GroupID: group,
		OnError: func(_ net.Addr, err error) {
			select {
			case errs <- err:
			default:
			}
		}})
	check(t, err)
	n.Syncer, n.errs = s, errs
	n.stop = sync.OnceFunc(func() {
		s.Close()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(n.stop)
}

// Give each edge its own listener so a partition cancels and joins both
// ends before a one-shot dial can race the old connection in reverse.
func dial(t testing.TB, ctx context.Context, client *link.Manager, b *node) <-chan error {
	t.Helper()
	return dialPurpose(t, ctx, client, b, wire.Sync)
}

func dialPurpose(t testing.TB, ctx context.Context, client *link.Manager, b *node, purpose wire.Purpose) <-chan error {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	check(t, err)
	server, id := b.Links, b.key.ID()
	ctx, cancel := context.WithCancel(ctx)
	served := launch(func() error { return server.Serve(ctx, l) })
	return launch(func() error {
		err := client.Dial(ctx, purpose, l.Addr().String(), &id)
		cancel()
		if e := <-served; !errors.Is(e, context.Canceled) {
			t.Errorf("serve: %v", e)
		}
		return err
	})
}

func connect(t testing.TB, a, b *node) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := dial(t, ctx, a.Links, b)
	stop := sync.OnceFunc(func() {
		cancel()
		if err := <-done; errors.Is(err, wire.Protocol) || errors.Is(err, wire.Record) || errors.Is(err, wire.Timeout) || errors.Is(err, link.ErrDuplicate) {
			t.Error(err)
		}
	})
	t.Cleanup(stop)
	return stop
}

func wait(t testing.TB, ok func() bool, ns ...*node) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			for _, n := range ns {
				for len(n.errs) > 0 {
					t.Logf("listener: %v", <-n.errs)
				}
			}
			t.Fatal("timed out waiting for replication")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestLocalLogRotation(t *testing.T) {
	n := nodes(t, 1)[0]
	first := n.send(t, "first")
	log := n.logID
	check(t, n.db.Save(t.Context(), item(t, n.key, log, 99_999, "penultimate")))
	last, err := n.db.Get(t.Context(), n.delete(t, first))
	check(t, err)
	next, err := n.db.Get(t.Context(), n.send(t, "next"))
	check(t, err)
	if last.LogID != log || last.Seq != 100_000 || next.LogID == log || next.Seq != 1 {
		t.Fatalf("log boundary: %x:%d -> %x:%d", last.LogID, last.Seq, next.LogID, next.Seq)
	}
}

func (n *node) send(t testing.TB, text string) ID {
	t.Helper()
	id, err := n.SendText(t.Context(), text)
	check(t, err)
	return id
}

func (n *node) delete(t testing.TB, target ID) ID {
	t.Helper()
	id, err := n.Delete(t.Context(), target)
	if !errors.Is(err, store.ErrCleanupPending) {
		check(t, err)
	}
	return id
}

func (n *node) has(t testing.TB, id ID, state store.ContentState) bool {
	t.Helper()
	r, err := n.db.Get(t.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	check(t, err)
	return r.State == state
}

func (n *node) event(t testing.TB, kind EventKind, id ID) Event {
	t.Helper()
	select {
	case e := <-n.Events():
		if e.Kind != kind || e.ID != id {
			t.Fatalf("got event %+v, want %v for %x", e, kind, id)
		}
		return e
	case <-time.After(5 * time.Second):
		t.Fatalf("missing event %v for %x", kind, id)
		return Event{}
	}
}

func item(t testing.TB, k *record.Key, log logID, seq int64, text string) store.Record {
	t.Helper()
	r, err := k.NewItem(group, seq, record.Position{LogID: log, Seq: seq}, &pb.Item{Text: &text})
	check(t, err)
	return message(r)
}

func TestRelayAfterShutdown(t *testing.T) {
	ns := nodes(t, 3)
	a, b, c := ns[0], ns[1], ns[2]
	stop := connect(t, a, b)
	id := a.send(t, "offline relay")
	b.event(t, NewMessage, id)
	stop()
	a.stop()
	connect(t, c, b)
	c.event(t, NewMessage, id)
	r, err := c.db.Get(t.Context(), id)
	check(t, err)
	if r.Author != a.key.ID() || r.State != store.Present {
		t.Fatalf("relayed author or content changed: %+v", r)
	}
}

func TestLiveRelayAndEvents(t *testing.T) {
	ns := nodes(t, 3)
	a, b, c := ns[0], ns[1], ns[2]
	connect(t, a, b)
	connect(t, c, b)
	first := a.send(t, "one")
	for _, n := range ns {
		n.event(t, NewMessage, first)
	}
	second := c.send(t, "two")
	for _, n := range ns {
		n.event(t, NewMessage, second)
	}
	del := a.delete(t, second)
	for _, n := range ns {
		n.event(t, Deleted, second)
		if !n.has(t, second, store.Deleted) || !n.has(t, del, store.Present) {
			t.Fatal("deletion notification preceded commit")
		}
	}
	r, err := a.db.Get(t.Context(), del)
	check(t, err)
	if r.Seq != 2 || r.DeleteTarget == nil || *r.DeleteTarget != second {
		t.Fatal("item and deletion do not share a sequence")
	}
}

func TestForkGapLateTargetAndMissing(t *testing.T) {
	ns := nodes(t, 3)
	a, b, c := ns[0], ns[1], ns[2]
	log := logID{1}
	left := item(t, a.key, log, 1, "left")
	right := item(t, a.key, log, 1, "right")
	far := item(t, b.key, log, 10, "after permanent hole")
	target := item(t, a.key, log, 11, "must not return")
	check(t, a.db.Save(t.Context(), left, far, target))
	check(t, b.db.Save(t.Context(), right))
	del := b.delete(t, target.ID)
	connect(t, a, b)
	wait(t, func() bool {
		return a.has(t, right.ID, store.Present) && b.has(t, left.ID, store.Present) &&
			b.has(t, far.ID, store.Present) && b.has(t, target.ID, store.Deleted) && a.has(t, target.ID, store.Deleted)
	}, a, b)
	// Make the third inventory identical, but omit one payload.
	for _, id := range []ID{left.ID, right.ID, far.ID, del, target.ID} {
		r, err := a.db.Get(t.Context(), id)
		check(t, err)
		if id == far.ID {
			r.Payload = nil
		}
		check(t, c.db.Save(t.Context(), r))
	}
	connect(t, b, c)
	c.event(t, PayloadAdded, far.ID)
	assertEqual(t, ns, 5, 3)
}

func TestGapAndPeriodicRepair(t *testing.T) {
	ns := nodes(t, 2)
	a, b := ns[0], ns[1]
	a.period = 250 * time.Millisecond
	connect(t, a, b)
	ready := a.send(t, "ready")
	a.event(t, NewMessage, ready)
	b.event(t, NewMessage, ready)
	log := logID{8}
	one, two := item(t, b.key, log, 1, "not pushed"), item(t, b.key, log, 2, "gap")
	check(t, b.db.Save(t.Context(), one, two))
	b.publish(two, store.Change{Inserted: true}, nil)
	// The first snapshot may also see both rows, racing the push.
	wait(t, func() bool {
		return a.has(t, one.ID, store.Present) && a.has(t, two.ID, store.Present)
	}, ns...)
	three := item(t, b.key, log, 3, "recovered by periodic check")
	check(t, b.db.Save(t.Context(), three))
	wait(t, func() bool { return a.has(t, three.ID, store.Present) }, ns...)
}

func assertEqual(t testing.TB, ns []*node, total, visible int) {
	t.Helper()
	var first []store.Record
	var hash ID
	for i, n := range ns {
		logs, err := n.db.Logs(t.Context())
		check(t, err)
		count := 0
		summaries := make(table)
		for _, l := range logs {
			count += len(l.Positions)
			rows := make([]logset.Row, len(l.Positions))
			for j, pos := range l.Positions {
				rows[j] = logset.Row{Seq: pos.Seq, RecordID: pos.ID}
			}
			summaries[l.ID], _ = logset.Summarize(rows)
		}
		h := logset.InventoryHash(summaries)
		x, err := n.db.Inventory(t.Context())
		check(t, err)
		if x.Hash != h {
			t.Fatalf("node %d cached hash differs from stored history", i)
		}
		history, err := n.History(t.Context(), nil, total+1)
		check(t, err)
		missing, err := n.db.Missing(t.Context())
		check(t, err)
		if count != total || len(history) != visible || len(missing) != 0 {
			t.Fatalf("node %d: %d records, %d visible, %d missing; want %d, %d, 0", i, count, len(history), len(missing), total, visible)
		}
		if i == 0 {
			first, hash = history, h
		} else if h != hash || !reflect.DeepEqual(first, history) {
			t.Fatalf("node %d differs from first: hashes %x and %x", i, h, hash)
		}
	}
}
