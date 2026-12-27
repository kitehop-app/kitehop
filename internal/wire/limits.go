package wire

import "time"

// Frame, packet and page sizes are interoperability limits. A short shutdown
// budget keeps a best-effort error and TLS close from costing another frame.
const (
	MaxFragment      = 64 << 10
	MaxClipboardText = 1 << 20
	MaxClipboardPNG  = 4 << 20
	MaxPacket        = 16 << 20
	MaxDevices       = 256
	MaxEntries       = 4096
	MaxDrainBytes    = 64 << 10
	maxFileBlock     = 4 << 20
	maxFileManifest  = (8 << 20) + 8 // block hashes plus the file length
	ProgressTimeout  = 30 * time.Second
	CloseTimeout     = time.Second
)

// Local resource budgets, independent of page boundaries.
const (
	// Sixteen full pages leave room for years of device changes in a small
	// group. Bound large keep lists separately, even with very few records.
	MaxDeviceRecords = 16 * MaxDevices
	MaxDeviceBytes   = 2 * MaxPacket
	// Even a one-record page needs at most 12 extra bytes of protobuf
	// tags, lengths and more. Count unknown fields against this budget too.
	maxDeviceWireBytes = MaxDeviceBytes + 12*MaxDeviceRecords

	// A peer can report every removal. A separate group budget prevents
	// unrelated IDs from accumulating a full table for every past peer.
	MaxConfirmations = 16 * MaxDeviceRecords
	// LOG is not ID-sorted and needs a set. Allow 64 pages (8 MiB of keys).
	maxLogIDs = 64 * MaxEntries

	// Limit concurrent untrusted packet assembly before admission. Allow
	// many more established sessions (sync and file for up to 64 peers).
	MaxPending     = 32
	MaxConnections = 128
	// Match one full discovery cache, including addresses still dialing.
	MaxCandidates = 512
	// Apply backpressure rather than buffering a slow handler's entire feed.
	MaxQueuedEvents = 8
	// During alignment the reader must still reach the peer's control packets.
	MaxPausedPackets = 4096
	MaxPausedBytes   = 32 << 20
)
