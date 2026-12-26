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
	if got, err := Parse(empty.Bytes(), empty.Hash()); err != nil || got.Blocks() != 0 || got.VerifyBlock(0, nil) != ErrBlock {
		t.Fatal(got, err)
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
		if index != uint32(len(seen)) {
			t.Fatalf("callback index %d, want %d", index, len(seen))
		}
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
	for i, want := range seen {
		if got, ok := m.BlockHash(uint32(i)); !ok || got != want {
			t.Fatalf("callback digest mismatch at %d", i)
		}
	}
	if m.VerifyBlock(0, input[:BlockSize-1]) != ErrBlock || m.VerifyBlock(1, input[BlockSize-1:]) != ErrBlock {
		t.Fatal("accepted a block of the wrong length")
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
	data := bytes.Repeat([]byte{3}, BlockSize)
	m, err := Build(bytes.NewReader(data), nil)
	if err != nil || m.Blocks() != 1 || m.Size() != BlockSize || m.VerifyBlock(0, data) != nil {
		t.Fatal(m, err)
	}
	if bounded, err := build(bytes.NewReader(data), nil, BlockSize); err != nil || bounded.Hash() != m.Hash() {
		t.Fatal(bounded, err)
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
	for _, data := range [][]byte{malformed, malformed[:7], make([]byte, 40), append(m.Bytes(), 0)} {
		if _, err := Parse(data, sha256.Sum256(data)); !errors.Is(err, ErrMalformed) {
			t.Fatalf("length %d: %v", len(data), err)
		}
	}
	maximum := make([]byte, MaxEncodedSize)
	binary.BigEndian.PutUint64(maximum, MaxSize)
	parsed, err = Parse(maximum, sha256.Sum256(maximum))
	if err != nil || parsed.Size() != MaxSize || parsed.Blocks() != MaxBlocks {
		t.Fatal(parsed, err)
	}
	tooLarge := make([]byte, 8)
	binary.BigEndian.PutUint64(tooLarge, MaxSize+1)
	if _, err := Parse(tooLarge, Hash{}); !errors.Is(err, ErrHash) {
		t.Fatal(err)
	}
	if _, err := Parse(tooLarge, sha256.Sum256(tooLarge)); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	oversized := make([]byte, MaxEncodedSize+1)
	if _, err := Parse(oversized, Hash{}); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	if _, err := Parse(oversized, sha256.Sum256(oversized)); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
}

func TestBuildPropagatesReadAndCallbackErrors(t *testing.T) {
	readErr := errors.New("read failed")
	if _, err := Build(nil, nil); !errors.Is(err, ErrMalformed) {
		t.Fatal(err)
	}
	r := &scriptedReader{chunks: []chunk{{data: make([]byte, BlockSize), err: readErr}}}
	if _, err := Build(r, func(uint32, []byte) error {
		t.Fatal("callback received data from a failed read")
		return nil
	}); err != readErr {
		t.Fatal(err)
	}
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

func TestBuildStopsAtFirstBytePastLimit(t *testing.T) {
	full := bytes.Repeat([]byte{1}, BlockSize)
	for _, tc := range []struct {
		name   string
		limit  uint64
		chunks []chunk
		reads  int
	}{
		{
			name:   "whole block",
			limit:  BlockSize,
			chunks: []chunk{{data: full}, {data: []byte{2}}},
			reads:  2,
		},
		{
			name:   "partial final block",
			limit:  BlockSize + 3,
			chunks: []chunk{{data: full}, {data: []byte{2, 3, 4}}, {data: []byte{5}}},
			reads:  3,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &scriptedReader{chunks: tc.chunks}
			calls := 0
			if _, err := build(r, func(uint32, []byte) error { calls++; return nil }, tc.limit); !errors.Is(err, ErrLimit) {
				t.Fatal(err)
			}
			if r.reads != tc.reads || calls != 1 {
				t.Fatalf("reads=%d callbacks=%d", r.reads, calls)
			}
		})
	}
}

func TestBuildPreservesReadErrorBeforeLimit(t *testing.T) {
	readErr := errors.New("source stopped")
	r := &scriptedReader{chunks: []chunk{
		{data: bytes.Repeat([]byte{1}, BlockSize)},
		{data: []byte{2}, err: readErr},
	}}
	calls := 0
	if _, err := build(r, func(uint32, []byte) error { calls++; return nil }, BlockSize); err != readErr {
		t.Fatal(err)
	}
	if r.reads != 2 || calls != 1 {
		t.Fatalf("reads=%d callbacks=%d", r.reads, calls)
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

type scriptedReader struct {
	chunks []chunk
	reads  int
}

func (r *scriptedReader) Read(p []byte) (int, error) {
	r.reads++
	if len(r.chunks) == 0 {
		return 0, io.EOF
	}
	c := r.chunks[0]
	r.chunks = r.chunks[1:]
	return copy(p, c.data), c.err
}

type invalidReader struct{ n int }

func (r invalidReader) Read([]byte) (int, error) { return r.n, nil }

func TestBuildRejectsInvalidReaderCounts(t *testing.T) {
	for _, n := range []int{-1, BlockSize + 1} {
		if _, err := Build(invalidReader{n: n}, nil); !errors.Is(err, ErrReader) {
			t.Fatalf("n=%d: %v", n, err)
		}
	}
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
