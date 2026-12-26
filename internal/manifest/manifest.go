// Package manifest validates the content map for one file attachment.
package manifest

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"io"
)

const (
	// BlockSize is the byte size of every block except the final one.
	BlockSize = 4 << 20
	// MaxSize is the largest attachment this version accepts.
	MaxSize uint64 = 1 << 40
	// MaxBlocks follows from MaxSize and BlockSize.
	MaxBlocks = uint32(MaxSize / BlockSize)
	// MaxEncodedSize bounds a manifest before parsing its declared size.
	MaxEncodedSize = 8 + int(MaxBlocks)*sha256.Size
)

var (
	ErrLimit     = errors.New("manifest: size limit exceeded")
	ErrMalformed = errors.New("manifest: malformed")
	ErrHash      = errors.New("manifest: hash mismatch")
	ErrBlock     = errors.New("manifest: invalid block")
	ErrReader    = errors.New("manifest: invalid reader")
)

// Hash is a SHA-256 digest.
type Hash [sha256.Size]byte

// Manifest records the size and immutable digest of every source block.
type Manifest struct {
	size   uint64
	blocks []Hash
}

// BlockFunc receives a complete source block after its digest has been
// captured. The slice is reused by Build after f returns.
type BlockFunc func(index uint32, block []byte) error

// Build reads a source once, in BlockSize chunks. It retains digests only, so
// callers can persist each block through f without retaining the whole file.
func Build(r io.Reader, f BlockFunc) (Manifest, error) {
	return build(r, f, MaxSize)
}

func build(r io.Reader, f BlockFunc, limit uint64) (Manifest, error) {
	if r == nil {
		return Manifest{}, ErrMalformed
	}
	buf := make([]byte, BlockSize)
	var m Manifest
	for {
		block := buf
		if remaining := limit - m.size; remaining < uint64(len(block)) {
			block = buf[:int(remaining+1)]
		}
		n, err := readBlock(r, block)
		if err != nil && err != io.EOF {
			return Manifest{}, err
		}
		if n != 0 {
			if uint64(n) > limit-m.size {
				return Manifest{}, ErrLimit
			}
			block = block[:n:n]
			m.blocks = append(m.blocks, sha256.Sum256(block))
			m.size += uint64(n)
			if f != nil {
				if callbackErr := f(uint32(len(m.blocks)-1), block); callbackErr != nil {
					return Manifest{}, callbackErr
				}
			}
		}
		if err != nil {
			return m, nil
		}
	}
}

func readBlock(r io.Reader, buf []byte) (int, error) {
	var n, empty int
	for n < len(buf) {
		read, err := r.Read(buf[n:])
		if read < 0 || read > len(buf)-n {
			return n, ErrReader
		}
		if read > 0 {
			n += read
			empty = 0
		}
		if err != nil {
			return n, err
		}
		if read == 0 {
			empty++
			if empty == 100 {
				return n, io.ErrNoProgress
			}
		}
	}
	return n, nil
}

// Parse verifies want before interpreting the declared size or copying hashes.
func Parse(data []byte, want Hash) (Manifest, error) {
	if len(data) > MaxEncodedSize {
		return Manifest{}, ErrLimit
	}
	got := sha256.Sum256(data)
	if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		return Manifest{}, ErrHash
	}
	if len(data) < 8 {
		return Manifest{}, ErrMalformed
	}
	size := binary.BigEndian.Uint64(data[:8])
	length, blocks, err := encodedLength(size)
	if err != nil {
		return Manifest{}, err
	}
	if len(data) != length {
		return Manifest{}, ErrMalformed
	}
	m := Manifest{size: size, blocks: make([]Hash, blocks)}
	for i := range m.blocks {
		copy(m.blocks[i][:], data[8+i*sha256.Size:8+(i+1)*sha256.Size])
	}
	return m, nil
}

// Size returns the source byte count.
func (m Manifest) Size() uint64 { return m.size }

// Blocks returns the number of complete and final blocks in the source.
func (m Manifest) Blocks() uint32 { return uint32(len(m.blocks)) }

// BlockHash returns a copy of the digest for index.
func (m Manifest) BlockHash(index uint32) (Hash, bool) {
	if uint64(index) >= uint64(len(m.blocks)) {
		return Hash{}, false
	}
	return m.blocks[index], true
}

// Bytes encodes the exact wire manifest. Its result never aliases m.
func (m Manifest) Bytes() []byte {
	length, blocks, err := encodedLength(m.size)
	if err != nil || int(blocks) != len(m.blocks) {
		return nil
	}
	data := make([]byte, length)
	binary.BigEndian.PutUint64(data[:8], m.size)
	for i, hash := range m.blocks {
		copy(data[8+i*sha256.Size:8+(i+1)*sha256.Size], hash[:])
	}
	return data
}

// Hash returns the digest the signed item stores for this manifest.
func (m Manifest) Hash() Hash { return sha256.Sum256(m.Bytes()) }

// VerifyBlock checks an incoming block's index, expected length and digest.
func (m Manifest) VerifyBlock(index uint32, data []byte) error {
	hash, ok := m.BlockHash(index)
	if !ok || len(data) != m.blockLength(index) {
		return ErrBlock
	}
	got := sha256.Sum256(data)
	if subtle.ConstantTimeCompare(got[:], hash[:]) != 1 {
		return ErrBlock
	}
	return nil
}

func (m Manifest) blockLength(index uint32) int {
	if index+1 < uint32(len(m.blocks)) {
		return BlockSize
	}
	return int(m.size - uint64(index)*BlockSize)
}

func encodedLength(size uint64) (int, uint32, error) {
	if size > MaxSize {
		return 0, 0, ErrLimit
	}
	blocks := uint32(size / BlockSize)
	if size%BlockSize != 0 {
		blocks++
	}
	return 8 + int(blocks)*sha256.Size, blocks, nil
}
