package record

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"slices"
)

const (
	pSign   = "KiteHop/v1/sign"
	pGroup  = "KiteHop/v1/group"
	pCtx    = "KiteHop/v1/ctx"
	pPair   = "KiteHop/v1/pair"
	pCommit = "KiteHop/v1/commit"
	pCode   = "KiteHop/v1/code"

	GroupExporterLabel = "EXPORTER-KiteHop-v1-group"
	PairExporterLabel  = "EXPORTER-KiteHop-v1-pair"
	ExporterContext    = ""
	ExporterSize       = 32
)

func digest(prefix string, parts ...[]byte) [32]byte {
	h := sha256.New()
	h.Write([]byte(prefix))
	for _, part := range parts {
		h.Write(part)
	}
	var sum [32]byte
	h.Sum(sum[:0])
	return sum
}

func GroupProof(groupID [16]byte, exporter, deviceID [32]byte) [32]byte {
	return digest(pGroup, groupID[:], exporter[:], deviceID[:])
}

func PairContext(groupID [16]byte, rootID [32]byte) [32]byte {
	return digest(pCtx, groupID[:], rootID[:])
}

// Pairing binds both roles to one TLS handshake.
type Pairing struct {
	transcript []byte
}

func NewPairing(oldSPKI, newSPKI []byte, ctx, exporter [32]byte) (*Pairing, error) {
	if _, err := parsePublicKey(oldSPKI); err != nil {
		return nil, err
	}
	if _, err := parsePublicKey(newSPKI); err != nil {
		return nil, err
	}
	t := slices.Concat([]byte(pPair), oldSPKI, newSPKI, ctx[:], exporter[:])
	return &Pairing{transcript: t}, nil
}

func (p *Pairing) Commitment(newNonce [32]byte) [32]byte {
	return digest(pCommit, p.transcript, newNonce[:])
}

func (p *Pairing) VerifyCommitment(newNonce [32]byte, commitment []byte) bool {
	want := p.Commitment(newNonce)
	return subtle.ConstantTimeCompare(commitment, want[:]) == 1
}

func (p *Pairing) Code(newNonce, oldNonce [32]byte) string {
	d := digest(pCode, p.transcript, newNonce[:], oldNonce[:])
	return shortCode(d)
}

func shortCode(d [32]byte) string {
	var n uint32
	for _, b := range d {
		n = (n*256 + uint32(b)) % 1_000_000
	}
	return fmt.Sprintf("%06d", n)
}
