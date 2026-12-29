// Package core exposes the shared conversation services through gomobile bind.
// The native app owns discovery, credentials, and the user interface.
// Node owns local storage, pairing, transport and synchronization.
package core

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/chats"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/relay"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
)

var (
	errStorage     = errors.New("storage")
	errClosed      = errors.New("closed")
	errInput       = errors.New("invalid")
	errBusy        = errors.New("busy")
	errUnavailable = errors.New("unavailable")
)

// Device is one foreground installation. Close before reopening its directory.
type Device struct {
	n           *node.Node
	server      *chats.Server
	lease       *relay.Lease
	changes     <-chan api.Event
	unsubscribe func()
	keys        *nativeKeys
	ctx         context.Context
	stop        context.CancelFunc
	port        int

	mu        sync.Mutex
	active    *attempt
	peers     []string // immutable native discovery snapshot, guarded by mu
	state     progress
	ops       sync.WaitGroup
	closeOnce sync.Once
	closeErr  error

	read   sync.Mutex
	recent []message
}

// Open requires a private app directory and a native credential provider.
// Neither system-wide configuration nor fallback key files are used.
func Open(dir string, keys KeyStore) (*Device, error) {
	return open(dir, keys, ":0")
}

func open(dir string, keys KeyStore, listen string) (*Device, error) {
	if keys == nil || !filepath.IsAbs(dir) || filepath.Dir(filepath.Clean(dir)) == filepath.Clean(dir) {
		return nil, errInput
	}
	// Cancel bridge operations before stopping the node. Using their
	// context as the node's parent would start both shutdowns at once.
	provider := &nativeKeys{keys: keys}
	server, err := chats.Start(context.Background(), node.Config{Dir: dir, Keys: provider, Listen: listen, NoDiscovery: true}, "mobile")
	if err != nil {
		provider.clear()
		return nil, errStorage
	}
	ctx, stop := context.WithCancel(context.Background())
	n := server.Primary().Node()
	changes, unsubscribe := server.Primary().Subscribe()
	_, port, _ := net.SplitHostPort(n.Addr())
	number, _ := strconv.Atoi(port)
	d := &Device{server: server, changes: changes, unsubscribe: unsubscribe, n: n, keys: provider, ctx: ctx, stop: stop, port: number, state: progress{Step: "idle"}}
	if _, ok := n.Pending(); ok {
		d.state.Step = "waiting"
	}
	if _, ok := n.Group(); ok {
		d.state.Step = "joined"
	}
	return d, nil
}

func (d *Device) closed() bool { return d == nil || d.ctx == nil || d.ctx.Err() != nil }

// Closing the admission gate and enrolling work share mu. Close never
// holds the lock while waiting for a callback or an operation to return.
func (d *Device) begin() bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed() {
		return false
	}
	d.ops.Add(1)
	return true
}

// Close waits for all admitted callers, pairing callbacks and node workers.
// Concurrent callers share the same completion barrier and result.
func (d *Device) Close() error {
	if d == nil || d.ctx == nil {
		return nil
	}
	d.closeOnce.Do(func() {
		d.mu.Lock()
		d.stop()
		if d.lease != nil {
			d.lease.Close()
			d.lease = nil
		}
		d.mu.Unlock()
		d.ops.Wait()
		d.unsubscribe()
		if err := d.server.Close(); err != nil {
			d.closeErr = errStorage
		}
		d.keys.clear()
		d.mu.Lock()
		d.state = progress{}
		d.mu.Unlock()
		d.recent = nil
	})
	return d.closeErr
}

func endpoint(s string) (string, error) {
	if len(s) > 512 || !utf8.ValidString(s) || strings.ContainsAny(s, "/\\?#@") ||
		strings.IndexFunc(s, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }) >= 0 {
		return "", errInput
	}
	addr, err := link.Address(s)
	if err != nil {
		return "", errInput
	}
	return addr, nil
}

// SetPeers replaces the in-memory dial candidates from native discovery.
// Use one host:port per line, bracket IPv6 addresses, and pass "" to clear.
// Discovery alone never starts pairing or authorizes another device.
func (d *Device) SetPeers(addresses string) error {
	if !d.begin() {
		return errClosed
	}
	defer d.ops.Done()
	if len(addresses) > wire.MaxCandidates*514 {
		return errInput
	}
	var targets []string
	for line := range strings.SplitSeq(addresses, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		addr, err := endpoint(line)
		if err != nil || len(targets) == wire.MaxCandidates {
			return errInput
		}
		targets = append(targets, addr)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed() {
		return errClosed
	}
	if err := d.n.SetManual(targets); err != nil {
		return errUnavailable
	}
	if !slices.Equal(targets, d.peers) {
		d.peers = targets
		if d.active != nil && d.active.refresh != nil {
			select {
			case d.active.refresh <- struct{}{}:
			default: // The next read always takes the latest full snapshot.
			}
		}
	}
	return nil
}

// Send returns the stable signed message ID, not a delivery acknowledgment.
func (d *Device) Send(text string) (string, error) {
	if !d.begin() {
		return "", errClosed
	}
	defer d.ops.Done()
	if !utf8.ValidString(text) || len(text) > maxSample || strings.TrimSpace(text) == "" {
		return "", errInput
	}
	key, err := d.n.SendText(d.ctx, text)
	if err != nil {
		if d.closed() {
			return "", errClosed
		}
		return "", errUnavailable
	}
	d.read.Lock()
	d.recent = nil
	d.read.Unlock()
	return id(key), nil
}

func id(v node.ID) string { return hex.EncodeToString(v[:]) }

const (
	maxSample   = 4096
	maxMessages = 20
)

type message struct {
	ID     string `json:"id"`
	Author string `json:"author"`
	Text   string `json:"text"`
}

type view struct {
	progress
	ID       string    `json:"id"`
	Port     int       `json:"port"`
	Grouped  bool      `json:"grouped"`
	Online   int       `json:"online"`
	Pending  bool      `json:"pending"`
	Messages []message `json:"messages"`
}

// Snapshot returns JSON safe for native polling. Online counts only remote
// peers with an authenticated, membership-checked sync session. The last
// 20 text messages are shown with at most 4096 UTF-8 bytes per message.
// For inbound sync compare a short message authored by another device.
func (d *Device) Snapshot() (string, error) {
	if !d.begin() {
		return "", errClosed
	}
	defer d.ops.Done()
	d.mu.Lock()
	if d.closed() {
		d.mu.Unlock()
		return "", errClosed
	}
	v := view{progress: d.state, ID: id(d.n.ID()), Port: d.port, Messages: []message{}}
	if d.active == nil || d.active.adding {
		_, v.Pending = d.n.Pending()
		_, v.Grouped = d.n.Group()
	}
	d.mu.Unlock()
	if v.Grouped {
		for _, p := range d.n.Devices() {
			if p.Online && p.Current && id(p.ID) != v.ID {
				v.Online++
			}
		}
		messages, err := d.history()
		if err != nil {
			return "", err
		}
		v.Messages = messages
	}
	data, err := json.Marshal(v)
	if d.closed() {
		return "", errClosed
	}
	if err != nil {
		return "", errStorage
	}
	return string(data), nil
}

// Reuse the last read between changes. The event feed can overflow; a
// refresh always invalidates the entire view, including after a deletion.
func (d *Device) history() ([]message, error) {
	d.read.Lock()
	defer d.read.Unlock()
	if d.closed() {
		return nil, errClosed
	}
	events := d.changes
drain:
	for range cap(events) + 1 {
		select {
		case event, ok := <-events:
			if !ok {
				return nil, errClosed
			}
			switch event.Type {
			case "refresh", "devices", "message", "deleted":
				d.recent = nil
			}
		default:
			break drain
		}
	}
	if d.recent != nil {
		return d.recent, nil
	}
	recent := make([]message, 0, maxMessages)
	var after *store.Cursor
	for {
		rows, err := d.n.History(d.ctx, after, 8)
		if d.closed() || errors.Is(err, net.ErrClosed) {
			return nil, errClosed
		}
		if err != nil {
			return nil, errStorage
		}
		if len(rows) == 0 {
			break
		}
		for _, m := range rows {
			text := m.Item.GetText()
			if text == "" || m.Item.GetFileName() != "" {
				continue
			}
			if len(text) > maxSample {
				n := maxSample
				for n > 0 && !utf8.RuneStart(text[n]) {
					n--
				}
				text = strings.Clone(text[:n])
			}
			if len(recent) == maxMessages {
				copy(recent, recent[1:])
				recent = recent[:maxMessages-1]
			}
			recent = append(recent, message{id(m.ID), id(m.Author), text})
		}
		next := rows[len(rows)-1].Cursor
		after = &next
	}
	d.recent = recent
	return recent, nil
}
