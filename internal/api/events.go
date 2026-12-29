package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/kitehop-app/kitehop/internal/discovery"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/syncer"
	"github.com/kitehop-app/kitehop/internal/wire"
)

const networkDelay = 10 * time.Second

type Event struct {
	Type    string   `json:"type"`
	Restore bool     `json:"restore,omitempty"`
	ID      string   `json:"id,omitempty"`
	Message *Message `json:"message,omitempty"`
	Prompt  string   `json:"prompt,omitempty"`
	Code    string   `json:"code,omitempty"`
	Name    string   `json:"name,omitempty"`
	Error   string   `json:"error,omitempty"`
}

// A slow reader must not stall the node or other readers. Overflow asks that
// reader to fetch a fresh snapshot. Interactive prompts never use this queue.
type events struct {
	revision     uint64
	mu           sync.Mutex
	listeners    map[chan Event]bool
	found        []discovery.Event
	offlineSince time.Time
}

func (e *events) start(n *node.Node, stopped func()) {
	e.listeners = make(map[chan Event]bool)

	e.devices(n)
	go func() {
		defer stopped()
		for change := range n.Events() {
			switch change.Kind {
			case node.Discovery:
				e.discovered(change.Discovery)
			case node.Refresh, node.DevicesChanged:
				e.devices(n)
				if change.Kind == node.Refresh {
					e.notify(Event{Type: "refresh"})
				} else {
					e.notify(Event{Type: "devices"})
				}
			case node.RelayChanged:
				e.notifyUntil(Event{Type: "relay"}, change.Retired)
			case node.FilesChanged:
				e.notifyUntil(Event{Type: "files"}, change.Retired)
			case node.MessageChanged:
				m := change.Message
				switch m.Kind {
				case syncer.Refresh:
					e.notifyUntil(Event{Type: "refresh"}, change.Retired)
				case syncer.Deleted:
					e.notifyUntil(Event{Type: "deleted", ID: id(m.ID)}, change.Retired)
				default:
					if !m.Missing {
						e.notifyUntil(Event{Type: "message", ID: id(m.ID)}, change.Retired)
					}
				}
			}
		}
	}()
}

func (e *events) devices(n *node.Node) {
	missing := false
	for _, d := range n.Devices() {
		if d.Current && d.ID != n.ID() {
			missing = !d.Online
			if d.Online {
				break
			}
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !missing {
		e.offlineSince = time.Time{}
	} else if e.offlineSince.IsZero() {
		e.offlineSince = time.Now()
	}
}

func (e *events) offline() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return !e.offlineSince.IsZero() && time.Since(e.offlineSince) >= networkDelay
}

func (e *events) discovered(d discovery.Event) {
	if d.Kind == discovery.Published {
		return
	}
	e.mu.Lock()
	e.found = slices.DeleteFunc(e.found, func(old discovery.Event) bool {
		return old.Instance == d.Instance && old.Host == d.Host
	})
	if d.Kind != discovery.Lost && len(d.Addresses) > 0 {
		if len(e.found) == wire.MaxCandidates {
			e.found = slices.Delete(e.found, 0, 1)
		}
		d.Addresses = slices.Clone(d.Addresses[:min(16, len(d.Addresses))])
		e.found = append(e.found, d)
	}
	e.mu.Unlock()
	e.notify(Event{Type: "addresses"})
}

// Prefer newly discovered devices and count each distinct address once.
func (e *events) candidates() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var result []string
	seen := make(map[string]bool)
	for _, d := range slices.Backward(e.found) {
		for _, addr := range d.Addresses {
			if !addr.IsValid() || addr.Port() == 0 {
				continue
			}
			key := addr.String()
			if !seen[key] {
				seen[key] = true
				result = append(result, key)
				if len(result) == wire.MaxCandidates {
					return result
				}
			}
		}
	}
	return result
}

func (e *events) subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 64)
	e.mu.Lock()
	e.listeners[ch] = true
	e.mu.Unlock()
	return ch, func() { e.mu.Lock(); delete(e.listeners, ch); e.mu.Unlock() }
}

func (e *events) notify(v Event) {
	e.notifyUntil(v, nil)
}

func (e *events) notifyUntil(v Event, retired <-chan struct{}) {
	e.mu.Lock()
	defer e.mu.Unlock()
	// Check under the subscription lock. A new subscriber must not pick
	// up queued IDs from the previous identity.
	select {
	case <-retired:
		return
	default:
	}
	switch v.Type {
	case "message", "deleted", "files", "refresh", "devices":
		e.revision++
	}
	for ch := range e.listeners {
		select {
		case ch <- v:
		default:
			for len(ch) > 0 {
				select {
				case <-ch:
				default:
				}
			}
			ch <- Event{Type: "refresh"}
		}
	}
}

type stream func(Event) error

func streaming(w http.ResponseWriter) stream {
	w.Header().Set("Content-Type", "application/x-ndjson")
	enc := json.NewEncoder(w)
	c := http.NewResponseController(w)
	return func(e Event) error {
		if err := enc.Encode(e); err != nil {
			return err
		}
		return c.Flush()
	}
}

// Long reads stay on their original history, including events buffered
// before retirement. The pairing dialog has its own terminal response.
func (s *Server) readStream(w http.ResponseWriter, ctx context.Context) stream {
	send := streaming(w)
	changed := s.n.Changed(ctx)
	return func(e Event) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
			return context.Canceled
		default:
			return send(e)
		}
	}
}

func (s *Server) watch(w http.ResponseWriter, r *http.Request) {
	ch, cancel := s.events.subscribe()
	defer cancel()
	send := s.readStream(w, r.Context())
	// Let a connecting client match this subscription to its first status.
	if send(Event{Type: "ready", ID: id(s.n.ID())}) != nil {
		return
	}
	for {
		select {
		case <-s.done:
			return
		case <-r.Context().Done():
			return
		case <-s.n.Changed(r.Context()):
			return
		case ev := <-ch:
			if send(ev) != nil {
				return
			}
		}
	}
}
