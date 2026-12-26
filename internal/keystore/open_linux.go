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
	return selectStore(probeSecretService())
}

var errNoCollection = errors.New("no login or default collection")

// Query metadata to allow D-Bus activation without prompting for an unlock
// or creating a probe credential.
func probeSecretService() error {
	bus, err := dbus.SessionBus()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	service := bus.Object("org.freedesktop.secrets", "/org/freedesktop/secrets")
	// Match go-keyring's preference for the login collection, then default.
	var property dbus.Variant
	err = service.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0,
		"org.freedesktop.Secret.Service", "Collections").Store(&property)
	if err != nil {
		return err
	}
	var paths []dbus.ObjectPath
	if err := property.Store(&paths); err != nil {
		return err
	}
	if slices.Contains(paths, "/org/freedesktop/secrets/collection/login") {
		return nil
	}
	var alias dbus.ObjectPath
	if err := service.CallWithContext(ctx, "org.freedesktop.Secret.Service.ReadAlias", 0, "default").Store(&alias); err != nil {
		return err
	}
	if alias == "/" {
		return errNoCollection
	}
	return nil
}

func selectStore(probeErr error) (Store, error) {
	if probeErr == nil {
		return systemStore{}, nil
	}
	if !serviceUnavailable(probeErr) {
		return nil, fmt.Errorf("keystore: probing Secret Service: %w", probeErr)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return openFiles(filepath.Join(dir, "kitehop", "keys"))
}

func serviceUnavailable(err error) bool {
	var busErr dbus.Error
	if errors.As(err, &busErr) {
		return busErr.Name == "org.freedesktop.DBus.Error.ServiceUnknown" ||
			busErr.Name == "org.freedesktop.DBus.Error.NameHasNoOwner"
	}
	// No session socket, or dbus-launch is missing or cannot start a bus.
	var exit *exec.ExitError
	return errors.Is(err, errNoCollection) || errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, exec.ErrNotFound) || errors.As(err, &exit)
}
