package wire

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"testing/iotest"
	"time"

	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

func TestFrames(t *testing.T) {
	var b bytes.Buffer
	for _, n := range []int{1, MaxFragment, 2 * MaxFragment, 2*MaxFragment + 1, MaxPacket} {
		data := bytes.Repeat([]byte{77}, n)
		if err := writeFrames(&b, data); err != nil {
			t.Fatal(err)
		}
		frames := (n + MaxFragment - 1) / MaxFragment
		if b.Len() != n+4*frames || binary.BigEndian.Uint32(b.Bytes()[(frames-1)*(MaxFragment+4):]) != uint32((n-1)%MaxFragment+1) {
			t.Fatalf("bad last fragment at %d", n)
		}
		if err := writeFrames(&b, []byte{99}); err != nil {
			t.Fatal(err)
		}
		var r io.Reader = &b
		if n <= 2*MaxFragment {
			r = iotest.OneByteReader(r)
		}
		v, err := readFrames(r, nil, nil)
		if err != nil || !bytes.Equal(data, v) {
			t.Fatalf("size %d: %v", n, err)
		}
		v, err = readFrames(r, nil, nil)
		if err != nil || !bytes.Equal(v, []byte{99}) {
			t.Fatal(v, err)
		}
	}
}

func TestFrameErrors(t *testing.T) {
	for _, tt := range []struct {
		size uint32
		want error
	}{{0, Protocol}, {more + 1, Protocol}, {MaxFragment + 1, Limit}, {0xffffffff, Limit}, {1, io.ErrUnexpectedEOF}} {
		_, err := readFrames(bytes.NewReader(binary.BigEndian.AppendUint32(nil, tt.size)), nil, nil)
		if !errors.Is(err, tt.want) {
			t.Fatalf("%d: %v", tt.size, err)
		}
	}
	buf := bytes.NewBuffer(nil)
	if err := writeFrames(buf, make([]byte, MaxPacket)); err != nil {
		t.Fatal(err)
	}
	last := buf.Len() - MaxFragment - 4
	buf.Bytes()[last] |= 0x80
	_, err := readFrames(bytes.NewReader(buf.Bytes()[:last+4]), nil, nil)
	if !errors.Is(err, Limit) {
		t.Fatal(err)
	}
}

func TestRemoteErrorCodes(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	s := New(a, Sync, time.Second)
	for _, code := range []pb.ErrorCode{0, -1, 11, 256, pb.ErrorCode_ERROR_PROTOCOL, pb.ErrorCode_ERROR_FILE} {
		data, err := proto.Marshal(&pb.Packet{Body: &pb.Packet_Error{Error: code}})
		if err != nil {
			t.Fatal(err)
		}
		go writeFrames(b, data)
		var want error = Protocol
		if code == pb.ErrorCode_ERROR_PROTOCOL || code == pb.ErrorCode_ERROR_FILE {
			want = RemoteError{Code(code)}
		}
		if _, err := s.Read(false); err != want {
			t.Fatalf("code %d: got %v, want %v", code, err, want)
		}
	}
}

func TestPurposesAndLists(t *testing.T) {
	for _, k := range []Purpose{Sync, File, Pair, Result} {
		for s := pb.Signal(0); s < 9; s++ {
			p := &pb.Packet{Body: &pb.Packet_Signal{Signal: s}}
			want := s >= 1 && (k == Sync && s <= 6 || k == File && (s <= 4 || s == 7))
			if (Validate(k, p) == nil) != want {
				t.Fatal(k, s)
			}
		}
	}
	ids := &pb.IdPage{Purpose: pb.IdPurpose_IDS_FILES.Enum(), More: proto.Bool(true), RecordIds: [][]byte{make([]byte, 32)}}
	p := &pb.Packet{Body: &pb.Packet_Ids{Ids: ids}}
	var l lists
	if Validate(File, p) != Protocol || Validate(Sync, p) != nil || l.accept(p) != nil {
		t.Fatal("purpose")
	}
	ids.More = proto.Bool(false)
	if l.accept(p) != Protocol {
		t.Fatal("duplicate across pages")
	}
	ids.RecordIds = nil
	if l.accept(p) != Protocol {
		t.Fatal("empty trailing page")
	}
	ids.RecordIds = [][]byte{bytes.Repeat([]byte{7}, 32)}
	if l.accept(p) != nil || len(l) != 0 {
		t.Fatal("last page")
	}
	ids.More = nil
	if Validate(Sync, p) != Protocol {
		t.Fatal("missing more")
	}
}

func FuzzFrames(f *testing.F) {
	f.Add([]byte{0, 0, 0, 1, 9})
	f.Add([]byte{128, 1, 0, 0})
	f.Add([]byte{255, 255, 255, 255})
	f.Fuzz(func(t *testing.T, b []byte) {
		r := bytes.NewReader(b)
		data, err := readFrames(r, nil, nil)
		if err != nil {
			return
		}
		var out bytes.Buffer
		if writeFrames(&out, data) != nil || !bytes.Equal(out.Bytes(), b[:len(b)-r.Len()]) {
			t.Fatal("frame round trip")
		}
	})
}

func FuzzPacket(f *testing.F) {
	for _, p := range []*pb.Packet{
		{Body: &pb.Packet_Ids{Ids: &pb.IdPage{Purpose: pb.IdPurpose_IDS_LOG.Enum(), LogId: make([]byte, 16), More: proto.Bool(false)}}},
		{Body: &pb.Packet_Devices{Devices: &pb.DevicePage{Records: []*pb.Record{{Header: []byte{24, 1}, Signature: []byte{1}, Payload: []byte{}}}, More: proto.Bool(false)}}},
		{Body: &pb.Packet_Logs{Logs: &pb.LogPage{Entries: []*pb.LogEntry{{}}, More: proto.Bool(true)}}},
		{Body: &pb.Packet_Signal{Signal: pb.Signal_SIGNAL_CHECK_DEVICES}},
	} {
		b, _ := proto.Marshal(p)
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, k := range []Purpose{Sync, File, Pair, Result} {
			p, err := Parse(k, b)
			if err == nil {
				data, e := proto.Marshal(p)
				if e != nil {
					t.Fatal(e)
				}
				if _, e = Parse(k, data); e != nil {
					t.Fatal(e)
				}
			}
		}
	})
}
