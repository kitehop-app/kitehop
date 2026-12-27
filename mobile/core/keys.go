package core

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"sync"

	"github.com/kitehop-app/kitehop/internal/keystore"
)

// KeyStore is implemented by the native app using protected, persistent
// storage. Treat both arguments as opaque strings. Methods must be safe
// to call synchronously from background threads.
type KeyStore interface {
	// Read returns the exact value written, "missing" only for absence,
	// and an empty string on any other failure (including a locked device).
	Read(name string) string
	Write(name, value string) bool
	// Remove returns 1 for success, 0 for absence and -1 for failure.
	Remove(name string) int64
}

type nativeKeys struct {
	mu   sync.RWMutex
	keys KeyStore
}

// A native callback may retain the app. Wait for outstanding callbacks
// before dropping the reference and reject any calls after retirement.
func (k *nativeKeys) clear() {
	k.mu.Lock()
	k.keys = nil
	k.mu.Unlock()
}

func keyID(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])
}

func (*nativeKeys) IsFallback() bool { return false }

func (k *nativeKeys) Get(name string) ([]byte, error) {
	k.mu.RLock()
	defer k.mu.RUnlock()
	if k.keys == nil {
		return nil, errStorage
	}
	stored := k.keys.Read(keyID(name))
	if stored == "missing" {
		return nil, keystore.ErrNotFound
	}
	raw, ok := strings.CutPrefix(stored, "v1:")
	if !ok || len(raw) > base64.StdEncoding.EncodedLen(keystore.MaxSize) || strings.ContainsAny(raw, "\r\n") {
		return nil, errStorage
	}
	value, err := base64.StdEncoding.Strict().DecodeString(raw)
	if err != nil || len(value) > keystore.MaxSize {
		return nil, errStorage
	}
	return value, nil
}

func (k *nativeKeys) Set(name string, value []byte) error {
	k.mu.RLock()
	defer k.mu.RUnlock()
	if k.keys == nil {
		return errStorage
	}
	if len(value) > keystore.MaxSize {
		return keystore.ErrTooLarge
	}
	if !k.keys.Write(keyID(name), "v1:"+base64.StdEncoding.EncodeToString(value)) {
		return errStorage
	}
	return nil
}

func (k *nativeKeys) Delete(name string) error {
	k.mu.RLock()
	defer k.mu.RUnlock()
	if k.keys == nil {
		return errStorage
	}
	switch k.keys.Remove(keyID(name)) {
	case 1:
		return nil
	case 0:
		return keystore.ErrNotFound
	default:
		return errStorage
	}
}
