package keystore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
)

// Open selects Secret Service or, if absent, private unencrypted files.
// A locked collection or a failed operation never triggers a downgrade.
func Open() (Store, error) {
	bus, err := dbus.SessionBus()
	if err != nil {
		if sessionBusAbsent(err) {
			return openFallback()
		}
		return nil, fmt.Errorf("keystore: connecting to session bus: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return selectStore(func(path dbus.ObjectPath, method string, args ...any) *dbus.Call {
		return bus.Object("org.freedesktop.secrets", path).CallWithContext(ctx, method, 0, args...)
	})
}

func sessionBusAbsent(err error) bool {
	// An explicit or discovered address may be temporarily unreachable.
	if addr := os.Getenv("DBUS_SESSION_BUS_ADDRESS"); addr != "" && addr != "autolaunch:" {
		return false
	}
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, exec.ErrNotFound)
}

// Query metadata to allow D-Bus activation without prompting for an unlock
// or creating a probe credential. Only the first call can establish absence.
func selectStore(call func(dbus.ObjectPath, string, ...any) *dbus.Call) (Store, error) {
	const (
		root  = "/org/freedesktop/secrets"
		login = root + "/collection/login"
		get   = "org.freedesktop.DBus.Properties.Get"
	)
	var paths []dbus.ObjectPath
	if err := call(root, get, "org.freedesktop.Secret.Service", "Collections").Store(&paths); err != nil {
		var busErr dbus.Error
		if errors.As(err, &busErr) && (busErr.Name == "org.freedesktop.DBus.Error.ServiceUnknown" ||
			busErr.Name == "org.freedesktop.DBus.Error.NameHasNoOwner") {
			return openFallback()
		}
		return nil, fmt.Errorf("keystore: probing Secret Service: %w", err)
	}

	// Match go-keyring's preference for the login collection, then default.
	collection := dbus.ObjectPath(login)
	if !slices.Contains(paths, collection) {
		if err := call(root, "org.freedesktop.Secret.Service.ReadAlias", "default").Store(&collection); err != nil {
			return nil, fmt.Errorf("keystore: reading default collection: %w", err)
		}
		if collection == "/" {
			return nil, errors.New("keystore: no login or default collection")
		}
	}
	var locked bool
	if err := call(collection, get, "org.freedesktop.Secret.Collection", "Locked").Store(&locked); err != nil {
		return nil, fmt.Errorf("keystore: checking collection lock: %w", err)
	}
	if locked {
		return nil, errors.New("keystore: Secret Service collection is locked")
	}
	return systemStore{}, nil
}

func openFallback() (Store, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return openFiles(filepath.Join(dir, "kitehop", "keys"))
}
