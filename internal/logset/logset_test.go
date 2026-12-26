package logset

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"
	"testing"
)

func decode(t *testing.T, dst []byte, text string) {
	t.Helper()
	b, err := hex.DecodeString(text)
	if err != nil || len(b) != len(dst) {
		t.Fatalf("invalid %d-byte value %q", len(dst), text)
	}
	copy(dst, b)
}

func TestVectors(t *testing.T) {
	data, err := os.ReadFile("../../testdata/vectors/logset.json")
	if err != nil {
		t.Fatal(err)
	}
	type summaryVector struct {
		LogID      string `json:"log_id"`
		Contiguous int64  `json:"contiguous,string"`
		Digest     string
	}
	var vectors struct {
		Logs map[string]struct {
			summaryVector
			Rows []struct {
				Seq      int64  `json:"seq,string"`
				RecordID string `json:"record_id"`
			}
			IDs []string
		}
		Inventories []struct {
			Name      string
			Logs      []string
			Summaries []summaryVector
			Hash      string
		}
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.Logs) == 0 || len(vectors.Inventories) == 0 {
		t.Fatal("missing log or inventory vectors")
	}
	for name, tc := range vectors.Logs {
		t.Run(name, func(t *testing.T) {
			rows := make([]Row, len(tc.Rows))
			for i, r := range tc.Rows {
				rows[i].Seq = r.Seq
				decode(t, rows[i].RecordID[:], r.RecordID)
			}
			want := Summary{Contiguous: tc.Contiguous}
			decode(t, want.Digest[:], tc.Digest)
			wantIDs := make([][32]byte, len(tc.IDs))
			for i, id := range tc.IDs {
				decode(t, wantIDs[i][:], id)
			}
			original := slices.Clone(rows)
			got, ids := Summarize(rows)
			if got != want || !slices.Equal(ids, wantIDs) {
				t.Fatalf("got %+v, %x; want %+v, %x", got, ids, want, wantIDs)
			}
			if !slices.Equal(rows, original) {
				t.Fatal("Summarize modified its input")
			}
		})
	}
	for _, tc := range vectors.Inventories {
		t.Run(tc.Name, func(t *testing.T) {
			// Inline summaries can represent a long prefix without listing every row.
			summaries := tc.Summaries
			for _, name := range tc.Logs {
				summaries = append(summaries, vectors.Logs[name].summaryVector)
			}
			logs := make(map[[16]byte]Summary)
			for _, log := range summaries {
				var id [16]byte
				decode(t, id[:], log.LogID)
				s := Summary{Contiguous: log.Contiguous}
				decode(t, s.Digest[:], log.Digest)
				logs[id] = s
			}
			if got := InventoryHash(logs); hex.EncodeToString(got[:]) != tc.Hash {
				t.Fatalf("got %x, want %s", got, tc.Hash)
			}
		})
	}
}

func TestAcrossPageBoundary(t *testing.T) {
	const n = 4097
	rows := make([]Row, n)
	logs := make(map[[16]byte]Summary)
	var records, table []byte
	for i := range n {
		var id [32]byte
		binary.BigEndian.PutUint64(id[24:], uint64(n-i))
		rows[n-1-i] = Row{Seq: int64(i + 1), RecordID: id}
		records = append(records, id[:]...)

		var logID [16]byte
		binary.BigEndian.PutUint64(logID[8:], uint64(i))
		position := 1<<32 + int64(i)
		logs[logID] = Summary{Contiguous: position, Digest: id}
		table = append(table, logID[:]...)
		table = binary.BigEndian.AppendUint64(table, uint64(position))
		table = append(table, id[:]...)
	}
	got, ids := Summarize(append(rows, rows[0]))
	if got.Contiguous != n || got.Digest != sha256.Sum256(records) || len(ids) != n {
		t.Fatalf("unexpected summary %+v with %d IDs", got, len(ids))
	}
	if got, want := InventoryHash(logs), sha256.Sum256(table); got != want {
		t.Fatalf("got %x, want %x", got, want)
	}
}
