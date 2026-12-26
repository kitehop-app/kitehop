package link

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kitehop-app/kitehop/internal/discovery"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/wire"
)

func Address(address string) (string, error) {
	const port = "45873"
	if ip, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(address, "["), "]")); err == nil {
		return net.JoinHostPort(ip.String(), port), nil
	}
	if !strings.Contains(address, ":") {
		address = net.JoinHostPort(address, port)
	}
	host, p, err := net.SplitHostPort(address)
	if err != nil {
		return "", err
	}
	n, err := strconv.ParseUint(p, 10, 16)
	if host == "" || err != nil || n == 0 {
		return "", errors.New("link: invalid host or port")
	}
	return net.JoinHostPort(host, p), nil
}

// The zero slot serializes unknown addresses. A known slot is held only
// through registration, not for the lifetime of the connection.
func (m *Manager) claimDial(key slot, automatic bool) (release func(), wait <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if old := m.active[key]; old != nil && (automatic || old.client) {
		return nil, nil
	}
	if busy := m.dialing[key]; busy != nil {
		return nil, busy
	}
	done := make(chan struct{})
	m.dialing[key] = done
	return func() {
		m.mu.Lock()
		delete(m.dialing, key)
		close(done)
		m.mu.Unlock()
	}, nil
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
	var key slot
	if expected != nil {
		key = slot{*expected, p}
	}
	var release, releasePeer func()
	for {
		var wait <-chan struct{}
		release, wait = m.claimDial(key, identified != nil)
		if wait == nil {
			break
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if release == nil {
		return ErrDuplicate
	}
	finish := sync.OnceFunc(func() {
		if releasePeer != nil {
			releasePeer()
		}
		release()
	})
	defer finish()
	d := net.Dialer{Timeout: m.cfg.Timeouts.Connect}
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	cfg := m.tlsConfig(p)
	if p.Grouped() && expected == nil {
		// In TLS 1.3 the server proves possession before we send our own
		// certificate. Stop an alias here: completing a second handshake
		// would cause the server to replace the original connection too.
		var peer ID
		cfg.VerifyConnection = func(cs tls.ConnectionState) error {
			if err := verifyPeer(cs); err != nil {
				return err
			}
			peer, _ = record.DeviceID(cs.PeerCertificates[0].RawSubjectPublicKeyInfo)
			return nil
		}
		cfg.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			if identified != nil {
				identified(peer)
			}
			releasePeer, _ = m.claimDial(slot{peer, p}, identified != nil)
			if releasePeer == nil {
				return nil, ErrDuplicate
			}
			return &m.cert, nil
		}
	}
	return m.run(ctx, raw, p, expected, cfg, finish)
}

type target struct {
	peer           ID
	known, running bool
	next           time.Time
	backoff        time.Duration
}

type service struct{ instance, host string }
type candidates map[service][]string

// An update replaces the entire advertisement. Ignore excess addresses, but
// always accept losses and replacements so capacity can be reclaimed.
func (services candidates) update(e discovery.Event) {
	key := service{e.Instance, e.Host}
	if key == (service{}) { // reserved for manual addresses
		return
	}
	switch e.Kind {
	case discovery.Lost:
		delete(services, key)
	case discovery.Found, discovery.Updated:
		delete(services, key)
		left := wire.MaxCandidates
		for _, addrs := range services {
			left -= len(addrs)
		}
		for _, addr := range e.Addresses {
			if left == 0 {
				break
			}
			if addr.IsValid() && addr.Port() != 0 {
				services[key] = append(services[key], addr.String())
				left--
			}
		}
	}
}

// Dialer maintains sync connections. Discovery loss removes a candidate,
// never an authenticated connection. Pairing and queries are one-shot Dial calls.
type Dialer struct {
	Manager                *Manager
	Manual                 []string
	ManualUpdates          <-chan []string // full replacements; existing sessions stay up
	MinBackoff, MaxBackoff time.Duration
	OnError                func(address string, err error)
}

// ManualAddresses validates and copies a complete list of dial targets.
func ManualAddresses(addresses []string) ([]string, error) {
	if len(addresses) > wire.MaxCandidates {
		return nil, wire.Limit
	}
	out := make([]string, 0, len(addresses))
	for _, address := range addresses {
		addr, err := Address(address)
		if err != nil {
			return nil, err
		}
		out = append(out, addr)
	}
	return out, nil
}

func (d Dialer) Run(ctx context.Context, events <-chan discovery.Event) error {
	if d.MinBackoff <= 0 {
		d.MinBackoff = time.Second
	}
	if d.MaxBackoff <= 0 {
		d.MaxBackoff = time.Minute
	}
	d.MaxBackoff = max(d.MinBackoff, d.MaxBackoff)
	manual, err := ManualAddresses(d.Manual)
	if err != nil {
		return err
	}
	services := candidates{{}: manual}
	type result struct {
		addr    string
		peer    ID
		known   bool
		err     error
		elapsed time.Duration
	}
	done := make(chan result)
	var wg sync.WaitGroup
	defer wg.Wait()
	targets := make(map[string]*target)
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		wanted := make(map[string]bool)
		for _, addrs := range services {
			for _, addr := range addrs {
				wanted[addr] = true
			}
		}
		for addr, t := range targets {
			if !t.running && !wanted[addr] {
				delete(targets, addr)
			}
		}
		// A lost address can still have a live connection or a queued dial.
		for addr := range wanted {
			if targets[addr] == nil && len(targets) < wire.MaxCandidates {
				targets[addr] = &target{backoff: d.MinBackoff}
			}
		}
		var next time.Time
		now := time.Now()
		for addr, t := range targets {
			if t.running || t.known && t.peer == d.Manager.id {
				continue
			}
			if !t.next.After(now) {
				if t.known && d.Manager.connected(t.peer) {
					t.next = now.Add(d.MinBackoff)
				} else {
					t.running = true
					var expected *ID
					if t.known {
						expected = &t.peer
					}
					wg.Go(func() {
						r := result{addr: addr}
						start := time.Now()
						r.err = d.Manager.dialOnce(ctx, wire.Sync, addr, expected, func(id ID) { r.peer = id; r.known = true })
						r.elapsed = time.Since(start)
						select {
						case done <- r:
						case <-ctx.Done():
						}
					})
					continue
				}
			}
			if next.IsZero() || t.next.Before(next) {
				next = t.next
			}
		}
		var tick <-chan time.Time
		if !next.IsZero() {
			timer.Reset(time.Until(next))
			tick = timer.C
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick:
		case r := <-done:
			t := targets[r.addr]
			t.running = false
			switch {
			case errors.Is(r.err, wire.SameDevice):
				// Retain the suppression until this address leaves the set.
				t.peer, t.known = d.Manager.id, true
			case errors.Is(r.err, ErrPeer):
				t.known = false // address reassigned; rediscover serially
			case r.known:
				t.peer, t.known = r.peer, true
			}
			if r.elapsed >= d.MaxBackoff {
				t.backoff = d.MinBackoff
			}
			t.next = time.Now().Add(t.backoff)
			t.backoff = min(d.MaxBackoff, 2*t.backoff)
			if r.err != nil && !errors.Is(r.err, ErrDuplicate) && d.OnError != nil {
				d.OnError(r.addr, r.err)
			}
		case addresses, ok := <-d.ManualUpdates:
			if !ok {
				d.ManualUpdates = nil
				continue
			}
			manual, err := ManualAddresses(addresses)
			if err == nil {
				services[service{}] = manual
			} else if d.OnError != nil {
				d.OnError("", err)
			}
		case event, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			services.update(event)
		}
	}
}

func (m *Manager) connected(peer ID) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active[slot{peer, wire.Sync}] != nil
}
