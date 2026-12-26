package keystore

import (
	"bytes"
	"crypto/rand"
	"errors"
	"os"
	"runtime"
	"testing"
)

func TestSystemStore(t *testing.T) {
	if runtime.GOOS == "linux" {
		// Do not create a real fallback directory on a headless machine.
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	}
	s, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	if s.IsFallback() {
		if runtime.GOOS != "linux" || os.Getenv("KITEHOP_REQUIRE_KEYRING") == "1" {
			t.Fatal("expected the system credential store, got file storage")
		}
		t.Skip("no Secret Service in this Linux session")
	}
	testStore(t, s)
}

func testStore(t *testing.T, s Store) {
	t.Helper()
	name := "test-" + rand.Text()
	if _, err := s.Get(name); !errors.Is(err, ErrNotFound) {
		t.Fatalf("initial Get: want ErrNotFound, got %v", err)
	}
	t.Cleanup(func() {
		if err := s.Delete(name); err != nil && !errors.Is(err, ErrNotFound) {
			t.Errorf("cleanup Delete: %v", err)
		}
	})

	// Exercise empty data, replacement, NULs and all byte values at the limit.
	payload := make([]byte, 1024)
	for i := range payload {
		payload[i] = byte(i)
	}
	for _, want := range [][]byte{nil, payload} {
		if err := s.Set(name, want); err != nil {
			t.Fatalf("Set (%d bytes): %v", len(want), err)
		}
		got, err := s.Get(name)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("Get (%d bytes): round trip failed: %v", len(want), err)
		}
	}
	if err := s.Set(name, make([]byte, 1025)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized Set: want ErrTooLarge, got %v", err)
	}
	if got, err := s.Get(name); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("failed write did not preserve the old value: %v", err)
	}
	if err := s.Delete(name); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Get(name); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete: want ErrNotFound, got %v", err)
	}
	if err := s.Delete(name); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Delete: want ErrNotFound, got %v", err)
	}
}
