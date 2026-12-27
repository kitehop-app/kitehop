package wire

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"

	"github.com/kitehop-app/kitehop/internal/manifest"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

func exchangeFilePacket(t *testing.T, p *pb.Packet) *pb.Packet {
	t.Helper()
	a, b := net.Pipe()
	defer b.Close()
	done := make(chan error, 1)
	go func() {
		defer a.Close()
		done <- New(a, File, 0).Write(p)
	}()
	got, err := New(b, File, 0).Read(false)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(got, p) {
		t.Fatal("file packet changed in transit")
	}
	return got
}

func TestFileRequestIndexPresence(t *testing.T) {
	// Both requests return zero from GetBlockIndex. Only an absent index
	// requests the manifest; an explicit zero requests the first block.
	id := bytes.Repeat([]byte{7}, 32)
	short := &pb.Packet{Body: &pb.Packet_FileRequest{FileRequest: &pb.FileRequest{RecordId: id[:31]}}}
	if err := Validate(File, short); err != Protocol {
		t.Fatalf("short record ID: %v", err)
	}
	for _, index := range []*uint32{nil, proto.Uint32(0), proto.Uint32(1)} {
		p := &pb.Packet{Body: &pb.Packet_FileRequest{FileRequest: &pb.FileRequest{
			RecordId: id, BlockIndex: index,
		}}}
		if err := Validate(Sync, p); err != Protocol {
			t.Fatalf("file request on sync stream: %v", err)
		}
		got := exchangeFilePacket(t, p).GetFileRequest()
		if (got.BlockIndex == nil) != (index == nil) || index != nil && got.GetBlockIndex() != *index {
			t.Fatal("lost file request index presence or value")
		}
	}
}

func TestFilePacketBoundaries(t *testing.T) {
	full := bytes.Repeat([]byte{0x5a}, manifest.BlockSize)
	last := []byte("tail")
	src, err := manifest.Build(io.MultiReader(bytes.NewReader(full), bytes.NewReader(last)), nil)
	if err != nil {
		t.Fatal(err)
	}
	p := exchangeFilePacket(t, &pb.Packet{Body: &pb.Packet_FileManifest{FileManifest: src.Bytes()}})
	dst, err := manifest.Parse(p.GetFileManifest(), src.Hash())
	if err != nil {
		t.Fatal(err)
	}
	for i, data := range [][]byte{full, last} {
		got := exchangeFilePacket(t, &pb.Packet{Body: &pb.Packet_FileBlock{FileBlock: data}})
		if err := dst.VerifyBlock(uint32(i), got.GetFileBlock()); err != nil {
			t.Fatal(err)
		}
	}
	maximum := make([]byte, manifest.MaxEncodedSize)
	binary.BigEndian.PutUint64(maximum, manifest.MaxSize)
	exchangeFilePacket(t, &pb.Packet{Body: &pb.Packet_FileManifest{FileManifest: maximum}})
	for _, oversized := range []*pb.Packet{
		{Body: &pb.Packet_FileManifest{FileManifest: append(maximum, 0)}},
		{Body: &pb.Packet_FileBlock{FileBlock: append(full, 0)}},
	} {
		if err := Validate(File, oversized); err != Limit {
			t.Fatalf("outbound: %v", err)
		}
		raw, err := proto.Marshal(oversized)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(File, raw); err != Limit {
			t.Fatalf("inbound: %v", err)
		}
	}
}

func TestInterruptedFileBlock(t *testing.T) {
	p := &pb.Packet{Body: &pb.Packet_FileBlock{FileBlock: make([]byte, MaxFragment+1)}}
	raw, err := proto.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var frames bytes.Buffer
	if err := writeFrames(&frames, raw); err != nil {
		t.Fatal(err)
	}
	// Break in the first header, between frames, in the next header and
	// immediately before the last byte. Never deliver a partial packet.
	for _, cut := range []int{2, 4 + MaxFragment, 6 + MaxFragment, frames.Len() - 1} {
		a, b := net.Pipe()
		done := make(chan error, 1)
		go func() {
			_, err := a.Write(frames.Bytes()[:cut])
			a.Close()
			done <- err
		}()
		got, err := New(b, File, 0).Read(false)
		b.Close()
		if writeErr := <-done; writeErr != nil || got != nil || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("cut at %d: write=%v read=%v delivered=%v", cut, writeErr, err, got != nil)
		}
	}
}
