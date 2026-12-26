package keystore

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestSelectStore(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	s, err := selectStore(nil)
	if err != nil || s.IsFallback() {
		t.Fatalf("expected Secret Service: %v", err)
	}
	for _, failure := range []error{
		os.ErrPermission, context.DeadlineExceeded,
		dbus.Error{Name: "org.freedesktop.DBus.Error.AccessDenied"},
		dbus.Error{Name: "org.freedesktop.Secret.Error.IsLocked"},
	} {
		if s, err := selectStore(failure); s != nil || err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("%v: expected access failure, got %v, %v", failure, s, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "kitehop")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected fallback directory: %v", err)
	}
	for _, absent := range []error{
		os.ErrNotExist, syscall.ECONNREFUSED, exec.ErrNotFound, errNoCollection,
		dbus.Error{Name: "org.freedesktop.DBus.Error.ServiceUnknown"},
		dbus.Error{Name: "org.freedesktop.DBus.Error.NameHasNoOwner"},
	} {
		s, err := selectStore(absent)
		if err != nil || !s.IsFallback() {
			t.Fatalf("%v: expected fallback, got %v", absent, err)
		}
	}
}
