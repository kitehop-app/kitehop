//go:build kitehop_testkeys

package main

import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"

	"github.com/kitehop-app/kitehop/internal/keystore"
)

// Persist across test process restarts without touching the user's keyring.
type testKeys string

func openKeys(dir string) (keystore.Store, error) {
	return testKeys(filepath.Join(dir, "local")), nil
}
func (k testKeys) path(name string) string {
	return filepath.Join(string(k), "test-key-"+hex.EncodeToString([]byte(name)))
}
func (k testKeys) Get(name string) ([]byte, error) {
	b, err := os.ReadFile(k.path(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, keystore.ErrNotFound
	}
	return b, err
}
func (k testKeys) Set(name string, b []byte) error { return os.WriteFile(k.path(name), b, 0600) }
func (k testKeys) Delete(name string) error {
	err := os.Remove(k.path(name))
	if errors.Is(err, os.ErrNotExist) {
		return keystore.ErrNotFound
	}
	return err
}
func (testKeys) IsFallback() bool { return os.Getenv("KITEHOP_TEST_FALLBACK") == "1" }
