package link

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kitehop-app/kitehop/internal/discovery"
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

type target struct {
	peer           ID
	known, running bool
	next           time.Time
	backoff        time.Duration
}

// Dialer maintains sync connections. Discovery loss removes a candidate,
// never an authenticated connection. Pairing and queries are one-shot Dial calls.
type Dialer struct {
	Manager                *Manager
	Manual                 []string
	MinBackoff, MaxBackoff time.Duration
	OnError                func(address string, err error)
}

func (d Dialer) Run(ctx context.Context, events <-chan discovery.Event) error {
	if d.MinBackoff <= 0 {
		d.MinBackoff = time.Second
	}
	if d.MaxBackoff <= 0 {
		d.MaxBackoff = time.Minute
	}
	d.MaxBackoff = max(d.MinBackoff, d.MaxBackoff)
	type service struct{ instance, host string }
	services := make(map[service][]string)
	for _, addr := range d.Manual {
		addr, err := Address(addr)
		if err != nil {
			return err
		}
		services[service{}] = append(services[service{}], addr)
	}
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
				if targets[addr] == nil {
					targets[addr] = &target{backoff: d.MinBackoff}
				}
			}
		}
		var next time.Time
		now := time.Now()
		for addr, t := range targets {
			if t.running {
				continue
			}
			if !wanted[addr] {
				delete(targets, addr)
				continue
			}
			if !t.next.After(now) {
				if t.known && d.Manager.connected(t.peer) {
					t.next = now.Add(d.MinBackoff)
				} else {
					t.running = true
					wg.Go(func() {
						r := result{addr: addr}
						start := time.Now()
						r.err = d.Manager.dialOnce(ctx, wire.Sync, addr, nil, func(id ID) { r.peer = id; r.known = true })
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
			if r.known {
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
		case event, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			key := service{event.Instance, event.Host}
			switch event.Kind {
			case discovery.Found, discovery.Updated:
				var addrs []string
				for _, addr := range event.Addresses {
					if addr.IsValid() && addr.Port() != 0 {
						addrs = append(addrs, addr.String())
					}
				}
				services[key] = addrs
			case discovery.Lost:
				delete(services, key)
			}
		}
	}
}

func (m *Manager) connected(peer ID) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active[slot{peer, wire.Sync}] != nil
}
