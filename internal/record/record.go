// Package record creates and verifies signed records while preserving the
// original signed bytes. Author authorization belongs to the caller.
package record

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"errors"

	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

var (
	ErrInvalid = errors.New("record: invalid record or key")
	ErrLimit   = errors.New("record: size limit exceeded")
)

// Record owns both the wire fields and their decoded views. Parsing alone
// does not authenticate the author; call Verify before accepting a record.
type Record struct {
	wire    *pb.Record
	header  *pb.Header
	payload *pb.Payload
	id      [32]byte
}

func (r *Record) ID() [32]byte         { return r.id }
func (r *Record) Header() *pb.Header   { return proto.CloneOf(r.header) }
func (r *Record) Payload() *pb.Payload { return proto.CloneOf(r.payload) }

// Proto returns a copy for storage or forwarding. A nil payload means absent.
func (r *Record) Proto() *pb.Record { return proto.CloneOf(r.wire) }

func (r *Record) MarshalBinary() ([]byte, error) { return proto.Marshal(r.wire) }

// Parse checks the structure, signature encoding, group, limits and any supplied payload hash.
func Parse(data []byte, groupID [16]byte) (*Record, error) {
	const maxPacketSize = 16 << 20
	if len(data) > maxPacketSize {
		return nil, ErrLimit
	}
	wire := new(pb.Record)
	opts := proto.UnmarshalOptions{DiscardUnknown: true}
	if err := opts.Unmarshal(data, wire); err != nil {
		return nil, ErrInvalid
	}
	return parse(wire, groupID)
}

// FromProto is Parse for records already decoded as part of a packet.
func FromProto(wire *pb.Record, groupID [16]byte) (*Record, error) {
	r, err := parse(wire, groupID)
	if err != nil {
		return nil, err
	}
	r.wire = &pb.Record{
		Header:    bytes.Clone(wire.Header),
		Signature: bytes.Clone(wire.Signature),
		Payload:   bytes.Clone(wire.Payload),
	}
	return r, nil
}

func parse(wire *pb.Record, groupID [16]byte) (*Record, error) {
	if wire == nil {
		return nil, ErrInvalid
	}
	if len(wire.Header) > MaxScopedHeaderSize || len(wire.Payload) > MaxPayloadSize {
		return nil, ErrLimit
	}
	if len(wire.Header) == 0 || !validSignatureEncoding(wire.Signature) {
		return nil, ErrInvalid
	}
	h := new(pb.Header)
	if err := proto.Unmarshal(wire.Header, h); err != nil {
		return nil, ErrInvalid
	}
	if len(wire.Header) > MaxHeaderSize+34*len(h.Admissions) {
		return nil, ErrLimit
	}
	if err := checkHeader(h, groupID); err != nil {
		return nil, err
	}
	var p *pb.Payload
	if wire.Payload != nil {
		p = new(pb.Payload)
		if !matchesHash(wire.Payload, h.PayloadHash) || proto.Unmarshal(wire.Payload, p) != nil {
			return nil, ErrInvalid
		}
		if err := checkPayload(h.GetKind(), p); err != nil {
			return nil, err
		}
	} else if isDevice(h.GetKind()) {
		return nil, ErrInvalid
	}
	return &Record{wire: wire, header: h, payload: p, id: sha256.Sum256(wire.Header)}, nil
}

// Verify uses the author's SPKI, not necessarily the forwarding peer's.
func (r *Record) Verify(authorSPKI []byte) error {
	public, err := parsePublicKey(authorSPKI)
	if err != nil || r == nil || r.header == nil || !matchesHash(authorSPKI, r.header.DeviceId) {
		return ErrInvalid
	}
	z := digest(pSign, r.wire.Header)
	if !ecdsa.VerifyASN1(public, z[:], r.wire.Signature) {
		return ErrInvalid
	}
	return nil
}
