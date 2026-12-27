package wire

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"testing/synctest"

	"github.com/kitehop-app/kitehop/internal/manifest"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

func exchangeFilePacket(t *testing.T, p *pb.Packet) *pb.Packet {
	t.Helper()
	if err := Validate(Sync, p); err != Protocol {
		t.Fatalf("%T on sync stream: %v", p.Body, err)
	}
	a, b := net.Pipe()
	done := make(chan error, 1)
	go func() {
		err := New(a, File, 0).Write(p)
		a.Close()
		done <- err
	}()
	got, readErr := New(b, File, 0).Read(false)
	b.Close()
	if writeErr := <-done; readErr != nil || writeErr != nil {
		t.Fatalf("%T: read=%v write=%v", p.Body, readErr, writeErr)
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
	for _, n := range []int{31, 33} {
		bad := &pb.Packet{Body: &pb.Packet_FileRequest{FileRequest: &pb.FileRequest{RecordId: make([]byte, n)}}}
		if err := Validate(File, bad); err != Protocol {
			t.Fatalf("%d-byte record ID: %v", n, err)
		}
	}
	for _, index := range []*uint32{nil, proto.Uint32(0), proto.Uint32(1)} {
		p := &pb.Packet{Body: &pb.Packet_FileRequest{FileRequest: &pb.FileRequest{
			RecordId: id, BlockIndex: index,
		}}}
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
		if err := Validate(Sync, oversized); err != Protocol {
			t.Fatalf("%T on sync stream: %v", oversized.Body, err)
		}
		if err := Validate(File, oversized); err != Limit {
			t.Fatalf("outbound %T: %v", oversized.Body, err)
		}
		raw, err := proto.Marshal(oversized)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(File, raw); err != Limit {
			t.Fatalf("inbound %T: %v", oversized.Body, err)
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
	// Break in and immediately after each header, between frames and
	// before the last byte. Never deliver a partial packet.
	second := 4 + MaxFragment
	for _, cut := range []int{2, 4, second, second + 2, second + 4, frames.Len() - 1} {
		synctest.Test(t, func(t *testing.T) {
			a, b := net.Pipe()
			done := make(chan error, 1)
			go func() {
				_, err := a.Write(frames.Bytes()[:cut])
				// Wait for the next read. Closing a pipe earlier can make
				// SetReadDeadline fail before the reader sees EOF.
				synctest.Wait()
				a.Close()
				done <- err
			}()
			got, err := New(b, File, 0).Read(false)
			b.Close()
			if writeErr := <-done; writeErr != nil || got != nil || !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("cut at %d: write=%v read=%v delivered=%v", cut, writeErr, err, got != nil)
			}
		})
	}
}
