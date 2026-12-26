// Package link establishes authenticated device connections and maintains
// membership while application handlers exchange packets.
package link

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
)

var (
	ErrDuplicate = errors.New("link: duplicate connection")
	ErrPeer      = errors.New("link: unexpected peer identity")
)

type Handler func(context.Context, *Session) error

type Handlers struct {
	Sync, File, Pair, Result Handler
	// PrepareSync may register a local change feed before the first OK.
	// Release it on context cancellation, even if authorization fails.
	PrepareSync func(context.Context, ID)
}

type Timeouts struct {
	Connect, Handshake, Progress, Idle, Align, Drain, Human time.Duration
}

func (t *Timeouts) defaults() {
	if t.Connect <= 0 {
		t.Connect = 10 * time.Second
	}
	if t.Handshake <= 0 {
		t.Handshake = 10 * time.Second
	}
	if t.Progress <= 0 {
		t.Progress = wire.ProgressTimeout
	}
	if t.Idle <= 0 {
		t.Idle = 180 * time.Second
	}
	if t.Align <= 0 {
		t.Align = 60 * time.Second
	}
	if t.Drain <= 0 {
		t.Drain = 2 * time.Second
	}
	if t.Human <= 0 {
		t.Human = 300 * time.Second
	}
}

type Config struct {
	Key      *record.Key
	Store    *store.Store // nil for a device without a group
	GroupID  [16]byte
	RootID   ID
	Handlers Handlers
	Timeouts Timeouts
	OnError  func(net.Addr, error)
}

type slot struct {
	peer    ID
	purpose wire.Purpose
}

type Manager struct {
	cfg               Config
	id                ID
	cert              tls.Certificate
	dialing           map[slot]chan struct{}
	pending           chan struct{}
	mu                sync.Mutex
	state             *devices
	open              map[*connection]bool
	active            map[slot]*connection
	confirmed         map[ID]map[ID]bool
	confirmationCount int
	changes           chan struct{}
}

func New(ctx context.Context, cfg Config) (*Manager, error) {
	if cfg.Key == nil {
		return nil, errors.New("link: device key is required")
	}
	cfg.Timeouts.defaults()
	cert, err := certificate(cfg.Key)
	if err != nil {
		return nil, err
	}
	m := &Manager{cfg: cfg, id: cfg.Key.ID(), cert: cert, dialing: make(map[slot]chan struct{}),
		pending: make(chan struct{}, wire.MaxPending),
		open:    make(map[*connection]bool), active: make(map[slot]*connection), confirmed: make(map[ID]map[ID]bool),
		changes: make(chan struct{}, 1), state: emptyDevices()}
	if cfg.Store != nil {
		rows, err := cfg.Store.Devices(ctx)
		if err != nil {
			return nil, err
		}
		if len(rows) != 0 {
			set, err := StoredDevices(cfg.GroupID, cfg.RootID, rows)
			if err != nil {
				return nil, err
			}
			m.state = set.state
		}
	}
	return m, nil
}

// Serve owns l. Cancel ctx to close the listener and its connections.
func (m *Manager) Serve(ctx context.Context, l net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	defer l.Close()
	for {
		raw, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		m.Accept(ctx, raw, &wg)
	}
}

// Accept takes ownership of raw and tracks the session in wg. A listener can
// switch managers between accepts without closing and rebinding its port.
func (m *Manager) Accept(ctx context.Context, raw net.Conn, wg *sync.WaitGroup) {
	// Reserve before starting a goroutine, including for silent TLS peers.
	select {
	case m.pending <- struct{}{}:
	default:
		raw.Close()
		return
	}
	wg.Go(func() {
		release := sync.OnceFunc(func() { <-m.pending })
		defer release()
		err := m.run(ctx, raw, "", nil, nil, release)
		if err != nil && ctx.Err() == nil && m.cfg.OnError != nil {
			m.cfg.OnError(raw.RemoteAddr(), err)
		}
	})
}

// Dial runs one connection through handler exit. A nil expected ID allows
// identity discovery; result queries must pin the original responder.
func (m *Manager) Dial(ctx context.Context, p wire.Purpose, address string, expected *ID) error {
	return m.dialOnce(ctx, p, address, expected, nil)
}

type connection struct {
	manager *Manager
	slot
	client   bool
	ctx      context.Context
	stop     context.CancelCauseFunc
	conn     *tls.Conn
	stream   *wire.Stream
	started  time.Time
	exporter [32]byte
	check    chan struct{}
	matched  atomic.Bool // writer to reader on inbound pairing connections
	member   bool        // guarded by manager.mu
	online   bool        // authorized sync, guarded by manager.mu
	wg       sync.WaitGroup
}

// TLS replaces the write deadline during close_notify. Bound the entire
// shutdown on the transport, including time spent waiting for a writer.
func (c *connection) closeTimer() *time.Timer {
	return time.AfterFunc(min(wire.CloseTimeout, c.manager.cfg.Timeouts.Progress), func() {
		c.conn.NetConn().Close()
	})
}

func (m *Manager) run(parent context.Context, raw net.Conn, p wire.Purpose, expected *ID, cfg *tls.Config, release func()) (err error) {
	client := p != ""
	defer raw.Close()
	var conn *tls.Conn
	if client {
		conn = tls.Client(raw, cfg)
	} else {
		conn = tls.Server(raw, m.tlsConfig(""))
	}
	hctx, cancel := context.WithTimeout(parent, m.cfg.Timeouts.Handshake)
	err = conn.HandshakeContext(hctx)
	cancel()
	if err != nil {
		return err
	}
	cs := conn.ConnectionState()
	p = wire.Purpose(cs.NegotiatedProtocol)
	peer, err := record.DeviceID(cs.PeerCertificates[0].RawSubjectPublicKeyInfo)
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancelCause(parent)
	c := &connection{manager: m, slot: slot{peer, p}, client: client, ctx: ctx, stop: stop, conn: conn, started: time.Now(),
		stream: wire.New(conn, p, m.cfg.Timeouts.Progress), check: make(chan struct{}, 1)}
	interrupt := context.AfterFunc(ctx, func() { raw.Close() })
	defer func() {
		interrupt()
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		} else {
			stop(err)
			timer := c.closeTimer()
			c.stream.Report(err)
			conn.Close()
			timer.Stop()
		}
		raw.Close()
		c.unregister()
		c.wg.Wait()
	}()
	if !client && p == wire.Pair && m.cfg.Handlers.Pair == nil {
		return wire.Busy
	}
	if peer == m.id {
		return wire.SameDevice
	}
	if expected != nil && peer != *expected {
		return ErrPeer
	}
	if err = c.register(); err != nil {
		return err
	}
	if client {
		release()
		release = nil
	}
	if p != wire.Result {
		label := record.GroupExporterLabel
		if p == wire.Pair {
			label = record.PairExporterLabel
		}
		b, err := cs.ExportKeyingMaterial(label, []byte(record.ExporterContext), record.ExporterSize)
		if err != nil {
			return err
		}
		c.exporter = [32]byte(b)
	}
	if p.Grouped() {
		ok, err := c.authorize()
		if !ok || err != nil {
			return err
		}
	}
	return c.serve(release)
}

func (c *connection) register() error {
	m := c.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.open) >= wire.MaxConnections {
		return wire.Limit
	}
	if c.purpose.Grouped() {
		c.member = m.state.Current[c.peer]
		if old := m.active[c.slot]; old != nil {
			preferClient := bytes.Compare(m.id[:], c.peer[:]) < 0
			if old.client != c.client && c.client != preferClient {
				return ErrDuplicate
			}
			old.stop(ErrDuplicate)
		}
		m.active[c.slot] = c
	} else if !c.allowed(m.state) {
		return wire.Membership
	}
	m.open[c] = true
	return nil
}

func (c *connection) unregister() {
	m := c.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.open, c)
	if m.active[c.slot] == c {
		delete(m.active, c.slot)
	}
	if c.online {
		m.changed()
	}
}

func (c *connection) allowed(d *devices) bool {
	switch c.purpose {
	case wire.Sync, wire.File:
		return d.Current[c.manager.id] && !d.Removed[c.peer] && (!c.member || d.Current[c.peer])
	case wire.Pair:
		return c.client || d.Current[c.manager.id] && !d.Removed[c.peer]
	default:
		// A result query may need to return INVALID after removal.
		return true
	}
}

func (c *connection) trigger() {
	select {
	case c.check <- struct{}{}:
	default:
	}
}

func (c *connection) requireMembers() error {
	m := c.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	c.member = true
	if !c.allowed(m.state) {
		return wire.Membership
	}
	return c.ctx.Err()
}
