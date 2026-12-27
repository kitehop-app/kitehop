package wire

import (
	"testing"

	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

func TestClipboardRequiresNegotiation(t *testing.T) {
	clip := &pb.Clipboard{Sequence: 1, Kind: pb.Clipboard_TEXT, Data: []byte("hello")}
	p := &pb.Packet{Body: &pb.Packet_Clipboard{Clipboard: clip}}
	raw, err := proto.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []Purpose{Sync, File, Pair, Result, "kitehop/1.2/sync"} {
		if _, err := Parse(v, raw); err != Protocol {
			t.Fatal(v, err)
		}
	}
	if _, err := Parse(SyncRelay, raw); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		seq  uint64
		kind pb.Clipboard_Kind
		size int
		want error
	}{
		{0, pb.Clipboard_TEXT, 1, Protocol},
		{1, pb.Clipboard_NONE, 1, Protocol},
		{1, pb.Clipboard_TEXT, 0, Protocol},
		{1, pb.Clipboard_TEXT, MaxClipboardText, nil},
		{1, pb.Clipboard_TEXT, MaxClipboardText + 1, Limit},
		{1, pb.Clipboard_PNG, MaxClipboardPNG, nil},
		{1, pb.Clipboard_PNG, MaxClipboardPNG + 1, Limit},
		{1, pb.Clipboard_STORED, 0, nil},
		{1, pb.Clipboard_STORED, 1, Protocol},
		{1, pb.Clipboard_BUSY, 0, nil},
		{1, pb.Clipboard_INVALID, 1, Protocol},
		{1, 99, 0, Protocol},
	} {
		clip.Sequence, clip.Kind, clip.Data = tc.seq, tc.kind, make([]byte, tc.size)
		if got := Validate(SyncRelay, p); got != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}
