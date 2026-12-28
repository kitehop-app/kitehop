package record

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"slices"

	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

// Position is allocated by the writer, sharing one sequence for items and deletes.
type Position struct {
	LogID [16]byte
	Seq   int64
}

func (k *Key) NewDeviceAdd(groupID [16]byte, timeMS int64, spki []byte, name string) (*Record, error) {
	add := &pb.DeviceAdd{Spki: bytes.Clone(spki), DeviceName: &name}
	return k.sign(groupID, timeMS, nil, pb.Kind_KIND_DEVICE_ADD, &pb.Payload{
		Body: &pb.Payload_DeviceAdd{DeviceAdd: add},
	})
}

func (k *Key) NewFutureDevice(groupID [16]byte, timeMS int64, spki []byte, name string) (*Record, error) {
	add := &pb.DeviceAdd{Spki: bytes.Clone(spki), FutureName: &name}
	return k.sign(groupID, timeMS, nil, pb.Kind_KIND_DEVICE_ADD, &pb.Payload{Body: &pb.Payload_DeviceAdd{DeviceAdd: add}})
}

func (k *Key) NewDeviceRemove(groupID [16]byte, timeMS int64, targetID [32]byte, keepIDs [][32]byte) (*Record, error) {
	ids := slices.Clone(keepIDs)
	slices.SortFunc(ids, func(a, b [32]byte) int { return bytes.Compare(a[:], b[:]) })
	ids = slices.Compact(ids)
	remove := &pb.DeviceRemove{TargetId: targetID[:]}
	for i := range ids {
		remove.KeepIds = append(remove.KeepIds, ids[i][:])
	}
	return k.sign(groupID, timeMS, nil, pb.Kind_KIND_DEVICE_REMOVE, &pb.Payload{
		Body: &pb.Payload_DeviceRemove{DeviceRemove: remove},
	})
}

func (k *Key) NewItem(groupID [16]byte, timeMS int64, pos Position, item *pb.Item) (*Record, error) {
	return k.NewScopedItem(groupID, timeMS, pos, item, nil)
}

func (k *Key) NewScopedItem(groupID [16]byte, timeMS int64, pos Position, item *pb.Item, admissions [][]byte) (*Record, error) {
	return k.signFor(groupID, timeMS, &pos, pb.Kind_KIND_ITEM, admissions, &pb.Payload{
		Body: &pb.Payload_Item{Item: proto.CloneOf(item)},
	})
}

func (k *Key) NewDelete(groupID [16]byte, timeMS int64, pos Position, recordID [32]byte) (*Record, error) {
	return k.sign(groupID, timeMS, &pos, pb.Kind_KIND_ITEM_DELETE, &pb.Payload{
		Body: &pb.Payload_Delete{Delete: &pb.Delete{RecordId: recordID[:]}},
	})
}

func (k *Key) sign(groupID [16]byte, timeMS int64, pos *Position, kind pb.Kind, p *pb.Payload) (*Record, error) {
	return k.signFor(groupID, timeMS, pos, kind, nil, p)
}
func (k *Key) signFor(groupID [16]byte, timeMS int64, pos *Position, kind pb.Kind, admissions [][]byte, p *pb.Payload) (*Record, error) {
	p.Nonce = make([]byte, 32)
	rand.Read(p.Nonce)
	if err := checkPayload(kind, p); err != nil {
		return nil, err
	}
	if proto.Size(p) > MaxPayloadSize {
		return nil, ErrLimit
	}
	payload, err := proto.Marshal(p)
	if err != nil {
		return nil, err
	}
	ph := sha256.Sum256(payload)
	h := &pb.Header{GroupId: groupID[:], DeviceId: k.id[:], Kind: &kind, TimeMs: &timeMS, PayloadHash: ph[:]}
	for _, id := range admissions {
		h.Admissions = append(h.Admissions, bytes.Clone(id))
	}
	if pos != nil {
		h.LogId, h.Seq = pos.LogID[:], &pos.Seq
	}
	if err := checkHeader(h, groupID); err != nil {
		return nil, err
	}
	header, err := proto.Marshal(h)
	if err != nil {
		return nil, err
	}
	z := digest(pSign, header)
	sig, err := ecdsa.SignASN1(rand.Reader, k.private, z[:])
	if err != nil {
		return nil, err
	}
	wire := &pb.Record{Header: header, Signature: sig, Payload: payload}
	return &Record{wire: wire, header: h, payload: p, id: sha256.Sum256(header)}, nil
}
