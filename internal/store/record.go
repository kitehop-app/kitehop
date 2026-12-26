package store

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
)

type Kind int32

const (
	DeviceAdd    Kind = 1
	DeviceRemove Kind = 2
	Item         Kind = 3
	Delete       Kind = 4
)

type ContentState uint8

const (
	Missing ContentState = iota
	Present
	Deleted
)

// Record carries original signed bytes and their verified index fields. The
// caller validates membership, signature, group and decoded fields before Save.
// Payload is nil only when absent. A complete Delete includes DeleteTarget.
type Record struct {
	ID           [32]byte
	Header       []byte
	Signature    []byte
	Payload      []byte
	PayloadHash  [32]byte
	LogID        [16]byte
	Seq          int64
	Kind         Kind
	Author       [32]byte
	TimeMS       int64
	DeleteTarget *[32]byte
	State        ContentState // Set on read, ignored on write.
}

var ErrInvalidRecord = errors.New("store: invalid or inconsistent record")

func matches(data []byte, want [32]byte) bool {
	h := sha256.Sum256(data)
	return subtle.ConstantTimeCompare(h[:], want[:]) == 1
}

func (r *Record) validate() error {
	if len(r.Header) == 0 || len(r.Header) > 4096 || len(r.Signature) < 8 || len(r.Signature) > 72 || !matches(r.Header, r.ID) {
		return ErrInvalidRecord
	}
	if r.Kind <= 0 || (r.Kind < Item && (r.Seq != 0 || r.LogID != [16]byte{} || r.Payload == nil)) || (r.Kind >= Item && r.Seq <= 0) {
		return ErrInvalidRecord
	}
	if (r.DeleteTarget != nil) != (r.Kind == Delete && r.Payload != nil) {
		return ErrInvalidRecord
	}
	if r.Payload != nil && (len(r.Payload) == 0 || len(r.Payload) > 2<<20 || !matches(r.Payload, r.PayloadHash)) {
		return ErrInvalidRecord
	}
	return nil
}

const payloadPurpose = "record-payload"

// Index the deletion without storing the target field of its payload in clear.
func targetTag(id [32]byte) []byte {
	tag := sha256.Sum256(id[:])
	return tag[:]
}

func (s *Store) encrypt(r Record) (object, tag []byte) {
	if r.Payload == nil {
		return nil, nil
	}
	p := r.Payload
	if r.DeleteTarget != nil {
		tag = targetTag(*r.DeleteTarget)
		p = append(r.DeleteTarget[:], p...)
	}
	return s.box.Seal(payloadPurpose, r.ID[:], p), tag
}

func (s *Store) decrypt(r *Record, object []byte) error {
	p, err := s.box.Open(payloadPurpose, r.ID[:], object)
	if err != nil {
		return err
	}
	if r.Kind == Delete {
		if len(p) < 32 {
			return ErrInvalidRecord
		}
		target := [32]byte(p[:32])
		r.DeleteTarget, p = &target, p[32:]
	}
	r.Payload = p
	r.State = Present
	return nil
}
