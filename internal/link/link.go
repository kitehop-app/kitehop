// Package link establishes authenticated device connections and maintains
// membership while application handlers exchange packets.
package link

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/relay"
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

// ChatHandler runs only for the lifetime of a negotiated, authenticated
// primary session. The host is derived from that socket, not from a peer hint.
type ChatHandler func(ctx context.Context, local, peer ID, host string, departures bool, in <-chan *pb.ChatControl, send func(*pb.ChatControl) error)

type Config struct {
	// The ephemeral pairing dialer must use the capabilities of the runtime
	// that will serve the resulting membership, not its own empty store.
	EnrollScoped bool
	Chats        ChatHandler
	Key          *record.Key
	Store        *store.Store // nil for a device without a group
	GroupID      [16]byte
	RootID       ID
	Handlers     Handlers
	Clipboard    *relay.Exchange
	Relay        *relay.Hub // optional, scoped to this manager and identity
	Timeouts     Timeouts
	OnError      func(net.Addr, error)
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
		err := m.run(ctx, raw, "", nil, release)
		if err != nil && ctx.Err() == nil && m.cfg.OnError != nil {
			m.cfg.OnError(raw.RemoteAddr(), err)
		}
	})
}

type connection struct {
	manager *Manager
	slot
	client    bool
	history   bool
	ctx       context.Context
	stop      context.CancelCauseFunc
	conn      *tls.Conn
	stream    *wire.Stream
	chat      chan *pb.ChatControl
	clipboard *relay.Endpoint
	relay     *relay.Route // attached after mutual authorization, guarded by manager.mu
	started   time.Time
	exporter  [32]byte
	check     chan struct{}
	matched   atomic.Bool // writer to reader on inbound pairing connections
	fileOwed  atomic.Bool // one inbound request until the reply reaches the wire
	admitted  func()      // releases the inbound slot once membership is established
	member    bool        // guarded by manager.mu
	online    bool        // authorized sync, guarded by manager.mu
	wg        sync.WaitGroup
	readDone  chan struct{}
}

func (c *connection) startReader(read func()) {
	c.readDone = make(chan struct{})
	c.wg.Go(func() {
		defer close(c.readDone)
		read()
	})
}

// TLS replaces the write deadline during close_notify. Bound the entire
// shutdown on the transport, including time spent waiting for a writer.
func (c *connection) closeTimer() *time.Timer {
	return time.AfterFunc(min(wire.CloseTimeout, c.manager.cfg.Timeouts.Progress), func() {
		c.conn.NetConn().Close()
	})
}

// A zero code ends a removal notice already sent by the caller. For errors,
// waiting for a packet boundary, close_notify and draining share one budget.
func (c *connection) closeWriteAndDrain(code wire.Code) error {
	timer := c.closeTimer()
	defer timer.Stop()
	drain := c.manager.cfg.Timeouts.Drain
	if code != 0 {
		drain = min(drain, 100*time.Millisecond)
		if err := c.stream.Write(&pb.Packet{Body: &pb.Packet_Error{Error: pb.ErrorCode(code)}}); err != nil {
			return err
		}
	}
	// Take over reads without racing a frame deadline or parsing more input.
	if c.readDone != nil {
		if err := c.conn.SetReadDeadline(time.Now()); err != nil {
			return err
		}
		<-c.readDone
	}
	if err := c.conn.CloseWrite(); err != nil {
		return err
	}
	if tcp, ok := c.conn.NetConn().(*net.TCPConn); ok {
		if err := tcp.CloseWrite(); err != nil {
			return err
		}
	}
	if code == 0 {
		timer.Stop() // Removal notices have a separate drain interval.
	}
	if err := c.conn.SetReadDeadline(time.Now().Add(drain)); err != nil {
		return err
	}
	io.CopyN(io.Discard, c.conn, wire.MaxDrainBytes)
	return nil
}

func (m *Manager) run(parent context.Context, raw net.Conn, p wire.Purpose, cfg *tls.Config, release func()) (err error) {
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
		// A v1-only server rejects the newer ALPN identifier during ClientHello,
		// before it asks for our certificate. Retrying may never follow a
		// completed handshake or an authorization failure.
		if client && conn.ConnectionState().NegotiatedProtocol == "" && len(conn.ConnectionState().PeerCertificates) == 0 && len(cfg.NextProtos) > 1 && wire.Purpose(cfg.NextProtos[0]).ScopedHistory() && len(m.snapshot().boundaries) == 0 && legacyHelloError(err) {
			return errLegacyHello
		}
		return err
	}
	cs := conn.ConnectionState()
	version := wire.Purpose(cs.NegotiatedProtocol)
	p = version.Base()
	peer, err := record.DeviceID(cs.PeerCertificates[0].RawSubjectPublicKeyInfo)
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancelCause(parent)
	c := &connection{manager: m, history: version.ScopedHistory(), slot: slot{peer, p}, client: client, ctx: ctx, stop: stop, conn: conn, started: time.Now(),
		stream: wire.New(conn, version, m.cfg.Timeouts.Progress), check: make(chan struct{}, 1)}
	interrupt := context.AfterFunc(ctx, func() { raw.Close() })
	defer func() {
		interrupt()
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		} else {
			stop(err)
			var code wire.Code
			if errors.As(err, &code) {
				c.closeWriteAndDrain(code)
			} else {
				timer := c.closeTimer()
				conn.Close()
				timer.Stop()
			}
		}
		raw.Close()
		c.unregister()
		c.wg.Wait()
	}()
	if peer == m.id {
		return wire.SameDevice
	}
	if !client && p == wire.Pair && m.cfg.Handlers.Pair == nil {
		return wire.Busy
	}
	if err = c.register(); err != nil {
		return err
	}
	if client {
		release()
	} else if p.Grouped() {
		c.admitted = release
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

// A closing connection stays registered during its drain, but cannot win
// a new dial or a direction tie. The caller holds m.mu.
func (m *Manager) live(key slot) *connection {
	c := m.active[key]
	if c != nil && c.ctx.Err() == nil {
		return c
	}
	return nil
}

func (c *connection) register() error {
	m := c.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.state.boundaries) != 0 && !c.history {
		return wire.Protocol
	}
	if len(m.open) >= wire.MaxConnections {
		return wire.Limit
	}
	if c.purpose.Grouped() {
		c.member = m.state.Current[c.peer]
		if old := m.live(c.slot); old != nil {
			preferClient := bytes.Compare(m.id[:], c.peer[:]) < 0
			if old.client != c.client && c.client != preferClient {
				return ErrDuplicate
			}
			old.stop(ErrDuplicate)
		}
		m.active[c.slot] = c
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
	if len(d.boundaries) != 0 && !c.history {
		return false
	}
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
	if c.admitted != nil {
		c.admitted()
		c.admitted = nil
	}
	return c.ctx.Err()
}
