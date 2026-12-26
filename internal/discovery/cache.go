package discovery

import (
	"net/netip"
	"strings"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
)

const (
	maxEntries = 512 // per link, for both services and SRV targets
	maxTTL     = 120 // seconds
)

// DNS-SD records may arrive in separate packets. Keep each link's records
// separate: .local names and link-local addresses only have meaning there.
type cache struct {
	services map[string]*service
	hosts    map[string]map[netip.Addr]time.Time
	sequence uint64
}

type service struct {
	ptr, srv, txt time.Time
	ptrTTL        uint32
	host, version string
	port          uint16
	updated       uint64
}

func instanceName(fqdn string) string {
	label, ok := strings.CutSuffix(asciiLower(fqdn), "."+serviceName)
	if !ok || len(label) == 0 || len(label) > 63 || strings.Contains(label, ".") {
		return ""
	}
	return label
}

func expiry(now time.Time, ttl uint32) time.Time {
	// Leave one second for another responder to rescue a goodbye (RFC 6762 §10.1).
	return now.Add(time.Duration(min(max(ttl, 1), maxTTL)) * time.Second)
}

func (c *cache) resolved(now time.Time, s *service) bool {
	return now.Before(s.ptr) && now.Before(s.srv) && s.port != 0 && len(c.hosts[s.host]) > 0
}

func (c *cache) evict(now time.Time) {
	var victim string
	var oldest *service
	var resolved bool
	for id, s := range c.services {
		ready := c.resolved(now, s)
		if oldest == nil || (!ready && resolved) || (ready == resolved && s.updated < oldest.updated) {
			victim, oldest, resolved = id, s, ready
		}
	}
	delete(c.services, victim)
}

func (c *cache) receive(now time.Time, local registration, nic network, rrs []dns.Resource) {
	if c.services == nil {
		c.services = make(map[string]*service)
		c.hosts = make(map[string]map[netip.Addr]time.Time)
	}
	for _, rr := range rrs {
		if rr.Header.Class&^flush != dns.ClassINET {
			continue
		}
		name := rr.Header.Name.String()
		var host string
		switch body := rr.Body.(type) {
		case *dns.PTRResource:
			if asciiLower(name) != serviceName {
				continue
			}
			name = body.PTR.String()
		case *dns.SRVResource:
			host = asciiLower(body.Target.String())
			// The host survives an instance rename. Ignore looped-back
			// advertisements for our previous name, even if still queued.
			if body.Port == 0 || !validName(host) || !strings.HasSuffix(host, ".local.") ||
				(host == local.host && body.Port == local.port) {
				continue
			}
		case *dns.TXTResource:
		default:
			continue
		}
		id := instanceName(name)
		if id == "" || id == local.instance {
			continue
		}
		s := c.services[id]
		if s == nil {
			if rr.Header.TTL == 0 {
				continue
			}
			if len(c.services) >= maxEntries {
				c.evict(now)
			}
			s = new(service)
			c.services[id] = s
		}
		until := expiry(now, rr.Header.TTL)
		switch body := rr.Body.(type) {
		case *dns.PTRResource:
			s.ptr, s.ptrTTL = until, min(rr.Header.TTL, maxTTL)
		case *dns.SRVResource:
			if rr.Header.TTL == 0 && (s.host != host || s.port != body.Port) {
				continue
			}
			s.srv, s.host, s.port = until, host, body.Port
			if c.hosts[host] == nil {
				// Each service references at most one target. After switching
				// to a new one, at least one old slot must be unreferenced.
				if len(c.hosts) >= maxEntries {
					c.expire(now)
				}
				c.hosts[host] = make(map[netip.Addr]time.Time)
			}
		case *dns.TXTResource:
			s.txt, s.version = until, ""
			for _, item := range body.TXT {
				if key, v, ok := strings.Cut(item, "="); ok && asciiLower(key) == "v" {
					s.version = v
					break
				}
			}
		}
		if rr.Header.TTL != 0 {
			c.sequence++
			s.updated = c.sequence
		}
	}

	// Only retain addresses of SRV targets, including SRVs later in this packet.
	// Flush an entire RRset once, not each address introduced by its siblings.
	type rrset struct {
		host string
		v4   bool
	}
	flushed := make(map[rrset]bool)
	for _, rr := range rrs {
		host := asciiLower(rr.Header.Name.String())
		ips := c.hosts[host]
		if ips == nil || rr.Header.Class&^flush != dns.ClassINET {
			continue
		}
		var ip netip.Addr
		switch body := rr.Body.(type) {
		case *dns.AResource:
			ip = netip.AddrFrom4(body.A)
		case *dns.AAAAResource:
			ip = netip.AddrFrom16(body.AAAA)
		default:
			continue
		}
		if !nic.onLink(ip) {
			continue
		}
		ip = nic.scoped(ip)
		key := rrset{host, ip.Is4()}
		if rr.Header.Class&flush != 0 && !flushed[key] && rr.Header.TTL != 0 {
			for old, until := range ips {
				if old.Is4() == ip.Is4() && until.After(now.Add(time.Second)) {
					ips[old] = now.Add(time.Second)
				}
			}
			flushed[key] = true
		}
		if _, exists := ips[ip]; exists || (rr.Header.TTL > 0 && len(ips) < 64) {
			ips[ip] = expiry(now, rr.Header.TTL)
		}
	}
}

func (c *cache) expire(now time.Time) {
	used := make(map[string]bool)
	for id, s := range c.services {
		if !now.Before(s.txt) {
			s.version = ""
		}
		if now.Before(s.srv) {
			used[s.host] = true
		} else if !now.Before(s.ptr) && !now.Before(s.txt) {
			delete(c.services, id)
		}
	}
	for host, ips := range c.hosts {
		if !used[host] {
			delete(c.hosts, host)
			continue
		}
		for ip, until := range ips {
			if !now.Before(until) {
				delete(ips, ip)
			}
		}
	}
}

// Pack each name independently so a bad follow-up cannot cancel the browse.
// Even uncompressed, ten questions and 48 PTRs fit in one mDNS packet.
func (c *cache) browse(now time.Time, local registration) []byte {
	b := dns.NewBuilder(nil, dns.Header{})
	b.EnableCompression()
	b.StartQuestions()
	b.Question(question(serviceName, dns.TypePTR))
	questions := 1
	ask := func(name string) {
		// A failed pack can leave suffixes in the builder's compression table.
		if questions < 10 && validName(name) && b.Question(question(name, dns.TypeALL)) == nil {
			questions++
		}
	}
	for id, s := range c.services {
		if questions >= 10 {
			break
		}
		if !now.Before(s.ptr) {
			continue
		}
		if !now.Before(s.srv) || !now.Before(s.txt) {
			ask(id + "." + serviceName)
		}
		if now.Before(s.srv) && len(c.hosts[s.host]) == 0 {
			ask(s.host)
		}
	}

	b.StartAnswers()
	h := dns.ResourceHeader{Name: dns.MustNewName(serviceName), Class: dns.ClassINET, TTL: ttl}
	b.PTRResource(h, dns.PTRResource{PTR: dns.MustNewName(local.name())})
	answers := 1
	for id, s := range c.services {
		if answers >= 48 {
			break
		}
		remaining := s.ptr.Sub(now) / time.Second
		if s.ptrTTL == 0 || remaining < time.Duration((s.ptrTTL+1)/2) {
			continue
		}
		h.TTL = uint32(remaining)
		name := id + "." + serviceName
		if validName(name) && b.PTRResource(h, dns.PTRResource{PTR: dns.MustNewName(name)}) == nil {
			answers++
		}
	}
	buf, _ := b.Finish()
	return buf
}
