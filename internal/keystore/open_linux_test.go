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

func TestSessionBusAbsent(t *testing.T) {
	for _, addr := range []string{"", "autolaunch:", "unix:path=/run/user/1000/bus"} {
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", addr)
		for _, err := range []error{
			os.NewSyscallError("connect", syscall.ENOENT),
			os.NewSyscallError("connect", syscall.ECONNREFUSED),
			exec.ErrNotFound,
		} {
			want := addr == "" || addr == "autolaunch:"
			if got := sessionBusAbsent(err); got != want {
				t.Errorf("address %q, %v: absent = %v, want %v", addr, err, got, want)
			}
		}
		for _, err := range []error{os.ErrPermission, context.DeadlineExceeded, &exec.ExitError{}} {
			if sessionBusAbsent(err) {
				t.Errorf("address %q: treated %T as an absent bus", addr, err)
			}
		}
	}
}

func TestSelectStore(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/run/user/1000/bus")
	for _, failure := range []error{
		os.ErrPermission, context.DeadlineExceeded,
		dbus.Error{Name: "org.freedesktop.DBus.Error.AccessDenied"},
		dbus.Error{Name: "org.freedesktop.Secret.Error.IsLocked"},
	} {
		s, err := selectStore(func(dbus.ObjectPath, string, ...any) *dbus.Call {
			return &dbus.Call{Err: failure}
		})
		if s != nil || err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("%v: expected access failure, got %v, %v", failure, s, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "kitehop")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected fallback directory: %v", err)
	}
	for _, name := range []string{"org.freedesktop.DBus.Error.ServiceUnknown", "org.freedesktop.DBus.Error.NameHasNoOwner"} {
		s, err := selectStore(func(dbus.ObjectPath, string, ...any) *dbus.Call {
			return &dbus.Call{Err: dbus.Error{Name: name}}
		})
		if err != nil || !s.IsFallback() {
			t.Fatalf("%s: expected fallback, got %v", name, err)
		}
	}
}

func TestCollectionSelection(t *testing.T) {
	const login = "/org/freedesktop/secrets/collection/login"
	const other = "/org/freedesktop/secrets/collection/other"
	for _, tc := range []struct {
		name    string
		paths   []dbus.ObjectPath
		alias   dbus.ObjectPath
		locked  bool
		wantErr bool
	}{
		{"no default", nil, "/", false, true},
		{"service disappeared", nil, "", false, true},
		{"locked default", []dbus.ObjectPath{other}, other, true, true},
		{"locked login", []dbus.ObjectPath{login}, other, true, true},
		{"unlocked default", []dbus.ObjectPath{other}, other, false, false},
		{"unlocked login", []dbus.ObjectPath{login}, "/", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", dir)
			collection := dbus.ObjectPath(login)
			s, err := selectStore(func(path dbus.ObjectPath, method string, args ...any) *dbus.Call {
				switch args[len(args)-1] {
				case "Collections":
					return &dbus.Call{Body: []any{dbus.MakeVariant(tc.paths)}}
				case "default":
					if tc.alias == "" {
						return &dbus.Call{Err: dbus.Error{Name: "org.freedesktop.DBus.Error.ServiceUnknown"}}
					}
					collection = tc.alias
					return &dbus.Call{Body: []any{tc.alias}}
				case "Locked":
					if path != collection || path == "/" {
						t.Fatalf("unexpected collection %q", path)
					}
					return &dbus.Call{Body: []any{dbus.MakeVariant(tc.locked)}}
				default:
					t.Fatalf("unexpected call %s %v", method, args)
					return nil
				}
			})
			if tc.wantErr {
				if s != nil || err == nil || errors.Is(err, ErrNotFound) {
					t.Fatalf("expected collection error, got %v, %v", s, err)
				}
			} else if err != nil || s.IsFallback() {
				t.Fatalf("expected Secret Service, got %v, %v", s, err)
			}
			if _, err := os.Stat(filepath.Join(dir, "kitehop")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected fallback directory: %v", err)
			}
		})
	}
}

func TestOpenWithoutSecretService(t *testing.T) {
	if os.Getenv("KITEHOP_REQUIRE_KEYRING") != "0" {
		t.Skip("requires a private session bus without Secret Service")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := dbus.SessionBus(); err != nil {
		t.Fatalf("expected a running session bus: %v", err)
	}
	s, err := Open()
	if err != nil || !s.IsFallback() {
		t.Fatalf("expected file storage, got %v, %v", s, err)
	}
	testStore(t, s)
}
