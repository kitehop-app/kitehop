package record

import (
	"crypto/ecdsa"
	"crypto/rand"
)

// Bind both identities and both conversations. Neither signature grants
// membership or enables access to any message on its own.
func Association(primaryChat, chat, primary, member [32]byte) [32]byte {
	return digest("KiteHop/v2/device-link", primaryChat[:], chat[:], primary[:], member[:])
}

func (k *Key) SignAssociation(primaryChat, chat, primary, member [32]byte) ([]byte, error) {
	if k.id != primary && k.id != member {
		return nil, ErrInvalid
	}
	hash := Association(primaryChat, chat, primary, member)
	return ecdsa.SignASN1(rand.Reader, k.private, hash[:])
}

func VerifyAssociation(spki []byte, hash [32]byte, sig []byte) bool {
	public, err := parsePublicKey(spki)
	return err == nil && ecdsa.VerifyASN1(public, hash[:], sig)
}
