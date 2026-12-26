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
	"time"

	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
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
	cfg       Config
	id        ID
	cert      tls.Certificate
	dial      chan struct{}
	mu        sync.Mutex
	state     *devices
	open      map[*connection]bool
	active    map[slot]*connection
	confirmed map[ID]map[ID]bool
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
	m := &Manager{cfg: cfg, id: cfg.Key.ID(), cert: cert, dial: make(chan struct{}, 1),
		open: make(map[*connection]bool), active: make(map[slot]*connection), confirmed: make(map[ID]map[ID]bool),
		state: &devices{rows: make(map[ID]*device), keys: make(map[ID][]byte)}}
	if cfg.Store != nil {
		rows, err := cfg.Store.Devices(ctx)
		if err != nil {
			return nil, err
		}
		if len(rows) != 0 {
			raw := make([]*pb.Record, 0, len(rows))
			for _, r := range rows {
				raw = append(raw, &pb.Record{Header: r.Header, Payload: r.Payload, Signature: r.Signature})
			}
			m.state, _, err = m.merge(raw, full)
			if err != nil {
				return nil, err
			}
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
		wg.Go(func() {
			err := m.run(ctx, raw, "", nil, nil)
			if err != nil && ctx.Err() == nil && m.cfg.OnError != nil {
				m.cfg.OnError(raw.RemoteAddr(), err)
			}
		})
	}
}

// Dial runs one connection through handler exit. A nil expected ID allows
// identity discovery; result queries must pin the original responder.
func (m *Manager) Dial(ctx context.Context, p wire.Purpose, address string, expected *ID) error {
	return m.dialOnce(ctx, p, address, expected, nil)
}

func (m *Manager) dialOnce(ctx context.Context, p wire.Purpose, address string, expected *ID, identified func(ID)) error {
	if !p.Valid() {
		return errALPN
	}
	if p == wire.Result && expected == nil {
		return ErrPeer
	}
	addr, err := Address(address)
	if err != nil {
		return err
	}
	select {
	case m.dial <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	d := net.Dialer{Timeout: m.cfg.Timeouts.Connect}
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		<-m.dial
		return err
	}
	return m.run(ctx, raw, p, expected, identified)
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
	member   bool // guarded by manager.mu
	wg       sync.WaitGroup
}

func (m *Manager) run(parent context.Context, raw net.Conn, p wire.Purpose, expected *ID, identified func(ID)) (err error) {
	client := p != ""
	locked := client
	defer func() {
		if locked {
			<-m.dial
		}
	}()
	defer raw.Close()
	var conn *tls.Conn
	if client {
		conn = tls.Client(raw, m.tlsConfig(p))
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
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		} else {
			c.stream.Report(err)
			conn.Close()
		}
		interrupt()
		stop(err)
		raw.Close()
		c.wg.Wait()
	}()
	if peer == m.id {
		return wire.SameDevice
	}
	if expected != nil && peer != *expected {
		return ErrPeer
	}
	if identified != nil {
		identified(peer)
	}
	if err = c.register(); err != nil {
		return err
	}
	defer c.unregister()
	if locked {
		<-m.dial
		locked = false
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
	return c.serve()
}

func (c *connection) register() error {
	m := c.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.purpose.Grouped() {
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
