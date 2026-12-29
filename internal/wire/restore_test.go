package wire

import (
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
	"testing"
)

func TestRestoreOnlyOnConfirmation(t *testing.T) {
	for _, p := range []*pb.Packet{
		{Body: &pb.Packet_PairConfirm{PairConfirm: "Phone"}, RequestRestore: true},
		{Body: &pb.Packet_PairMatched{PairMatched: &pb.PairMatched{CanRestore: true}}},
	} {
		raw, err := proto.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Parse(PairHistory, raw)
		if err != nil || !proto.Equal(p, got) {
			t.Fatalf("lost pairing choice: %v", err)
		}
		if Validate(Sync, p) == nil {
			t.Fatal("accepted pairing data on sync")
		}
	}
	for _, p := range []*pb.Packet{
		{Body: &pb.Packet_PairMatched{PairMatched: &pb.PairMatched{}}, RequestRestore: true},
		{Body: &pb.Packet_PairNonce{PairNonce: make([]byte, 32)}, RequestRestore: true},
		{Body: &pb.Packet_PairConfirm{PairConfirm: ""}, RequestRestore: true},
	} {
		if Validate(Pair, p) == nil {
			t.Fatal("invalid restore request")
		}
	}
}
