package core

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kitehop-app/kitehop/internal/keystore"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/pair"
	"github.com/kitehop-app/kitehop/internal/store"
)

type vault struct {
	mu     sync.Mutex
	values map[string]string
	locked bool
}

func (v *vault) Read(name string) string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.locked {
		return ""
	}
	if s, ok := v.values[name]; ok {
		return s
	}
	return "missing"
}
func (v *vault) Write(name, value string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.locked {
		return false
	}
	if v.values == nil {
		v.values = make(map[string]string)
	}
	v.values[name] = value
	return true
}
func (v *vault) Remove(name string) int64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.locked {
		return -1
	}
	if _, ok := v.values[name]; !ok {
		return 0
	}
	delete(v.values, name)
	return 1
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type desktop struct {
	*node.Node
	dir     string
	keys    *nativeKeys
	digits  chan string
	matched chan struct{}
	added   func()
}

func (h *desktop) Input(ctx context.Context) (string, error) {
	select {
	case text := <-h.digits:
		return text, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
func (h *desktop) Matched(ctx context.Context) error {
	select {
	case h.matched <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (h *desktop) Result(out pair.Outcome) {
	if out.Status == pair.Added && h.added != nil {
		h.added()
	}
}

func oldDevice(t *testing.T, added func()) *desktop {
	t.Helper()
	h := &desktop{dir: t.TempDir(), keys: &nativeKeys{keys: &vault{}}, digits: make(chan string, 1), matched: make(chan struct{}, 1), added: added}
	n, err := node.Start(t.Context(), node.Config{Dir: h.dir, Keys: h.keys, Listen: "127.0.0.1:0", NoDiscovery: true, PairUI: h})
	check(t, err)
	h.Node = n
	t.Cleanup(func() { check(t, n.Stop()) })
	_, err = n.CreateGroup(t.Context(), "Desk")
	check(t, err)
	check(t, n.OpenWindow(t.Context()))
	return h
}

func phone(t *testing.T, dir string, keys KeyStore) *Device {
	t.Helper()
	d, err := open(dir, keys, "127.0.0.1:0")
	check(t, err)
	t.Cleanup(func() { check(t, d.Close()) })
	return d
}

func snapshot(t *testing.T, d *Device) view {
	t.Helper()
	s, err := d.Snapshot()
	check(t, err)
	var v view
	check(t, json.Unmarshal([]byte(s), &v))
	if v.Messages == nil || len(v.ID) != 64 || v.Port < 1 || v.Step == "" {
		t.Fatal("missing snapshot fields")
	}
	return v
}
func wait(t *testing.T, d *Device, ready func(view) bool) view {
	t.Helper()
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	for {
		v := snapshot(t, d)
		if ready(v) {
			return v
		}
		select {
		case <-timer.C:
			t.Fatalf("state did not converge: step=%s error=%s grouped=%t online=%d messages=%d", v.Step, v.Error, v.Grouped, v.Online, len(v.Messages))
		case <-time.After(5 * time.Millisecond):
		}
	}
}
func prompt(t *testing.T, d *Device, h *desktop) string {
	t.Helper()
	check(t, d.Join(h.Addr(), "Phone"))
	shown := wait(t, d, func(v view) bool { return v.Step == "code" })
	if len(shown.Code) != 6 || strings.Trim(shown.Code, "0123456789") != "" || shown.Token != "" || d.Confirm("", true) == nil || d.Join(h.Addr(), "Phone") != errBusy {
		t.Fatal("invalid state before old device confirmed")
	}
	h.digits <- shown.Code
	confirm := wait(t, d, func(v view) bool { return v.Step == "confirm" })
	select {
	case <-h.matched:
	default:
		t.Fatal("confirmation before old device displayed match")
	}
	if confirm.Code != shown.Code || confirm.Token == "" || d.Confirm("wrong", true) == nil {
		t.Fatal("unbound confirmation")
	}
	return confirm.Token
}

func TestMobileRoundTripAndReopen(t *testing.T) {
	dir, keys := t.TempDir(), &vault{}
	d := phone(t, dir, keys)
	h := oldDevice(t, nil)
	start := snapshot(t, d)
	check(t, d.SetPeers(h.Addr()))
	after := snapshot(t, d)
	if after.ID != start.ID || after.Grouped || after.Pending || after.Online != 0 || after.Step != "idle" || after.Code != "" || after.Token != "" || len(h.Devices()) != 1 {
		t.Fatal("discovery started pairing")
	}
	token := prompt(t, d, h)
	check(t, d.Confirm(token, true))
	if d.Confirm(token, true) == nil {
		t.Fatal("reused confirmation")
	}
	connected := wait(t, d, func(v view) bool { return v.Grouped && v.Online == 1 })
	if connected.ID != start.ID || connected.Step != "joined" || connected.Token != "" || connected.Code != "" {
		t.Fatal("unstable enrolled identity")
	}
	const incoming = "From the other computer · 消息"
	first, err := h.SendText(t.Context(), incoming)
	check(t, err)
	want := message{id(first), id(h.ID()), incoming}
	synced := wait(t, d, func(v view) bool { return len(v.Messages) == 1 })
	if synced.Messages[0] != want || want.Author == synced.ID {
		t.Fatal("did not receive the original signed message")
	}
	const reply = "From the phone"
	sent, err := d.Send(reply)
	check(t, err)
	wait(t, d, func(v view) bool {
		rows, err := h.History(t.Context(), nil, 4)
		check(t, err)
		for _, m := range rows {
			if id(m.ID) == sent && id(m.Author) == v.ID && m.Item.GetText() == reply {
				return true
			}
		}
		return false
	})
	check(t, d.Close())
	if _, err := d.Snapshot(); err != errClosed {
		t.Fatal("closed instance readable")
	}
	keys.locked = true
	if _, err := open(dir, keys, "127.0.0.1:0"); err != errStorage {
		t.Fatal("missing credential protection", err)
	}
	keys.locked = false
	next := phone(t, dir, keys)
	reopened := snapshot(t, next)
	if reopened.ID != start.ID || !reopened.Grouped || reopened.Online != 0 || len(reopened.Messages) != 2 || reopened.Messages[0] != want || reopened.Messages[1] != (message{sent, start.ID, reply}) {
		t.Fatal("offline SQLite reopen did not preserve identity and message IDs")
	}
	check(t, next.SetPeers(h.Addr()))
	wait(t, next, func(v view) bool { return v.Online == 1 })
	check(t, next.SetPeers(""))
	newID, err := h.SendText(t.Context(), "after restart")
	check(t, err)
	wait(t, next, func(v view) bool { return len(v.Messages) == 3 && v.Messages[2].ID == id(newID) })
	// Force the same overlap as an inventory read racing the desktop delete.
	// The delete must commit and replicate before its checkpoint can run.
	source, err := store.OpenExisting(t.Context(), filepath.Join(h.dir, "local"), h.keys)
	check(t, err)
	t.Cleanup(func() { check(t, source.Close()) })
	release := holdSnapshot(t, source)
	deletion, err := h.Delete(t.Context(), first)
	if err != store.ErrCleanupPending || deletion == (node.ID{}) {
		t.Fatalf("expected committed deletion with deferred checkpoint, got %v", err)
	}
	item, err := h.Message(t.Context(), first)
	check(t, err)
	if item != nil {
		t.Fatal("desktop still exposes the deleted message")
	}
	wait(t, next, func(v view) bool {
		return len(v.Messages) == 2 && v.Messages[0].ID == sent && v.Messages[1].ID == id(newID)
	})
	release()
	check(t, h.Stop())
	// With all other readers gone, finish cleanup without repeating Delete.
	check(t, source.Cleanup(t.Context()))
	deleted, err := source.Get(t.Context(), first)
	check(t, err)
	record, err := source.Get(t.Context(), deletion)
	check(t, err)
	if deleted.State != store.Deleted || deleted.Payload != nil || record.DeleteTarget == nil || *record.DeleteTarget != first {
		t.Fatal("committed deletion or target missing after cleanup")
	}
}

// History calls its visibility predicate while the SQLite cursor is open.
// Pin one real read until the test has checked both devices.
func holdSnapshot(t *testing.T, db *store.Store) func() {
	t.Helper()
	ready, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		defer close(done)
		_, err := db.History(t.Context(), nil, 1, func([32]byte) bool {
			close(ready)
			<-release
			return true
		})
		done <- err
	}()
	resume := sync.OnceFunc(func() { close(release); check(t, <-done) })
	t.Cleanup(resume)
	select {
	case <-ready:
		return resume
	case err := <-done:
		t.Fatalf("could not pin history read: %v", err)
	}
	return nil
}

func TestInterruptedConfirmationQueryAfterRestart(t *testing.T) {
	dir, keys := t.TempDir(), &vault{}
	d := phone(t, dir, keys)
	// The existing endpoint calls Result after durable admission but before
	// sending the response. Lose that response, then query the pinned peer.
	h := oldDevice(t, d.Cancel)
	token := prompt(t, d, h)
	check(t, d.Confirm(token, true))
	waiting := wait(t, d, func(v view) bool { return v.Step == "waiting" })
	if !waiting.Pending || waiting.Code != "" || waiting.Token != "" || waiting.Grouped {
		t.Fatal("lost pending result")
	}
	check(t, d.Close())
	next := phone(t, dir, keys)
	if !snapshot(t, next).Pending || next.Join(h.Addr(), "Phone") == nil {
		t.Fatal("fresh pairing allowed over unresolved outcome")
	}
	check(t, next.Join("", ""))
	recovered := wait(t, next, func(v view) bool { return v.Step == "joined" && v.Online == 1 })
	if recovered.ID != waiting.ID || recovered.Pending || len(h.Devices()) != 2 {
		t.Fatal("query created a different membership")
	}
}

func TestRejectedStaleAndCanceledPrompts(t *testing.T) {
	d := phone(t, t.TempDir(), &vault{})
	declined := prompt(t, d, oldDevice(t, nil))
	check(t, d.Confirm(declined, false))
	wait(t, d, func(v view) bool { return v.Step == "failed" && v.Error == "canceled" })
	live := prompt(t, d, oldDevice(t, nil))
	if live == declined || d.Confirm(declined, true) == nil {
		t.Fatal("stale confirmation accepted")
	}
	d.Cancel()
	failed := wait(t, d, func(v view) bool { return v.Step == "failed" })
	if failed.Error != "canceled" || failed.Grouped || failed.Pending || failed.Code != "" || failed.Token != "" {
		t.Fatal("canceled pairing retained a prompt")
	}
	token := prompt(t, d, oldDevice(t, nil))
	done := make(chan error, 1)
	go func() { done <- d.Close() }()
	select {
	case err := <-done:
		check(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown still waiting for a confirmation")
	}
	if d.Confirm(token, true) == nil {
		t.Fatal("accepted confirmation after close")
	}
}

func TestBridgeInputsAndStorage(t *testing.T) {
	if _, err := Open("", &vault{}); err != errInput {
		t.Fatal("empty directory used a default home")
	}
	if _, err := Open(filepath.Join(t.TempDir(), "private"), nil); err != errInput {
		t.Fatal("missing native backend accepted")
	}
	v := &vault{}
	k := &nativeKeys{keys: v}
	if _, err := k.Get("x"); !errors.Is(err, keystore.ErrNotFound) {
		t.Fatal(err)
	}
	check(t, k.Set("x", []byte{0, 255, 1}))
	b, err := k.Get("x")
	check(t, err)
	if string(b) != "\x00\xff\x01" {
		t.Fatal("binary key changed")
	}
	check(t, k.Delete("x"))
	if err := k.Delete("x"); !errors.Is(err, keystore.ErrNotFound) {
		t.Fatal(err)
	}
	for _, raw := range []string{"v1:bad!", "v1:eA==\n", ""} {
		v.Write(keyID("x"), raw)
		if _, err = k.Get("x"); err != errStorage {
			t.Fatal("corruption treated as absence")
		}
	}
	if err := k.Set("x", make([]byte, keystore.MaxSize+1)); err != keystore.ErrTooLarge {
		t.Fatal("oversized secret accepted")
	}
	v.locked = true
	if err := k.Delete("x"); err != errStorage {
		t.Fatal("locked key was reported missing")
	}
	d := phone(t, t.TempDir(), &vault{})
	check(t, d.SetPeers("[fe80::1%wlan0]:45873\n127.0.0.1:45873"))
	if d.SetPeers(strings.Repeat("127.0.0.1:45873\n", 513)) == nil {
		t.Fatal("unbounded native address list")
	}
	for _, bad := range []string{"", "http://example.invalid", "host:0", "localhost:2\nother:3", "bad host"} {
		if d.Join(bad, "Phone") == nil {
			t.Fatal("accepted invalid address")
		}
	}
	if _, err := d.Send(strings.Repeat("x", maxSample+1)); err != errInput {
		t.Fatal("accepted oversized sample")
	}
}

func TestSnapshotTailAndConcurrentClose(t *testing.T) {
	dir, keys := t.TempDir(), &vault{}
	d := phone(t, dir, keys)
	h := oldDevice(t, nil)
	token := prompt(t, d, h)
	check(t, d.Confirm(token, true))
	wait(t, d, func(v view) bool { return v.Online == 1 })
	var keep string
	for i := 0; i < maxMessages+1; i++ {
		key, err := h.SendText(t.Context(), "test")
		check(t, err)
		if i == 2 {
			keep = id(key)
		}
	}
	long := strings.Repeat("字", maxSample/3+5)
	last, err := h.SendText(t.Context(), long)
	check(t, err)
	got := wait(t, d, func(v view) bool {
		return len(v.Messages) == maxMessages && v.Messages[0].ID == keep && v.Messages[maxMessages-1].ID == id(last)
	})
	text := got.Messages[maxMessages-1].Text
	if len(text) != maxSample/3*3 || !utf8.ValidString(text) || !strings.HasPrefix(long, text) {
		t.Fatal("invalid display boundary")
	}
	start := make(chan struct{})
	closed := make(chan error, 2)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			<-start
			switch i % 4 {
			case 0:
				d.Snapshot()
			case 1:
				d.SetPeers(h.Addr())
			case 2:
				d.Send("stopping")
			case 3:
				closed <- d.Close()
			}
		})
	}
	close(start)
	// Immediately reopen when the first Close returns, without waiting for
	// the other caller or for the concurrent producers to join.
	check(t, <-closed)
	reopened := phone(t, dir, keys)
	if v := snapshot(t, reopened); v.ID != got.ID || !v.Grouped {
		t.Fatal("identity changed on concurrent close")
	}
	check(t, <-closed)
	wg.Wait()
	if d.keys.keys != nil || d.recent != nil {
		t.Fatal("closed device retained native callback or message cache")
	}
}

func TestFailedQueryKeepsPendingIdentity(t *testing.T) {
	d := phone(t, t.TempDir(), &vault{})
	h := oldDevice(t, d.Cancel)
	token := prompt(t, d, h)
	check(t, d.Confirm(token, true))
	before := wait(t, d, func(v view) bool { return v.Pending })
	check(t, h.Stop())
	check(t, d.Join("", ""))
	after := wait(t, d, func(v view) bool { return v.Step == "waiting" })
	if !after.Pending || after.Grouped || after.Error != "unavailable" || after.ID != before.ID || after.Token != "" || after.Code != "" {
		t.Fatal("failed query lost the waiting state or its failure reason")
	}
	if d.Join(h.Addr(), "Phone") != errInvalidState {
		t.Fatal("replaced unconfirmed enrollment")
	}
}

type heldVault struct {
	entered chan struct{}
	release chan struct{}
}

func (v *heldVault) wait() {
	v.entered <- struct{}{}
	<-v.release
}
func (v *heldVault) Read(string) string        { v.wait(); return "v1:eA==" }
func (v *heldVault) Write(string, string) bool { v.wait(); return true }
func (v *heldVault) Remove(string) int64       { v.wait(); return 1 }

func TestRetireNativeKeys(t *testing.T) {
	v := &heldVault{entered: make(chan struct{}, 3), release: make(chan struct{})}
	k := &nativeKeys{keys: v}
	release := sync.OnceFunc(func() { close(v.release) })
	defer release()
	done := make(chan error, 3)
	go func() { _, err := k.Get("read"); done <- err }()
	go func() { done <- k.Set("write", []byte("x")) }()
	go func() { done <- k.Delete("remove") }()
	for range 3 {
		<-v.entered
	}
	if k.mu.TryLock() {
		k.mu.Unlock()
		t.Fatal("native callbacks have no lifetime protection")
	}
	retired := make(chan struct{})
	go func() { k.clear(); close(retired) }()
	release()
	for range 3 {
		check(t, <-done)
	}
	<-retired
	if _, err := k.Get("read"); err != errStorage {
		t.Fatal("retired read", err)
	}
	if err := k.Set("write", []byte("x")); err != errStorage {
		t.Fatal("retired write", err)
	}
	if err := k.Delete("remove"); err != errStorage {
		t.Fatal("retired remove", err)
	}
	if len(v.entered) != 0 {
		t.Fatal("re-entered a retired credential provider")
	}
}

func TestCloseWaitsForCommittedSend(t *testing.T) {
	dir, keys := t.TempDir(), &vault{}
	d := phone(t, dir, keys)
	_, err := d.n.CreateGroup(t.Context(), "Phone")
	check(t, err)

	// Hold the post-commit cache invalidation, after node.SendText has
	// published the signed message but before the bridge can return its ID.
	d.read.Lock()
	release := sync.OnceFunc(d.read.Unlock)
	defer release()
	type result struct {
		id  string
		err error
	}
	sent := make(chan result, 1)
	go func() { key, err := d.Send("in flight"); sent <- result{key, err} }()
	timeout := time.After(5 * time.Second)
	var messageID node.ID
	for messageID == (node.ID{}) {
		select {
		case e := <-d.changes:
			if e.Type == "message" {
				b, err := hex.DecodeString(e.ID)
				check(t, err)
				messageID = node.ID(b)
			}
		case r := <-sent:
			t.Fatalf("send ended before commit: %v", r.err)
		case <-timeout:
			t.Fatal("no committed message")
		}
	}

	closed := make(chan error, 1)
	go func() { closed <- d.Close() }()
	<-d.ctx.Done()
	if _, err := d.Snapshot(); err != errClosed {
		t.Fatal("new operation admitted during close", err)
	}
	rows, err := d.n.History(t.Context(), nil, 2)
	check(t, err)
	if len(rows) != 1 || rows[0].ID != messageID {
		t.Fatal("node stopped before the bridge finished its write")
	}
	select {
	case <-closed:
		t.Fatal("close completed with an admitted send still running")
	default:
	}
	release()
	check(t, <-closed)
	next := phone(t, dir, keys)
	r := <-sent
	check(t, r.err)
	got := snapshot(t, next)
	if r.id != id(messageID) || len(got.Messages) != 1 || got.Messages[0].ID != r.id || got.Messages[0].Text != "in flight" {
		t.Fatal("committed message lost on close")
	}
}
