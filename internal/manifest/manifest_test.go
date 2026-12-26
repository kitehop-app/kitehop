package manifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"testing"
)

func mustHash(t *testing.T, text string) Hash {
	t.Helper()
	b, err := hex.DecodeString(text)
	if err != nil || len(b) != sha256.Size {
		t.Fatal(err)
	}
	return Hash(b)
}

func TestBuildAndParseKnownValues(t *testing.T) {
	empty, err := Build(bytes.NewReader(nil), nil)
	if err != nil || empty.Size() != 0 || empty.Blocks() != 0 {
		t.Fatal(empty, err)
	}
	if got, want := empty.Hash(), mustHash(t, "af5570f5a1810b7af78caf4bc70a660f0df51e42baf91d4de5b2328de0e83dfc"); got != want {
		t.Fatalf("empty hash %x", got)
	}
	m, err := Build(bytes.NewBufferString("abc"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := m.Hash(), mustHash(t, "e13dee54bfc1b26042c1fec4b1d8ef2054b22fa1ab1263adce665eb013f829d5"); got != want {
		t.Fatalf("manifest hash %x", got)
	}
	block, ok := m.BlockHash(0)
	if !ok || block != mustHash(t, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad") {
		t.Fatal(block, ok)
	}
	parsed, err := Parse(m.Bytes(), m.Hash())
	if err != nil || parsed.Size() != 3 || parsed.Blocks() != 1 || parsed.Hash() != m.Hash() {
		t.Fatal(parsed, err)
	}
}

func TestBuildBlockBoundariesAndCallbackLifetime(t *testing.T) {
	input := append(bytes.Repeat([]byte{1}, BlockSize), []byte{2, 3}...)
	var seen []Hash
	m, err := Build(bytes.NewReader(input), func(index uint32, block []byte) error {
		if cap(block) != len(block) {
			t.Fatal("callback can see another block's bytes")
		}
		seen = append(seen, sha256.Sum256(block))
		block[0] ^= 0xff
		return nil
	})
	if err != nil || m.Size() != uint64(len(input)) || m.Blocks() != 2 || len(seen) != 2 {
		t.Fatal(m, err, len(seen))
	}
	if err := m.VerifyBlock(0, input[:BlockSize]); err != nil {
		t.Fatal(err)
	}
	if err := m.VerifyBlock(1, input[BlockSize:]); err != nil {
		t.Fatal(err)
	}
	if err := m.VerifyBlock(1, []byte{2}); !errors.Is(err, ErrBlock) {
		t.Fatal(err)
	}
}

func TestBuildReadsExactMultiplesWithoutEmptyBlock(t *testing.T) {
	m, err := Build(bytes.NewReader(bytes.Repeat([]byte{3}, BlockSize)), nil)
	if err != nil || m.Blocks() != 1 || m.Size() != BlockSize {
		t.Fatal(m, err)
	}
}

func TestParseRejectsBoundsAndAliasing(t *testing.T) {
	if length, blocks, err := encodedLength(MaxSize); err != nil || length != MaxEncodedSize || blocks != MaxBlocks {
		t.Fatal(length, blocks, err)
	}
	if _, _, err := encodedLength(MaxSize + 1); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	m, err := Build(bytes.NewBufferString("abc"), nil)
	if err != nil {
		t.Fatal(err)
	}
	wire := m.Bytes()
	parsed, err := Parse(wire, m.Hash())
	if err != nil {
		t.Fatal(err)
	}
	wire[8] ^= 0xff
	if parsed.Hash() != m.Hash() || parsed.Bytes()[8] != m.Bytes()[8] {
		t.Fatal("parsed manifest aliases wire input")
	}
	if _, err := Parse(wire, m.Hash()); !errors.Is(err, ErrHash) {
		t.Fatal(err)
	}
	malformed := []byte{0, 0, 0, 0, 0, 0, 0, 1}
	if _, err := Parse(malformed, sha256.Sum256(malformed)); !errors.Is(err, ErrMalformed) {
		t.Fatal(err)
	}
	maximum := make([]byte, MaxEncodedSize)
	binary.BigEndian.PutUint64(maximum, MaxSize)
	parsed, err = Parse(maximum, sha256.Sum256(maximum))
	if err != nil || parsed.Size() != MaxSize || parsed.Blocks() != MaxBlocks {
		t.Fatal(parsed, err)
	}
	tooLarge := make([]byte, 8)
	binary.BigEndian.PutUint64(tooLarge, MaxSize+1)
	if _, err := Parse(tooLarge, sha256.Sum256(tooLarge)); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	oversized := make([]byte, MaxEncodedSize+1)
	if _, err := Parse(oversized, sha256.Sum256(oversized)); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
}

func TestBuildPropagatesReadAndCallbackErrors(t *testing.T) {
	readErr := errors.New("read failed")
	if _, err := Build(errorReader{err: readErr}, nil); !errors.Is(err, readErr) {
		t.Fatal(err)
	}
	callbackErr := errors.New("save failed")
	if _, err := Build(bytes.NewBufferString("x"), func(uint32, []byte) error { return callbackErr }); !errors.Is(err, callbackErr) {
		t.Fatal(err)
	}
	if _, err := Build(noProgress{}, nil); !errors.Is(err, io.ErrNoProgress) {
		t.Fatal(err)
	}
	partial := errors.Join(io.EOF, readErr)
	for _, tc := range []struct {
		name string
		err  error
		want error
	}{
		{"unexpected EOF", io.ErrUnexpectedEOF, io.ErrUnexpectedEOF},
		{"source error", readErr, readErr},
		{"partial failure", partial, partial},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			_, err := Build(&scriptedReader{chunks: []chunk{{data: []byte("bad"), err: tc.err}}}, func(uint32, []byte) error {
				called = true
				return nil
			})
			if err != tc.want || called {
				t.Fatalf("err=%v callback=%v", err, called)
			}
		})
	}
	m, err := Build(&scriptedReader{chunks: []chunk{{data: []byte("done"), err: io.EOF}}}, nil)
	if err != nil || m.Size() != 4 || m.Blocks() != 1 {
		t.Fatal(m, err)
	}
	m, err = Build(&scriptedReader{chunks: []chunk{{data: []byte("a")}, {data: []byte("b")}, {data: []byte("c"), err: io.EOF}}}, nil)
	if err != nil || m.Size() != 3 || m.Blocks() != 1 || m.VerifyBlock(0, []byte("abc")) != nil {
		t.Fatal(m, err)
	}
}

type errorReader struct{ err error }

func (r errorReader) Read([]byte) (int, error) { return 0, r.err }

type noProgress struct{}

func (noProgress) Read([]byte) (int, error) { return 0, nil }

type chunk struct {
	data []byte
	err  error
}

type scriptedReader struct{ chunks []chunk }

func (r *scriptedReader) Read(p []byte) (int, error) {
	if len(r.chunks) == 0 {
		return 0, io.EOF
	}
	c := r.chunks[0]
	r.chunks = r.chunks[1:]
	return copy(p, c.data), c.err
}

func TestVerifyBlockRangeAndContent(t *testing.T) {
	m, err := Build(bytes.NewBufferString("abc"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{nil, []byte("abd")} {
		if err := m.VerifyBlock(0, data); !errors.Is(err, ErrBlock) {
			t.Fatal(err)
		}
	}
	if err := m.VerifyBlock(1, []byte("abc")); !errors.Is(err, ErrBlock) {
		t.Fatal(err)
	}
}

func TestBytesRejectsInvalidInternalState(t *testing.T) {
	if (&Manifest{size: 1}).Bytes() != nil {
		t.Fatal("missing digest encoded")
	}
}

var _ io.Reader = errorReader{}
