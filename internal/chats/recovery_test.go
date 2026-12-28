package chats

import (
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/keystore"
)

// Simulate a credential write with an uncertain outcome. The OS saved
// the signing key, but did not report success to the application.
type stalledKeys struct {
	*testKeys
	entered chan string
	release chan struct{}
}

func (k *stalledKeys) Set(name string, value []byte) error {
	if err := k.testKeys.Set(name, value); err != nil {
		return err
	}
	if k.entered != nil && strings.HasPrefix(name, "chat/") && strings.Contains(name, "/device/") {
		k.entered <- name
		<-k.release
		return errors.New("credential operation interrupted")
	}
	return nil
}

func TestUnpublishedChatRecoveryAndConcurrentRequests(t *testing.T) {
	cfg := config(t)
	keys := &stalledKeys{testKeys: cfg.Keys.(*testKeys)}
	cfg.Keys = keys
	s := start(t, cfg)
	main := list(t, s)[0]
	request(t, s, "POST", "/init", "{}", "")
	other := call[Chat](t, s, "POST", "/chats", `{"name":"Safe"}`)
	otherKeys := s.active[other.ID].keys
	keys.blockDelete = true
	keys.entered = make(chan string, 1)
	keys.release = make(chan struct{})
	defer func() {
		if keys.release != nil {
			close(keys.release)
		}
	}()
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/chats", strings.NewReader(`{"name":"Interrupted"}`))
	result := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); s.ServeHTTP(result, r) }()
	var signing string
	select {
	case signing = <-keys.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("new chat never reached key storage")
	}
	// A stalled OS operation must not stall a different chat, including
	// completion of its pending write. The new entry is still invisible.
	sent := httptest.NewRecorder()
	msg := httptest.NewRequestWithContext(t.Context(), "POST", "/chats/"+main.ID+"/messages", strings.NewReader(`{"text":"can still send"}`))
	finished := make(chan struct{})
	go func() { defer close(finished); s.ServeHTTP(sent, msg) }()
	select {
	case <-finished:
		if sent.Code != 200 {
			t.Fatalf("unrelated operation failed: %d", sent.Code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("credential operation stalled a different chat")
	}
	if len(list(t, s)) != 2 {
		t.Fatal("unpublished device was listed")
	}
	if err := otherKeys.Set("still-active", []byte("keep")); err != nil {
		t.Fatal(err)
	}
	durable, err := s.load(t.Context())
	if err != nil || durable.Retire == nil {
		t.Fatalf("no durable rollback: %+v, %v", durable, err)
	}
	d := durable.Retire
	if len(d.Names) != 2 || !slices.Contains(d.Names, strings.TrimPrefix(signing, "chat/"+d.ID+"/")) || slices.Contains(d.Names, "still-active") {
		t.Fatalf("wrong cleanup record: %+v", d)
	}
	close(keys.release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("creation never returned")
	}
	keys.release = nil
	if result.Code != 500 || len(list(t, s)) != 2 {
		t.Fatalf("unexpected create response: %d", result.Code)
	}
	dir := filepath.Join(cfg.Dir, "local", "chats", d.ID)
	if _, err := os.Stat(dir); err != nil {
		t.Fatal("cleanup failure should preserve the rollback record", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	keys.blockDelete = false
	keys.entered = nil
	s = start(t, cfg)
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("orphan directory not collected", err)
	}
	for _, name := range d.Names {
		if _, err := keys.Get("chat/" + d.ID + "/" + name); !errors.Is(err, keystore.ErrNotFound) {
			t.Fatal("orphan credential", err)
		}
	}
	if got, err := s.active[other.ID].keys.Get("still-active"); err != nil || string(got) != "keep" {
		t.Fatal("active credential changed", err)
	}
	if entries := list(t, s); len(entries) != 2 || !reflect.DeepEqual(entries[1], other) {
		t.Fatalf("changed active chat: %+v", entries)
	}
	if err := s.stage(t.Context(), &discard{ID: other.ID}); err == nil {
		t.Fatal("accepted rollback targeting a registered ID")
	}
}
