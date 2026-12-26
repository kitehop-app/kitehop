// Package keystore stores small, named secrets for the current OS user.
package keystore

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/zalando/go-keyring"
)

const MaxSize = 1024

var (
	ErrNotFound = keyring.ErrNotFound
	ErrTooLarge = errors.New("keystore: value exceeds 1024 bytes")
)

// Store uses one backend for its lifetime. Get and Delete return ErrNotFound
// for a missing name. Other errors must not be treated as a missing key.
type Store interface {
	Set(name string, value []byte) error
	Get(name string) ([]byte, error)
	Delete(name string) error
	// IsFallback reports unencrypted file storage. Warn the user before use.
	IsFallback() bool
}

// Use fixed-length, case-insensitive-safe identifiers for Windows targets,
// filenames and the macOS security tool's interactive command language.
func keyID(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])
}

type systemStore struct{}

const service = "app.kitehop.keystore"

func (systemStore) IsFallback() bool { return false }

func (systemStore) Set(name string, value []byte) error {
	if len(value) > MaxSize {
		return ErrTooLarge
	}
	// Keep even empty and non-UTF-8 values unambiguous on text backends.
	// On macOS go-keyring writes via stdin to /usr/bin/security -i.
	return keyring.Set(service, keyID(name), "v1:"+base64.StdEncoding.EncodeToString(value))
}

func (systemStore) Get(name string) ([]byte, error) {
	text, err := keyring.Get(service, keyID(name))
	if err != nil {
		return nil, err
	}
	encoded, ok := strings.CutPrefix(text, "v1:")
	if !ok {
		return nil, errors.New("keystore: unknown value format")
	}
	value, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil, err
	}
	if len(value) > MaxSize {
		return nil, ErrTooLarge
	}
	return value, nil
}

func (systemStore) Delete(name string) error {
	return keyring.Delete(service, keyID(name))
}
