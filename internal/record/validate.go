package record

import (
	"bytes"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/asn1"
	"math"
	"math/big"
	"strings"
	"unicode/utf8"

	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

const (
	MaxHeaderSize       = 4096
	MaxGrants           = 4096
	MaxScopedHeaderSize = MaxHeaderSize + MaxGrants*34
	MaxPayloadSize      = 2 << 20
	MaxTextSize         = 1 << 20
	MaxDeviceNameSize   = 255
	MaxMediaTypeSize    = 255
	MaxFileNameSize     = 1024
	MaxThumbnailSize    = 256 << 10
)

// CanAdvanceClock does not affect whether a record is accepted or sorted.
func CanAdvanceClock(nowMS, timeMS int64) bool {
	const skew = 600_000
	return nowMS > math.MaxInt64-skew || timeMS <= nowMS+skew
}

func validSignatureEncoding(sig []byte) bool {
	if len(sig) < 8 || len(sig) > 72 {
		return false
	}
	// Decode a sequence of integers: a struct would silently ignore extra fields.
	var scalars []*big.Int
	rest, err := asn1.Unmarshal(sig, &scalars)
	if err != nil || len(rest) != 0 || len(scalars) != 2 {
		return false
	}
	order := elliptic.P256().Params().N
	for _, v := range scalars {
		if v.Sign() <= 0 || v.Cmp(order) >= 0 {
			return false
		}
	}
	return true
}

func checkHeader(h *pb.Header, groupID [16]byte) error {
	if !bytes.Equal(h.GroupId, groupID[:]) || len(h.DeviceId) != sha256.Size ||
		h.GetKind() <= 0 || h.TimeMs == nil || len(h.PayloadHash) != sha256.Size {
		return ErrInvalid
	}
	if len(h.Admissions) > 0 && h.GetKind() != pb.Kind_KIND_ITEM {
		return ErrInvalid
	}
	if len(h.Admissions) > MaxGrants {
		return ErrLimit
	}
	for i, id := range h.Admissions {
		if len(id) != 32 || i > 0 && bytes.Compare(h.Admissions[i-1], id) >= 0 {
			return ErrInvalid
		}
	}
	if isDevice(h.GetKind()) {
		if h.LogId != nil || h.Seq != nil {
			return ErrInvalid
		}
	} else if len(h.LogId) != 16 || h.GetSeq() <= 0 {
		return ErrInvalid
	}
	return nil
}

func isDevice(kind pb.Kind) bool {
	return kind == pb.Kind_KIND_DEVICE_ADD || kind == pb.Kind_KIND_DEVICE_REMOVE
}

func DeviceName(a *pb.DeviceAdd) string {
	if a.GetFutureName() != "" {
		return a.GetFutureName()
	}
	return a.GetDeviceName()
}

func checkPayload(kind pb.Kind, p *pb.Payload) error {
	if len(p.GetNonce()) != 32 {
		return ErrInvalid
	}
	switch kind {
	case pb.Kind_KIND_DEVICE_ADD:
		add := p.GetDeviceAdd()
		if add == nil || (add.FutureName == nil) == (add.DeviceName == nil) {
			return ErrInvalid
		}
		if err := CheckDeviceName(DeviceName(add)); err != nil {
			return err
		}
		_, err := parsePublicKey(add.GetSpki())
		return err
	case pb.Kind_KIND_DEVICE_REMOVE:
		remove := p.GetDeviceRemove()
		if len(remove.GetTargetId()) != sha256.Size {
			return ErrInvalid
		}
		for i, id := range remove.KeepIds {
			if len(id) != sha256.Size || (i > 0 && bytes.Compare(remove.KeepIds[i-1], id) >= 0) {
				return ErrInvalid
			}
		}
	case pb.Kind_KIND_ITEM:
		return checkItem(p.GetItem())
	case pb.Kind_KIND_ITEM_DELETE:
		if len(p.GetDelete().GetRecordId()) != sha256.Size {
			return ErrInvalid
		}
	default:
		if p.Body != nil {
			return ErrInvalid
		}
	}
	return nil
}

func CheckDeviceName(name string) error {
	if len(name) > MaxDeviceNameSize {
		return ErrLimit
	}
	if name == "" || !utf8.ValidString(name) {
		return ErrInvalid
	}
	return nil
}

func checkItem(item *pb.Item) error {
	if item == nil {
		return ErrInvalid
	}
	if len(item.GetText()) > MaxTextSize || len(item.GetFileName()) > MaxFileNameSize ||
		len(item.GetMediaType()) > MaxMediaTypeSize || len(item.Thumbnail) > MaxThumbnailSize {
		return ErrLimit
	}
	if item.Text != nil && (item.GetText() == "" || !utf8.ValidString(item.GetText())) {
		return ErrInvalid
	}
	if item.ManifestHash == nil {
		if item.Text == nil || item.FileName != nil || item.MediaType != nil || item.Thumbnail != nil {
			return ErrInvalid
		}
		return nil
	}
	if len(item.ManifestHash) != sha256.Size || item.GetFileName() == "" || !utf8.ValidString(item.GetFileName()) ||
		(item.Thumbnail != nil && len(item.Thumbnail) == 0) {
		return ErrInvalid
	}
	typ, sub, ok := strings.Cut(item.GetMediaType(), "/")
	if !ok || !token(typ) || !token(sub) {
		return ErrInvalid
	}
	return nil
}

func token(s string) bool {
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			strings.ContainsRune("!#$%&'*+-.^_`|~", c)) {
			return false
		}
	}
	return s != ""
}

func matchesHash(data, want []byte) bool {
	h := sha256.Sum256(data)
	return subtle.ConstantTimeCompare(h[:], want) == 1
}
