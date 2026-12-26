package record

import (
	"bytes"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"

	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

type hexBytes []byte

func (b *hexBytes) UnmarshalText(text []byte) error {
	raw, err := hex.DecodeString(string(text))
	*b = raw
	return err
}

func loadVectors(t testing.TB, file string, dst any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "vectors", file+".json"))
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		t.Fatal(err)
	}
}

func TestVectors(t *testing.T) {
	var keys struct {
		Valid []struct {
			Private, SPKI hexBytes
			DeviceID      hexBytes `json:"device_id"`
			Certificates  []hexBytes
		}
		InvalidPrivate []hexBytes          `json:"invalid_private"`
		InvalidSPKI    map[string]hexBytes `json:"invalid_spki"`
	}
	loadVectors(t, "keys", &keys)
	t.Run("keys", func(t *testing.T) {
		for _, v := range keys.Valid {
			k, err := ParsePrivateKey(v.Private)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := k.Bytes()
			if err != nil || !bytes.Equal(raw, v.Private) || !bytes.Equal(k.SPKI(), v.SPKI) {
				t.Fatalf("key round trip: %v", err)
			}
			id, err := DeviceID(v.SPKI)
			if err != nil || id != [32]byte(v.DeviceID) || k.ID() != id {
				t.Fatalf("device ID = %x, %v", id, err)
			}
			for _, der := range v.Certificates {
				cert, err := x509.ParseCertificate(der)
				if err != nil {
					t.Fatal(err)
				}
				if got, err := DeviceID(cert.RawSubjectPublicKeyInfo); err != nil || got != id {
					t.Fatalf("reissued certificate ID = %x, %v", got, err)
				}
			}
		}
		for i, raw := range keys.InvalidPrivate {
			if _, err := ParsePrivateKey(raw); !errors.Is(err, ErrInvalid) {
				t.Errorf("invalid private key %d: got %v, want %v", i, err, ErrInvalid)
			}
		}
		for name, spki := range keys.InvalidSPKI {
			if _, err := DeviceID(spki); err == nil {
				t.Errorf("accepted %s as SPKI", name)
			}
		}
	})
	t.Run("records", func(t *testing.T) {
		key, err := ParsePrivateKey(keys.Valid[0].Private)
		if err != nil {
			t.Fatal(err)
		}
		var records recordVectors
		loadVectors(t, "records", &records)
		if !bytes.Equal(key.SPKI(), records.AuthorSPKI) {
			t.Fatal("wrong signing key")
		}
		for _, v := range records.Cases {
			t.Run(v.Name, func(t *testing.T) {
				v.check(t, [16]byte(records.GroupID), key)
			})
		}
	})
	t.Run("pairing", testPairingVectors)
	t.Run("clock", func(t *testing.T) {
		var clock struct {
			Cases []struct {
				NowMS    int64 `json:"now_ms,string"`
				TimeMS   int64 `json:"time_ms,string"`
				Advances bool
			}
		}
		loadVectors(t, "clock", &clock)
		for _, v := range clock.Cases {
			if CanAdvanceClock(v.NowMS, v.TimeMS) != v.Advances {
				t.Errorf("wrong clock decision for %+v", v)
			}
		}
	})
}

func testPairingVectors(t *testing.T) {
	var vectors struct {
		Prefixes  map[string]string
		Exporters struct {
			Group, Pair, Context string
			Length               int
		}
		Cases []struct {
			Name                                          string
			GroupID                                       hexBytes `json:"group_id"`
			RootID                                        hexBytes `json:"root_id"`
			OldSPKI                                       hexBytes `json:"old_spki"`
			NewSPKI                                       hexBytes `json:"new_spki"`
			NewNonce                                      hexBytes `json:"new_nonce"`
			OldNonce                                      hexBytes `json:"old_nonce"`
			GroupProof                                    hexBytes `json:"group_proof"`
			MatchesBaseline                               bool     `json:"matches_baseline"`
			Exporter, Ctx, Transcript, Commitment, Digest hexBytes
			Code                                          string
		}
		ShortCodes []struct {
			Digest hexBytes
			Code   string
		} `json:"short_codes"`
	}
	loadVectors(t, "pairing", &vectors)
	prefixes := map[string]string{"sign": pSign, "group": pGroup, "ctx": pCtx, "pair": pPair, "commit": pCommit, "code": pCode}
	if !maps.Equal(prefixes, vectors.Prefixes) {
		t.Fatal("wrong domain prefixes")
	}
	e := vectors.Exporters
	if e.Group != GroupExporterLabel || e.Pair != PairExporterLabel || e.Context != ExporterContext || e.Length != ExporterSize {
		t.Fatal("wrong exporter parameters")
	}
	for _, v := range vectors.Cases {
		t.Run(v.Name, func(t *testing.T) {
			group, exporter := [16]byte(v.GroupID), [32]byte(v.Exporter)
			ctx := PairContext(group, [32]byte(v.RootID))
			if ctx != [32]byte(v.Ctx) {
				t.Fatalf("ctx = %x", ctx)
			}
			id, err := DeviceID(v.OldSPKI)
			if err != nil || GroupProof(group, exporter, id) != [32]byte(v.GroupProof) {
				t.Fatalf("wrong group proof: %v", err)
			}
			pair, err := NewPairing(v.OldSPKI, v.NewSPKI, ctx, exporter)
			if err != nil || !bytes.Equal(pair.transcript, v.Transcript) {
				t.Fatalf("wrong transcript: %v", err)
			}
			rn, ro := [32]byte(v.NewNonce), [32]byte(v.OldNonce)
			if pair.Commitment(rn) != [32]byte(v.Commitment) || !pair.VerifyCommitment(rn, v.Commitment) ||
				pair.VerifyCommitment(rn, vectors.Cases[0].Commitment) != v.MatchesBaseline {
				t.Fatal("wrong commitment or comparison")
			}
			if digest(pCode, pair.transcript, rn[:], ro[:]) != [32]byte(v.Digest) || pair.Code(rn, ro) != v.Code {
				t.Fatal("wrong pairing digest or code")
			}
		})
	}
	for _, v := range vectors.ShortCodes {
		if code := shortCode([32]byte(v.Digest)); code != v.Code {
			t.Errorf("code = %s, want %s", code, v.Code)
		}
	}
}

type recordVectors struct {
	GroupID    hexBytes `json:"group_id"`
	AuthorSPKI hexBytes `json:"author_spki"`
	Cases      []recordVector
}

type recordVector struct {
	Name, Result string
	Wire         hexBytes
	Fill         *struct {
		Offset, Count int
		Byte          byte
	}
	RecordID    hexBytes `json:"record_id"`
	PayloadHash hexBytes `json:"payload_hash"`
	SignDigest  hexBytes `json:"sign_digest"`
	Kind        pb.Kind
	LogID       hexBytes `json:"log_id"`
	Seq         int64    `json:"seq,string"`
	TimeMS      int64    `json:"time_ms,string"`
	HasPayload  bool     `json:"has_payload"`
	Text        string
	Create      *struct {
		SPKI         hexBytes
		DeviceName   string     `json:"device_name"`
		TargetID     hexBytes   `json:"target_id"`
		KeepIDs      []hexBytes `json:"keep_ids"`
		Text         *string
		FileName     *string  `json:"file_name"`
		MediaType    *string  `json:"media_type"`
		ManifestHash hexBytes `json:"manifest_hash"`
		Thumbnail    hexBytes
		RecordID     hexBytes `json:"record_id"`
	}
}

func (v recordVector) expand() []byte {
	f := v.Fill
	if f == nil {
		return v.Wire
	}
	data := make([]byte, 0, len(v.Wire)+f.Count)
	data = append(data, v.Wire[:f.Offset]...)
	data = append(data, bytes.Repeat([]byte{f.Byte}, f.Count)...)
	return append(data, v.Wire[f.Offset:]...)
}

func (v recordVector) check(t *testing.T, group [16]byte, key *Key) {
	t.Helper()
	data := v.expand()
	r, err := Parse(data, group)
	switch v.Result {
	case "invalid", "limit":
		want := ErrInvalid
		if v.Result == "limit" {
			want = ErrLimit
		}
		if !errors.Is(err, want) {
			t.Fatalf("Parse = %v, want %v", err, want)
		}
		return
	case "signature", "ok":
		if err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown result %q", v.Result)
	}
	err = r.Verify(key.SPKI())
	if v.Result == "signature" {
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Verify = %v, want invalid signature", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	h, p := r.Header(), r.Payload()
	if r.ID() != [32]byte(v.RecordID) || !bytes.Equal(h.PayloadHash, v.PayloadHash) ||
		digest(pSign, r.wire.Header) != [32]byte(v.SignDigest) {
		t.Fatal("wrong record ID, payload hash or signing digest")
	}
	if h.GetKind() != v.Kind || h.GetTimeMs() != v.TimeMS || h.GetSeq() != v.Seq || !bytes.Equal(h.LogId, v.LogID) ||
		(p != nil) != v.HasPayload || (v.Text != "" && p.GetItem().GetText() != v.Text) {
		t.Fatal("wrong decoded fields")
	}
	var want pb.Record
	if err := (proto.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	forward, err := r.MarshalBinary()
	var got pb.Record
	if err != nil || proto.Unmarshal(forward, &got) != nil || !proto.Equal(&want, &got) || !proto.Equal(&want, r.Proto()) {
		t.Fatal("raw fields changed or outer extensions survived")
	}
	if v.Create != nil {
		v.checkCreation(t, group, key, r)
	}
}

func (v recordVector) checkCreation(t *testing.T, group [16]byte, key *Key, want *Record) {
	t.Helper()
	c := v.Create
	var r *Record
	var err error
	var pos Position
	if v.LogID != nil {
		pos = Position{LogID: [16]byte(v.LogID), Seq: v.Seq}
	}
	switch v.Kind {
	case pb.Kind_KIND_DEVICE_ADD:
		r, err = key.NewDeviceAdd(group, v.TimeMS, c.SPKI, c.DeviceName)
	case pb.Kind_KIND_DEVICE_REMOVE:
		var ids [][32]byte
		for _, id := range c.KeepIDs {
			ids = append(ids, [32]byte(id))
		}
		r, err = key.NewDeviceRemove(group, v.TimeMS, [32]byte(c.TargetID), ids)
	case pb.Kind_KIND_ITEM:
		r, err = key.NewItem(group, v.TimeMS, pos, &pb.Item{Text: c.Text, FileName: c.FileName,
			MediaType: c.MediaType, ManifestHash: c.ManifestHash, Thumbnail: c.Thumbnail})
	case pb.Kind_KIND_ITEM_DELETE:
		r, err = key.NewDelete(group, v.TimeMS, pos, [32]byte(c.RecordID))
	}
	if err != nil {
		t.Fatal(err)
	}
	got, err := FromProto(r.Proto(), group)
	if err != nil || got.Verify(key.SPKI()) != nil || got.ID() != r.ID() {
		t.Fatalf("new record did not round trip: %v", err)
	}
	// Normalize the random nonce and its dependent hash on decoded copies only.
	p, h := got.Payload(), got.Header()
	p.Nonce, h.PayloadHash = want.payload.Nonce, want.header.PayloadHash
	if !proto.Equal(p, want.payload) || !proto.Equal(h, want.header) {
		t.Fatal("new record differs from fixed example")
	}
}
