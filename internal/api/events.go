package api

import (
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
	mu           sync.Mutex
	listeners    map[chan Event]bool
	found        map[[2]string][]string
	offlineSince time.Time
}

func (e *events) start(n *node.Node, stopped func()) {
	e.listeners = make(map[chan Event]bool)
	e.found = make(map[[2]string][]string)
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
			case node.MessageChanged:
				m := change.Message
				switch m.Kind {
				case syncer.Refresh:
					e.notify(Event{Type: "refresh"})
				case syncer.Deleted:
					e.notify(Event{Type: "deleted", ID: id(m.ID)})
				default:
					if !m.Missing {
						e.notify(Event{Type: "message", ID: id(m.ID)})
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
	k := [2]string{d.Instance, d.Host}
	e.mu.Lock()
	delete(e.found, k)
	if d.Kind != discovery.Lost && len(e.found) < wire.MaxCandidates {
		for _, a := range d.Addresses {
			if len(e.found[k]) == 16 {
				break
			}
			if a.IsValid() && a.Port() > 0 {
				e.found[k] = append(e.found[k], a.String())
			}
		}
	}
	e.mu.Unlock()
	e.notify(Event{Type: "addresses"})
}

func (e *events) candidates() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var result []string
	for _, addrs := range e.found {
		result = append(result, addrs...)
		if len(result) >= wire.MaxCandidates {
			break
		}
	}
	slices.Sort(result)
	return slices.Compact(result)
}

func (e *events) subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 64)
	e.mu.Lock()
	e.listeners[ch] = true
	e.mu.Unlock()
	return ch, func() { e.mu.Lock(); delete(e.listeners, ch); e.mu.Unlock() }
}

func (e *events) notify(v Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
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

func (s *Server) watch(w http.ResponseWriter, r *http.Request) {
	ch, cancel := s.events.subscribe()
	defer cancel()
	send := streaming(w)
	if send(Event{Type: "ready"}) != nil {
		return
	}
	for {
		select {
		case <-s.done:
			return
		case <-r.Context().Done():
			return
		case ev := <-ch:
			if send(ev) != nil {
				return
			}
		}
	}
}
