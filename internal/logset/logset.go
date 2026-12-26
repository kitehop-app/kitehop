// Package logset summarizes verified message headers for synchronization.
package logset

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"maps"
	"slices"
)

type Row struct {
	Seq      int64
	RecordID [32]byte
}

type Summary struct {
	Contiguous int64
	Digest     [32]byte
}

// Summarize returns one log's summary and distinct record IDs in (seq, ID) order.
// Rows must come from verified headers, with positive sequence numbers.
func Summarize(rows []Row) (Summary, [][32]byte) {
	ordered := slices.Clone(rows)
	slices.SortFunc(ordered, func(a, b Row) int {
		if c := cmp.Compare(a.Seq, b.Seq); c != 0 {
			return c
		}
		return bytes.Compare(a.RecordID[:], b.RecordID[:])
	})

	var summary Summary
	seen := make(map[[32]byte]bool, len(ordered))
	ids := make([][32]byte, 0, len(ordered))
	h := sha256.New()
	for _, row := range ordered {
		if seen[row.RecordID] {
			continue
		}
		seen[row.RecordID] = true
		if row.Seq-summary.Contiguous == 1 {
			summary.Contiguous = row.Seq
		}
		// A gap stops the contiguous prefix, not the digest.
		h.Write(row.RecordID[:])
		ids = append(ids, row.RecordID)
	}
	h.Sum(summary.Digest[:0])
	return summary, ids
}

// InventoryHash hashes the nonempty logs in byte order of their log IDs.
func InventoryHash(logs map[[16]byte]Summary) [32]byte {
	keys := slices.SortedFunc(maps.Keys(logs), func(a, b [16]byte) int {
		return bytes.Compare(a[:], b[:])
	})
	empty := sha256.Sum256(nil)
	h := sha256.New()
	var position [8]byte
	for _, id := range keys {
		s := logs[id]
		if s.Contiguous == 0 && subtle.ConstantTimeCompare(s.Digest[:], empty[:]) == 1 {
			continue
		}
		binary.BigEndian.PutUint64(position[:], uint64(s.Contiguous))
		h.Write(id[:])
		h.Write(position[:])
		h.Write(s.Digest[:])
	}
	var digest [32]byte
	h.Sum(digest[:0])
	return digest
}
