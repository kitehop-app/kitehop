package wire

import (
	"bytes"
	"crypto/sha256"

	"github.com/kitehop-app/kitehop/internal/record"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

type Purpose string

const (
	Sync          Purpose = "kitehop/1.0/sync"
	SyncDeparture Purpose = "kitehop/2.1/sync"
	SyncChats     Purpose = "kitehop/2.0/sync"
	PairHistory   Purpose = "kitehop/2.0/pair"
	FileHistory   Purpose = "kitehop/2.0/file"
	ResultHistory Purpose = "kitehop/2.0/result"
	SyncClipboard Purpose = "kitehop/1.2/sync"
	SyncRelay     Purpose = "kitehop/1.1/sync"
	File          Purpose = "kitehop/1.0/file"
	Pair          Purpose = "kitehop/1.0/pair"
	Result        Purpose = "kitehop/1.0/result"
)

// Base is the connection slot. Versions of the same purpose compete
// for one live session, while the stream retains the negotiated version.
func (k Purpose) Base() Purpose {
	if k == FileHistory {
		return File
	}
	if k == ResultHistory {
		return Result
	}
	if k == PairHistory {
		return Pair
	}
	if k == SyncRelay || k == SyncClipboard || k == SyncChats || k == SyncDeparture {
		return Sync
	}
	return k
}

func (k Purpose) Valid() bool {
	b := k.Base()
	return b == Sync || b == File || b == Pair || b == Result
}
func (k Purpose) Grouped() bool { return k.Base() == Sync || k.Base() == File }
func (k Purpose) ScopedHistory() bool {
	return k == PairHistory || k == SyncDeparture || k == SyncChats || k == FileHistory || k == ResultHistory
}

func Parse(k Purpose, data []byte) (*pb.Packet, error) {
	if len(data) > MaxPacket {
		return nil, Limit
	}
	p := new(pb.Packet)
	if (proto.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(data, p) != nil {
		return nil, Protocol
	}
	return p, Validate(k, p)
}

func checkRecord(r *pb.Record, device bool) error {
	if len(r.GetHeader()) > record.MaxScopedHeaderSize || len(r.GetPayload()) > record.MaxPayloadSize {
		return Limit
	}
	var h pb.Header
	if len(r.GetHeader()) == 0 || len(r.GetSignature()) == 0 || proto.Unmarshal(r.Header, &h) != nil || h.GetKind() <= 0 {
		return Record
	}
	if len(r.Header) > record.MaxHeaderSize+34*len(h.Admissions) {
		return Limit
	}
	if (h.GetKind() <= pb.Kind_KIND_DEVICE_REMOVE) != device || (device && r.Payload == nil) {
		return Record
	}
	return nil
}

// Validate checks the envelope. Authentication and request-specific checks
// belong to the consumer of the packet.
func Validate(k Purpose, p *pb.Packet) error {
	if !k.Valid() || (p.GetRequestRestore() && p.GetPairConfirm() == "") {
		return Protocol
	}
	if c := p.GetChat(); c != nil {
		if c.Step >= pb.ChatControl_LEAVE && c.Step <= pb.ChatControl_DEPARTED {
			if k != SyncDeparture || len(c.Binding) != 32 || len(c.Sender) != 32 || len(c.MemberProof) < 8 || len(c.MemberProof) > 72 ||
				c.Port != 0 || c.Name != "" || c.Icon != "" || len(c.Spki)+len(c.Group)+len(c.Root)+len(c.Records)+len(c.Links)+len(c.Candidate) != 0 {
				return Protocol
			}
			return nil
		}
		if (k != SyncChats && k != SyncDeparture) || c.Step < pb.ChatControl_OFFER || c.Step > pb.ChatControl_WITHDRAWN || len(c.Binding) != 32 || len(c.Sender) != 32 || c.Port == 0 || c.Port > 65535 {
			return Protocol
		}
		if len(c.Name) > 255 || len(c.Icon) > 32 || len(c.Spki) > 256 || len(c.Records) > MaxDeviceRecords || proto.Size(c) > 1<<20 {
			return Limit
		}
		if c.Step == pb.ChatControl_WITHDRAWN {
			if len(c.Candidate) != 32 {
				return Protocol
			}
		} else if len(c.Candidate) > 0 {
			return Protocol
		}
		switch c.Step {
		case pb.ChatControl_OFFER, pb.ChatControl_ACCEPT, pb.ChatControl_GRANT:
			if len(c.Spki) != record.SPKISize || len(c.MemberProof) < 8 || len(c.MemberProof) > 72 {
				return Protocol
			}
		default:
			if len(c.Spki)+len(c.MemberProof) > 0 {
				return Protocol
			}
		}
		if len(c.Links) > MaxDevices || len(c.Links) > 0 && c.Step != pb.ChatControl_ADDRESS {
			return Protocol
		}
		for _, a := range c.Links {
			if len(a.GetPrimary()) != 32 || len(a.GetMember()) != 32 || len(a.GetPrimarySignature()) > 72 || len(a.GetMemberSignature()) > 72 {
				return Protocol
			}
		}
		if c.Step == pb.ChatControl_GRANT {
			if len(c.Group) != 16 || len(c.Root) != 32 || len(c.Records) == 0 {
				return Protocol
			}
			for _, r := range c.Records {
				if err := checkRecord(r, true); err != nil {
					return err
				}
			}
		} else if len(c.Group) != 0 || len(c.Root) != 0 || len(c.Records) != 0 {
			return Protocol
		}
		return nil
	}
	if k == SyncChats || k == SyncDeparture {
		k = SyncClipboard
	}
	if clip, ok := p.GetBody().(*pb.Packet_Clipboard); ok {
		if (k != SyncRelay && k != SyncClipboard) || clip.Clipboard.GetSequence() == 0 {
			return Protocol
		}
		c := clip.Clipboard
		if c.Kind == pb.Clipboard_COPY_TEXT || c.Kind == pb.Clipboard_COPY_PNG {
			if k != SyncClipboard || c.Target == 0 || c.Event == 0 {
				return Protocol
			}
		} else if c.Target != 0 || c.Event != 0 {
			return Protocol
		}
		switch c.Kind {
		case pb.Clipboard_ENABLE, pb.Clipboard_DISABLE:
			if k != SyncClipboard || len(c.Data) != 0 {
				return Protocol
			}
		case pb.Clipboard_TEXT, pb.Clipboard_PNG, pb.Clipboard_COPY_TEXT, pb.Clipboard_COPY_PNG:
			if len(c.Data) == 0 {
				return Protocol
			}
			if len(c.Data) > MaxClipboardPNG || (c.Kind == pb.Clipboard_TEXT || c.Kind == pb.Clipboard_COPY_TEXT) && len(c.Data) > MaxClipboardText {
				return Limit
			}
		case pb.Clipboard_STORED, pb.Clipboard_BUSY, pb.Clipboard_INVALID:
			if len(c.Data) != 0 {
				return Protocol
			}
		default:
			return Protocol
		}
		return nil
	}
	k = k.Base()
	var ok bool
	switch b := p.GetBody().(type) {
	case *pb.Packet_Error:
		ok = b.Error >= pb.ErrorCode_ERROR_PROTOCOL && b.Error <= pb.ErrorCode_ERROR_FILE
	case *pb.Packet_Signal:
		s := b.Signal
		ok = k.Grouped() && s >= pb.Signal_SIGNAL_NEED_ADDS && s <= pb.Signal_SIGNAL_DEVICES_OK ||
			k == Sync && (s == pb.Signal_SIGNAL_CHECK_LOGS || s == pb.Signal_SIGNAL_END) ||
			k == File && s == pb.Signal_SIGNAL_UNAVAILABLE
	case *pb.Packet_GroupProof:
		ok = k.Grouped() && len(b.GroupProof) == 32
	case *pb.Packet_Devices:
		d := b.Devices
		if d == nil || d.More == nil || d.GetMore() && len(d.Records) == 0 {
			return Protocol
		}
		if len(d.Records) > MaxDevices {
			return Limit
		}
		for _, r := range d.Records {
			if err := checkRecord(r, true); err != nil {
				return err
			}
		}
		ok = true
	case *pb.Packet_PairCtx:
		ok = k == Pair && len(b.PairCtx) == 32
	case *pb.Packet_PairCommit:
		ok = k == Pair && len(b.PairCommit) == 32
	case *pb.Packet_PairNonce:
		ok = k == Pair && len(b.PairNonce) == 32
	case *pb.Packet_PairConfirm:
		if k == Pair && len(b.PairConfirm) > record.MaxDeviceNameSize {
			return Limit
		}
		ok = k == Pair && record.CheckDeviceName(b.PairConfirm) == nil
	case *pb.Packet_PairMatched:
		ok = k == Pair && b.PairMatched != nil
	case *pb.Packet_PairQuery:
		ok = k == Result && len(b.PairQuery) == 32
	case *pb.Packet_PairResult:
		r := b.PairResult
		switch r.GetStatus() {
		case pb.PairStatus_PAIR_COMMITTED:
			ok = (k == Pair || k == Result) && len(r.GroupId) == 16
		case pb.PairStatus_PAIR_NOT_COMMITTED, pb.PairStatus_PAIR_INVALID:
			ok = k == Result && r.GroupId == nil
		}
	case *pb.Packet_InventoryHash:
		ok = k == Sync && len(b.InventoryHash) == 32
	case *pb.Packet_Logs:
		l := b.Logs
		if k != Sync || l == nil || l.More == nil || l.GetMore() && len(l.Entries) == 0 {
			return Protocol
		}
		if len(l.Entries) > MaxEntries {
			return Limit
		}
		for _, e := range l.Entries {
			if len(e.GetLogId()) != 16 || len(e.Digest) != 32 || e.Contiguous == nil || e.GetContiguous() < 0 {
				return Protocol
			}
		}
		ok = true
	case *pb.Packet_Ids:
		d := b.Ids
		if k != Sync || d == nil || d.More == nil || d.GetMore() && len(d.RecordIds) == 0 {
			return Protocol
		}
		if len(d.RecordIds) > MaxEntries {
			return Limit
		}
		if d.GetPurpose() < pb.IdPurpose_IDS_REMOVALS_APPLIED || d.GetPurpose() > pb.IdPurpose_IDS_FILES {
			return Protocol
		}
		if d.GetPurpose() == pb.IdPurpose_IDS_LOG {
			if len(d.LogId) != 16 {
				return Protocol
			}
		} else if d.LogId != nil {
			return Protocol
		}
		for _, id := range d.RecordIds {
			if len(id) != 32 {
				return Protocol
			}
		}
		ok = true
	case *pb.Packet_Record:
		if k != Sync {
			return Protocol
		}
		return checkRecord(b.Record, false)
	case *pb.Packet_FileRequest:
		ok = k == File && len(b.FileRequest.GetRecordId()) == 32
	case *pb.Packet_FileManifest:
		if k == File && len(b.FileManifest) > maxFileManifest {
			return Limit
		}
		ok = k == File
	case *pb.Packet_FileBlock:
		if k == File && len(b.FileBlock) > maxFileBlock {
			return Limit
		}
		ok = k == File
	}
	if !ok {
		return Protocol
	}
	var single lists
	return single.accept(p)
}

// The independent lists share a stream, not a cursor. LOG is ordered by
// sequence (not available here); only uniqueness can be checked on the wire.
type lists map[pb.IdPurpose]*cursor

const (
	devices pb.IdPurpose = -1
	logs    pb.IdPurpose = -2
)

type cursor struct {
	last             []byte
	logID            [16]byte
	seen             map[[32]byte]bool
	count, wireBytes int
}

func (m *lists) accept(p *pb.Packet) error {
	return m.acceptSize(p, proto.Size(p))
}

func (m *lists) acceptSize(p *pb.Packet, size int) error {
	var key pb.IdPurpose
	var n int
	var more bool
	switch {
	case p.GetDevices() != nil:
		key, n, more = devices, len(p.GetDevices().Records), p.GetDevices().GetMore()
	case p.GetLogs() != nil:
		key, n, more = logs, len(p.GetLogs().Entries), p.GetLogs().GetMore()
	case p.GetIds() != nil:
		key, n, more = p.GetIds().GetPurpose(), len(p.GetIds().RecordIds), p.GetIds().GetMore()
	default:
		return nil
	}
	c := (*m)[key]
	if c == nil {
		c = new(cursor)
		if key == pb.IdPurpose_IDS_LOG {
			c.logID = [16]byte(p.GetIds().LogId)
			c.seen = make(map[[32]byte]bool)
		}
	} else if n == 0 || key == pb.IdPurpose_IDS_LOG && c.logID != [16]byte(p.GetIds().LogId) {
		return Protocol
	}
	switch key {
	case devices:
		if n > MaxDeviceRecords-c.count || size > maxDeviceWireBytes-c.wireBytes ||
			more && (n == MaxDeviceRecords-c.count || size == maxDeviceWireBytes-c.wireBytes) {
			return Limit
		}
		c.count += n
		c.wireBytes += size
	case pb.IdPurpose_IDS_LOG:
		if n > maxLogIDs-len(c.seen) || more && n == maxLogIDs-len(c.seen) {
			return Limit
		}
	}
	for i := 0; i < n; i++ {
		var id []byte
		switch key {
		case devices:
			h := sha256.Sum256(p.GetDevices().Records[i].Header)
			id = h[:]
		case logs:
			id = p.GetLogs().Entries[i].LogId
		default:
			id = p.GetIds().RecordIds[i]
		}
		if c.seen != nil {
			if c.seen[[32]byte(id)] {
				return Protocol
			}
			c.seen[[32]byte(id)] = true
		} else {
			if bytes.Compare(c.last, id) >= 0 {
				return Protocol
			}
			c.last = id
		}
	}
	if more {
		if *m == nil {
			*m = make(lists)
		}
		c.last = bytes.Clone(c.last)
		(*m)[key] = c
	} else {
		delete(*m, key)
	}
	return nil
}
