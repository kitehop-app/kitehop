// Package seal protects individual objects at rest.
package seal

import (
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	KeySize = chacha20poly1305.KeySize
	version = 1
	prefix  = 1 + chacha20poly1305.NonceSizeX
)

var ErrInvalid = errors.New("seal: invalid or unauthenticated object")

type Box struct {
	aead cipher.AEAD
}

func New(key []byte) (*Box, error) {
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

func additionalData(purpose string, id []byte) []byte {
	ad := binary.BigEndian.AppendUint64([]byte{version}, uint64(len(purpose)))
	ad = append(ad, purpose...)
	return append(ad, id...)
}

// Seal returns version || nonce || ciphertext || tag.
func (b *Box) Seal(purpose string, id, plaintext []byte) []byte {
	out := make([]byte, prefix, prefix+len(plaintext)+b.aead.Overhead())
	out[0] = version
	rand.Read(out[1:])
	return b.aead.Seal(out, out[1:], plaintext, additionalData(purpose, id))
}

func (b *Box) Open(purpose string, id, object []byte) ([]byte, error) {
	if len(object) < prefix+b.aead.Overhead() || object[0] != version {
		return nil, ErrInvalid
	}
	plain, err := b.aead.Open(nil, object[1:prefix], object[prefix:], additionalData(purpose, id))
	if err != nil {
		return nil, ErrInvalid
	}
	return plain, nil
}
