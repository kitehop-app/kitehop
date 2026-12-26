// Package discovery advertises and browses _kitehop._tcp on local networks.
// Results are unauthenticated connection candidates, not device identities.
package discovery

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/netip"
	"slices"
	"sync"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
)

type Config struct {
	Port      uint16 // TCP port already listening on the advertised networks
	Interface string // optional exact interface name instead of automatic selection
}

type Kind string

const (
	Published Kind = "published" // local registration, once per link
	Found     Kind = "found"
	Updated   Kind = "updated"
	Lost      Kind = "lost"
)

// Event describes a registration, keyed by (Instance, Host). Addresses is a
// complete snapshot across links for remote peers, including the port and any
// required IPv6 zone. Lost carries the last known snapshot.
type Event struct {
	Kind      Kind
	Instance  string
	Host      string
	Version   string
	Addresses []netip.AddrPort
}

type key struct{ instance, host string }

type browser struct {
	local   registration
	notify  func(Event)
	links   map[string]*link
	seen    map[key]Event
	packets chan packet
	readers sync.WaitGroup
}

type link struct {
	network
	cache
	sockets map[string]*socket
	probes  int
	last    time.Time // last announcement on this link
	pending bool
	nextAsk time.Time
}

// Run publishes and browses until ctx is canceled, then sends goodbyes and
// waits for all readers to stop. It tolerates starting offline. Notifications
// run synchronously on the event loop; notify must return promptly.
func (cfg Config) Run(ctx context.Context, notify func(Event)) error {
	if cfg.Port == 0 || notify == nil {
		return errors.New("discovery: a nonzero port and notification callback are required")
	}
	b := browser{
		local: register(cfg.Port), notify: notify, links: make(map[string]*link),
		packets: make(chan packet, 32),
	}
	defer func() {
		// The interface may have changed since the last scan. Withdraw only
		// registrations still on the network where they were published.
		if len(b.links) != 0 {
			nets, _ := networks(cfg.Interface)
			for _, n := range nets {
				l := b.links[n.Name]
				if l != nil && !l.last.IsZero() && n.Index == l.Index && slices.Equal(n.addrs, l.addrs) {
					l.send(b.local.response(l.addrs, 0))
				}
			}
		}
		for _, l := range b.links {
			l.close()
		}
		b.readers.Wait()
	}()

	// One owner for caches, registrations and sockets. Only reads block in
	// separate goroutines. The clock also expires peers on completely quiet LANs.
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	var nextScan time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case p := <-b.packets:
			b.receive(time.Now(), p)
		case now := <-tick.C:
			if !now.Before(nextScan) {
				nets, err := networks(cfg.Interface)
				if err != nil {
					slog.Warn("discovery: listing interfaces", "err", err)
				} else {
					b.refresh(nets)
				}
				nextScan = now.Add(3 * time.Second)
			}
			for _, l := range b.links {
				l.expire(now)
				b.step(now, l)
			}
			b.report(now)
		}
	}
}

func (b *browser) refresh(nets []network) {
	for name, l := range b.links {
		if !slices.ContainsFunc(nets, l.sameLink) {
			l.close()
			delete(b.links, name)
		}
	}
	for _, n := range nets {
		l := b.links[n.Name]
		if l == nil {
			l = &link{network: n, sockets: make(map[string]*socket)}
			b.links[n.Name] = l
		} else if !slices.Equal(n.addrs, l.addrs) {
			l.network = n
			l.pending = true // refresh the address RRsets with cache-flush
		}
		for _, family := range []string{"udp4", "udp6"} {
			if l.sockets[family] != nil || !slices.ContainsFunc(n.addrs, func(p netip.Prefix) bool {
				return p.Addr().Is4() == (family == "udp4")
			}) {
				continue
			}
			s, err := listen(n, family)
			if err != nil {
				slog.Warn("discovery: joining multicast", "interface", n.Name, "family", family, "err", err)
				continue
			}
			l.sockets[family] = s
			l.nextAsk = time.Time{}
			b.readers.Go(func() { s.read(b.packets) })
		}
	}
}

func (l *link) send(msg dns.Message) {
	buf, err := msg.Pack()
	if err != nil {
		slog.Warn("discovery: packing message", "err", err)
		return
	}
	l.write(buf)
}

func (l *link) write(buf []byte) {
	for family, s := range l.sockets {
		if _, err := s.WriteToUDPAddrPort(buf, s.group); err != nil {
			slog.Warn("discovery: sending multicast", "interface", l.Name, "family", family, "err", err)
			s.stop()
			delete(l.sockets, family)
		}
	}
}

func (l *link) close() {
	for _, s := range l.sockets {
		s.stop()
	}
}

func (b *browser) step(now time.Time, l *link) {
	if len(l.sockets) == 0 {
		return
	}
	if !now.Before(l.nextAsk) {
		l.write(l.browse(now, b.local))
		l.nextAsk = now.Add(10 * time.Second)
	}
	if l.probes < 3 {
		l.send(b.local.probe(l.addrs))
		l.probes++
		return
	}
	// Announce twice, then coalesce answers to at most one per second.
	if !l.last.IsZero() && (!l.pending || now.Sub(l.last) < time.Second) {
		return
	}
	l.send(b.local.response(l.addrs, ttl))
	if len(l.sockets) == 0 {
		return
	}
	l.pending = l.last.IsZero()
	if l.last.IsZero() {
		e := Event{Kind: Published, Instance: b.local.instance, Host: b.local.host, Version: version}
		for _, p := range l.addrs {
			e.Addresses = append(e.Addresses, netip.AddrPortFrom(l.scoped(p.Addr()), b.local.port))
		}
		b.notify(e)
	}
	l.last = now
}

func (b *browser) receive(now time.Time, p packet) {
	l := b.links[p.sock.nic.Name]
	if l == nil {
		return
	}
	family := "udp4"
	if p.sock.group.Addr().Is6() {
		family = "udp6"
	}
	if l.sockets[family] != p.sock {
		return // queued packet from a previous network
	}
	if p.err != nil {
		slog.Warn("discovery: reading multicast", "interface", l.Name, "err", p.err)
		p.sock.stop()
		delete(l.sockets, family)
		return
	}
	m := p.msg
	rrs := append(m.Answers, m.Additionals...)
	if (m.Response && b.local.conflict(rrs)) || (!m.Response && l.last.IsZero() && b.local.conflict(m.Authorities)) {
		// Yield the contested name. Don't send a goodbye for the other owner.
		b.local.instance = randomLabel()
		for _, other := range b.links {
			other.probes, other.last, other.nextAsk = 0, time.Time{}, time.Time{}
		}
	}
	if m.Response {
		l.receive(now, b.local, l.network, rrs)
	} else if b.local.requested(m) {
		l.pending = true
	}
}

func (b *browser) report(now time.Time) {
	current := make(map[key]Event)
	for _, name := range slices.Sorted(maps.Keys(b.links)) {
		l := b.links[name]
		for id, s := range l.services {
			if !l.resolved(now, s) {
				continue
			}
			k := key{id, s.host}
			e := current[k]
			e.Instance, e.Host = id, s.host
			if e.Version == "" {
				e.Version = s.version
			}
			for ip := range l.hosts[s.host] {
				e.Addresses = append(e.Addresses, netip.AddrPortFrom(ip, s.port))
			}
			current[k] = e
		}
	}
	for k, e := range current {
		slices.SortFunc(e.Addresses, netip.AddrPort.Compare)
		e.Addresses = slices.Compact(e.Addresses)
		current[k] = e
		old, found := b.seen[k]
		if !found {
			e.Kind = Found
		} else if old.Version != e.Version || !slices.Equal(old.Addresses, e.Addresses) {
			e.Kind = Updated
		} else {
			continue
		}
		e.Addresses = slices.Clone(e.Addresses)
		b.notify(e)
	}
	for k, old := range b.seen {
		if _, ok := current[k]; !ok {
			old.Kind = Lost
			b.notify(old)
		}
	}
	b.seen = current
}
