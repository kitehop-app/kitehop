package clipboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/relay"
)

// On enable or reconnect sample the change count only. Never import the
// existing clipboard into a new session, even after a service restart.
func run(parent context.Context, b Board, t http.RoundTripper, problem *atomic.Bool) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/clipboard-stream", nil)
	res, err := t.RoundTrip(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	id := res.Header.Get("KiteHop-Clipboard")
	if res.StatusCode != 200 || id == "" || ctx.Err() != nil {
		return
	}
	version, err := b.Version()
	if err != nil {
		return
	}
	problem.Store(false)
	var inbound atomic.Pointer[relay.Update]
	wake := make(chan struct{}, 1)
	go func() {
		defer cancel()
		d := json.NewDecoder(res.Body)
		for {
			var v relay.Update
			if d.Decode(&v) != nil {
				return
			}
			inbound.Store(&v)
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	}()

	var changed <-chan struct{}
	if source, ok := b.(interface{ Changed() <-chan struct{} }); ok {
		changed = source.Changed()
	}
	// macOS exposes a change count. Also check it on wake before a remote
	// write, in case the user has just copied something locally.
	tick := time.NewTicker(60 * time.Millisecond)
	defer tick.Stop()
	var serial uint64
	var waiting *relay.Update
	var observed uint64
	var at int64
	var reads, writes int
	var versionFailed bool
	for {
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-wake:
		case <-tick.C:
		}
		if ctx.Err() != nil {
			return
		}
		if v := inbound.Swap(nil); v != nil && v.Serial > serial {
			waiting = v
			writes = 0
		}
		current, err := b.Version()
		if err != nil {
			versionFailed = true
			problem.Store(true)
			continue
		}
		if versionFailed {
			versionFailed = false
			problem.Store(false)
		}
		if current != version {
			if observed != current || at == 0 {
				observed, at, reads = current, time.Now().UnixNano(), 0
			}
			if ctx.Err() != nil {
				return
			}
			kind, data, err := b.Read(current)
			if ctx.Err() != nil {
				return
			}
			// Windows can synthesize more formats after CloseClipboard.
			// Advancing just the local version keeps a newer inbound copy
			// eligible and does not publish a false local change.
			if errors.Is(err, relay.ErrOwnWrite) {
				version, at, reads = current, 0, 0
				problem.Store(false)
			} else {
				if err != nil {
					reads++
					if reads < 5 {
						continue
					}
					problem.Store(true)
					kind, data = "", nil
				} else {
					problem.Store(false)
				}
				// Expensive image conversion can finish after the next copy.
				if now, err := b.Version(); err != nil || now != current {
					continue
				}
				next, err := publish(ctx, t, id, api.ClipboardCopy{At: at, Kind: kind, Data: data})
				if err != nil {
					return
				}
				version, serial, at, reads = current, next, 0, 0
				// An inbound update may already be waiting after a read retry.
				if waiting == nil || waiting.Serial <= serial {
					waiting = nil
					continue
				}
			}
		}
		if waiting == nil || ctx.Err() != nil {
			continue
		}
		v, err := b.Write(version, waiting.Kind, waiting.Data)
		if err != nil {
			writes++
			if errors.Is(err, relay.ErrInvalid) || writes >= 5 {
				problem.Store(true)
				waiting = nil
			}
			continue
		}
		problem.Store(false)
		version, serial, waiting = v, waiting.Serial, nil
	}
}

func publish(parent context.Context, t http.RoundTripper, id string, c api.ClipboardCopy) (uint64, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	data, err := json.Marshal(c)
	if err != nil {
		return 0, err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/clipboard-copy", bytes.NewReader(data))
	req.Header.Set("KiteHop-Clipboard", id)
	req.Header.Set("Content-Type", "application/json")
	res, err := t.RoundTrip(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	// Zero is a valid boundary before the first update. Reject JSON null.
	var serial *uint64
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 64)).Decode(&serial) != nil || serial == nil {
		return 0, relay.ErrUnavailable
	}
	return *serial, nil
}
