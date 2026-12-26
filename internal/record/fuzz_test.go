package record

import (
	"crypto/sha256"
	"testing"

	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

func FuzzParse(f *testing.F) {
	var vectors recordVectors
	loadVectors(f, "records", &vectors)
	group := [16]byte(vectors.GroupID)
	for _, v := range vectors.Cases {
		if v.Fill != nil {
			continue
		}
		f.Add([]byte(v.Wire), false)
		var w pb.Record
		if proto.Unmarshal(v.Wire, &w) == nil && w.Payload != nil {
			f.Add(w.Payload, true)
		}
	}
	f.Fuzz(func(t *testing.T, data []byte, asPayload bool) {
		if asPayload {
			// Rebind mutated payloads so the hash check doesn't mask the decoder.
			sum := sha256.Sum256(data)
			header, err := proto.Marshal(&pb.Header{GroupId: group[:], DeviceId: make([]byte, 32),
				Kind: pb.Kind_KIND_ITEM.Enum(), LogId: group[:], Seq: proto.Int64(1),
				TimeMs: proto.Int64(0), PayloadHash: sum[:]})
			if err != nil {
				t.Fatal(err)
			}
			data, err = proto.Marshal(&pb.Record{Header: header, Signature: []byte(minimalSignature), Payload: data})
			if err != nil {
				t.Fatal(err)
			}
		}
		r, err := Parse(data, group)
		if err != nil {
			return
		}
		wire, err := r.MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		again, err := Parse(wire, group)
		if err != nil || r.ID() != again.ID() || !proto.Equal(r.Proto(), again.Proto()) {
			t.Fatalf("unstable round trip: %v", err)
		}
	})
}

func FuzzVerify(f *testing.F) {
	var vectors recordVectors
	loadVectors(f, "records", &vectors)
	group := [16]byte(vectors.GroupID)
	for _, v := range vectors.Cases {
		if v.Fill != nil {
			continue
		}
		var w pb.Record
		if proto.Unmarshal(v.Wire, &w) == nil {
			f.Add([]byte(vectors.AuthorSPKI), w.Header, w.Signature)
		}
	}
	f.Fuzz(func(t *testing.T, spki, header, sig []byte) {
		// Keep the signed header independent of the key and DER mutations.
		r, err := FromProto(&pb.Record{Header: header, Signature: sig}, group)
		if err != nil || r.Verify(spki) != nil {
			return
		}
		id, err := DeviceID(spki)
		if err != nil || id != [32]byte(r.Header().DeviceId) {
			t.Fatal("verified wrong author")
		}
	})
}
