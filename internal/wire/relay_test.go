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
	for _, v := range []Purpose{Sync, File, Pair, Result, PairHistory, FileHistory, ResultHistory, "kitehop/1.3/sync", "kitehop/3.0/sync"} {
		if _, err := Parse(v, raw); err != Protocol {
			t.Fatal(v, err)
		}
	}
	if _, err := Parse(SyncChats, raw); err != nil {
		t.Fatal(err)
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

func TestLiveClipboardNegotiation(t *testing.T) {
	c := &pb.Clipboard{Sequence: 1}
	p := &pb.Packet{Body: &pb.Packet_Clipboard{Clipboard: c}}
	for _, k := range []pb.Clipboard_Kind{pb.Clipboard_ENABLE, pb.Clipboard_DISABLE, pb.Clipboard_COPY_TEXT, pb.Clipboard_COPY_PNG} {
		c.Kind = k
		if k >= pb.Clipboard_COPY_TEXT {
			c.Data = []byte{1}
			c.Target = 1
			c.Event = 2
		}
		if Validate(SyncRelay, p) != Protocol || Validate(SyncClipboard, p) != nil {
			t.Fatal(k)
		}
		c.Data = nil
		if k < pb.Clipboard_COPY_TEXT {
			c.Data = []byte{1}
		}
		if Validate(SyncClipboard, p) != Protocol {
			t.Fatal("unexpected data length")
		}
		c.Data = nil
	}
	c.Data = []byte{1}
	c.Target = 0
	if Validate(SyncClipboard, p) != Protocol {
		t.Fatal("no grant")
	}
	c.Target = 1
	c.Event = 0
	if Validate(SyncClipboard, p) != Protocol {
		t.Fatal("no event")
	}
	c.Event = 2
	c.Kind = pb.Clipboard_COPY_TEXT
	c.Data = make([]byte, MaxClipboardText+1)
	if Validate(SyncClipboard, p) != Limit {
		t.Fatal("unbounded text")
	}
}
