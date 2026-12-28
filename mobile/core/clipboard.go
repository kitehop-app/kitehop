package core

import (
	"bytes"
	"time"

	"github.com/kitehop-app/kitehop/internal/relay"
)

// SetRelay grants only a foreground lease. The native host disables it
// whenever inactive and samples the system pasteboard version on entry.
func (d *Device) SetRelay(enabled bool) error {
	if !d.begin() {
		return errClosed
	}
	defer d.ops.Done()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed() {
		return errClosed
	}
	if !enabled {
		if d.lease != nil {
			d.lease.Close()
			d.lease = nil
		}
		return nil
	}
	if d.lease == nil {
		l, err := d.server.Primary().OpenClipboard(d.ctx)
		if err != nil {
			return errUnavailable
		}
		d.lease = l
	}
	return nil
}

// CopyNow replaces a pending offer in memory. No chat history, file or
// durable queue is involved. Empty kind fences unsupported changes.
func (d *Device) CopyNow(kind string, data []byte) error {
	if !d.begin() {
		return errClosed
	}
	defer d.ops.Done()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.lease == nil || d.closed() {
		return errUnavailable
	}
	if _, err := d.lease.Copy(time.Now().UnixNano(), relay.Kind(kind), bytes.Clone(data)); err != nil {
		return errInput
	}
	return nil
}

// TakeCopy consumes the latest unseen change. The first byte is the
// format tag (1 for UTF-8, 2 for PNG). A single zero byte represents no change on both native bridges.
func (d *Device) TakeCopy() ([]byte, error) {
	if !d.begin() {
		return nil, errClosed
	}
	defer d.ops.Done()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed() {
		return nil, errClosed
	}
	if d.lease == nil {
		return []byte{0}, nil
	}
	v := d.lease.Take()
	if v == nil {
		return []byte{0}, nil
	}
	var tag byte
	switch v.Kind {
	case relay.Text:
		tag = 1
	case relay.PNG:
		tag = 2
	default:
		return []byte{0}, nil
	}
	return append([]byte{tag}, v.Data...), nil
}
