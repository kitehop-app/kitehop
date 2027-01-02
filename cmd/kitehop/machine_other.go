//go:build !windows && !darwin

package main

import (
	"bytes"
	"os"
)

func machineID() ([]byte, error) {
	id, err := os.ReadFile("/etc/machine-id")
	if os.IsNotExist(err) || (err == nil && len(bytes.TrimSpace(id)) == 0) {
		return os.ReadFile("/var/lib/dbus/machine-id")
	}
	return id, err
}
