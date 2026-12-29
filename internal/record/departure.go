package record

import (
	"crypto/ecdsa"
	"crypto/rand"
)

// Departure authenticates exactly one action in one secondary chat. A
// relay cannot turn a member's departure into a dissolution or vice versa.
func Departure(binding, member [32]byte, dissolve bool) [32]byte {
	domain := "KiteHop/v2/leave"
	if dissolve {
		domain = "KiteHop/v2/dissolve"
	}
	return digest(domain, binding[:], member[:])
}
func (k *Key) SignDeparture(binding [32]byte, dissolve bool) ([]byte, error) {
	hash := Departure(binding, k.id, dissolve)
	return ecdsa.SignASN1(rand.Reader, k.private, hash[:])
}
