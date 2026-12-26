package record

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/binary"
	"slices"
	"strings"
	"testing"

	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

func testKey(t *testing.T) *Key {
	t.Helper()
	k, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestKeyRoundTrip(t *testing.T) {
	k := testKey(t)
	raw, err := k.Bytes()
	if err != nil || len(raw) != 32 {
		t.Fatalf("private key length = %d, %v", len(raw), err)
	}
	got, err := ParsePrivateKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	clear(raw)
	clear(k.SPKI())
	spki, err := x509.MarshalPKIXPublicKey(got.Signer().Public())
	if err != nil || got.ID() != k.ID() || !bytes.Equal(spki, k.SPKI()) {
		t.Fatalf("restored a different signing identity: %v", err)
	}
}

func TestSignerIsolation(t *testing.T) {
	k := testKey(t)
	signer := k.Signer()
	if _, ok := signer.(*ecdsa.PrivateKey); ok {
		t.Error("signer exposes the private key")
	}
	pub := signer.Public().(*ecdsa.PublicKey)
	pub.X.SetInt64(0)
	pub.Y.SetInt64(0)
	fresh := signer.Public().(*ecdsa.PublicKey)
	spki, err := x509.MarshalPKIXPublicKey(fresh)
	if err != nil || !bytes.Equal(spki, k.SPKI()) {
		t.Fatalf("mutating the returned public key changed the signing identity: %v", err)
	}
	digest := k.ID()
	sig, err := signer.Sign(rand.Reader, digest[:], crypto.SHA256)
	if err != nil || !ecdsa.VerifyASN1(fresh, digest[:], sig) {
		t.Fatalf("signer did not produce a valid signature: %v", err)
	}
}

const minimalSignature = "\x30\x06\x02\x01\x01\x02\x01\x01" // r = s = 1

func TestFromProtoSignatureEncoding(t *testing.T) {
	group := [16]byte{}
	r, err := testKey(t).NewDelete(group, 0, Position{Seq: 1}, [32]byte{})
	if err != nil {
		t.Fatal(err)
	}
	wire := r.Proto()
	wire.Signature = []byte(minimalSignature)
	if _, err := FromProto(wire, group); err != nil {
		t.Fatalf("minimal DER signature: %v", err)
	}
	for _, sig := range [][]byte{
		{0x30, 6, 2, 1, 1, 2, 1, 0},          // zero s
		{0x30, 6, 2, 1, 1, 2, 1, 0xff},       // negative s
		{0x30, 9, 2, 1, 1, 2, 1, 1, 2, 1, 1}, // third integer inside the sequence
	} {
		wire.Signature = sig
		if _, err := FromProto(wire, group); err != ErrInvalid {
			t.Errorf("signature %x: got %v, want %v", sig, err, ErrInvalid)
		}
	}
}

func TestCreateRemoveSet(t *testing.T) {
	k := testKey(t)
	low, high := [32]byte{0x01}, [32]byte{0xff}
	ids := [][32]byte{high, low, high}
	original := slices.Clone(ids)
	r, err := k.NewDeviceRemove([16]byte{}, 0, k.ID(), ids)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids, original) {
		t.Fatal("modified the input set")
	}
	clear(ids)
	kept := r.Payload().GetDeviceRemove().KeepIds
	if len(kept) != 2 || !bytes.Equal(kept[0], low[:]) || !bytes.Equal(kept[1], high[:]) {
		t.Fatalf("keep IDs = %x", kept)
	}
}

func TestCreateInvalid(t *testing.T) {
	k, group := testKey(t), [16]byte{}
	for _, name := range []string{"", "\xff", strings.Repeat("é", 128)} {
		if _, err := k.NewDeviceAdd(group, 0, k.SPKI(), name); err == nil {
			t.Error("accepted an invalid device name")
		}
	}
	for _, item := range []*pb.Item{nil, {}, {Text: proto.String("\xff")}, {Text: proto.String("x"), Thumbnail: []byte{}}} {
		if _, err := k.NewItem(group, 0, Position{Seq: 1}, item); err != ErrInvalid {
			t.Errorf("invalid item: %v", err)
		}
	}
	if _, err := k.NewDelete(group, 0, Position{}, [32]byte{}); err != ErrInvalid {
		t.Errorf("zero sequence: %v", err)
	}
	ids := make([][32]byte, MaxPayloadSize/34+1)
	for i := range ids {
		binary.BigEndian.PutUint64(ids[i][:], uint64(i))
	}
	if _, err := k.NewDeviceRemove(group, 0, k.ID(), ids); err != ErrLimit {
		t.Errorf("oversized removal: %v", err)
	}
}

func TestOwnershipAndRefill(t *testing.T) {
	k, group := testKey(t), [16]byte{1}
	pos := Position{LogID: [16]byte{2}, Seq: 1}
	item := &pb.Item{Text: proto.String("original")}
	first, err := k.NewItem(group, 0, pos, item)
	if err != nil {
		t.Fatal(err)
	}
	second, err := k.NewItem(group, 0, pos, item)
	if err != nil || first.ID() == second.ID() || bytes.Equal(first.Payload().Nonce, second.Payload().Nonce) {
		t.Fatalf("expected independent nonces and record IDs: %v", err)
	}
	*item.Text = "changed"
	if first.Payload().GetItem().GetText() != "original" {
		t.Fatal("retained mutable item")
	}
	want := first.Proto()
	incoming := first.Proto()
	incoming.ProtoReflect().SetUnknown([]byte{0x20, 1})
	r, err := FromProto(incoming, group)
	if err != nil {
		t.Fatal(err)
	}
	clear(incoming.Header)
	clear(incoming.Payload)
	clear(incoming.Signature)
	clear(r.Header().DeviceId)
	clear(r.Payload().Nonce)
	clear(r.Proto().Header)
	if r.Verify(k.SPKI()) != nil || !proto.Equal(r.Proto(), want) || !proto.Equal(r.Payload(), first.Payload()) {
		t.Fatal("mutable fields or outer extensions retained")
	}
	if r.Verify(testKey(t).SPKI()) == nil {
		t.Fatal("accepted forwarding peer instead of author")
	}
	without := r.Proto()
	without.Payload = nil
	partial, err := FromProto(without, group)
	if err != nil || partial.Payload() != nil || partial.ID() != first.ID() || partial.Verify(k.SPKI()) != nil {
		t.Fatalf("stripped record: %v", err)
	}
	refill := partial.Proto()
	refill.Payload = second.Proto().Payload
	if _, err := FromProto(refill, group); err != ErrInvalid {
		t.Fatalf("wrong replacement payload: %v", err)
	}
	refill.Payload = want.Payload
	full, err := FromProto(refill, group)
	if err != nil || !proto.Equal(full.Proto(), want) || full.Verify(k.SPKI()) != nil {
		t.Fatalf("refilled record: %v", err)
	}
}

func TestInvalidInputs(t *testing.T) {
	group := [16]byte{}
	if _, err := FromProto(nil, group); err != ErrInvalid {
		t.Errorf("nil envelope: %v", err)
	}
	if _, err := Parse(make([]byte, (16<<20)+1), group); err != ErrLimit {
		t.Errorf("oversized envelope: %v", err)
	}
	spki := testKey(t).SPKI()
	if _, err := NewPairing(nil, spki, [32]byte{}, [32]byte{}); err == nil {
		t.Error("accepted missing old key")
	}
	if _, err := NewPairing(spki, nil, [32]byte{}, [32]byte{}); err == nil {
		t.Error("accepted missing new key")
	}
}
