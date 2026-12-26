package record

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"io"
)

// The fixed DER portion before the uncompressed SEC 1 point.
const spkiPrefix = "\x30\x59\x30\x13\x06\x07\x2a\x86\x48\xce\x3d\x02\x01\x06\x08\x2a\x86\x48\xce\x3d\x03\x01\x07\x03\x42\x00"

const SPKISize = len(spkiPrefix) + 65

// Key is the device's P-256 signing and TLS identity.
type Key struct {
	private *ecdsa.PrivateKey
	spki    []byte
	id      [32]byte
}

func GenerateKey() (*Key, error) {
	return newKey(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
}

func ParsePrivateKey(raw []byte) (*Key, error) {
	k, err := newKey(ecdsa.ParseRawPrivateKey(elliptic.P256(), raw))
	if err != nil {
		return nil, ErrInvalid
	}
	return k, nil
}

func newKey(private *ecdsa.PrivateKey, err error) (*Key, error) {
	if err != nil {
		return nil, err
	}
	spki, err := x509.MarshalPKIXPublicKey(&private.PublicKey)
	if err != nil {
		return nil, err
	}
	return &Key{private: private, spki: spki, id: sha256.Sum256(spki)}, nil
}

// Bytes returns the secret 32-byte big-endian scalar for credential storage.
func (k *Key) Bytes() ([]byte, error) { return k.private.Bytes() }
func (k *Key) SPKI() []byte           { return bytes.Clone(k.spki) }
func (k *Key) ID() [32]byte           { return k.id }

// Signer allows signing without exposing the underlying private key.
func (k *Key) Signer() crypto.Signer { return keySigner{key: k} }

type keySigner struct{ key *Key }

func (s keySigner) Public() crypto.PublicKey {
	// Reparse the SPKI built by newKey so each caller owns both coordinates.
	public, _ := parsePublicKey(s.key.spki)
	return public
}

func (s keySigner) Sign(random io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	return s.key.private.Sign(random, digest, opts)
}

func parsePublicKey(spki []byte) (*ecdsa.PublicKey, error) {
	if len(spki) != SPKISize || !bytes.HasPrefix(spki, []byte(spkiPrefix)) {
		return nil, ErrInvalid
	}
	public, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), spki[len(spkiPrefix):])
	if err != nil {
		return nil, ErrInvalid
	}
	return public, nil
}

// DeviceID accepts only an exact P-256 SubjectPublicKeyInfo, not a certificate.
func DeviceID(spki []byte) ([32]byte, error) {
	if _, err := parsePublicKey(spki); err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(spki), nil
}
