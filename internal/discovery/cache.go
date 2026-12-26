package discovery

import (
	"net/netip"
	"strings"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
)

// DNS-SD records may arrive in separate packets. Keep each link's records
// separate: .local names and link-local addresses only have meaning there.
type cache struct {
	services map[string]*service
	hosts    map[string]map[netip.Addr]time.Time
}

type service struct {
	ptr, srv, txt time.Time
	host, version string
	port          uint16
}

func instanceName(fqdn string) string {
	label, ok := strings.CutSuffix(strings.ToLower(fqdn), "."+serviceName)
	if !ok || len(label) > 63 || strings.Contains(label, ".") {
		return ""
	}
	return label
}

func expiry(now time.Time, ttl uint32) time.Time {
	// Leave one second for another responder to rescue a goodbye (RFC 6762 §10.1).
	return now.Add(time.Duration(max(ttl, 1)) * time.Second)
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
		switch body := rr.Body.(type) {
		case *dns.PTRResource:
			if !strings.EqualFold(name, serviceName) {
				continue
			}
			name = body.PTR.String()
		case *dns.SRVResource, *dns.TXTResource:
		default:
			continue
		}
		id := instanceName(name)
		if id == "" || id == local.instance {
			continue
		}
		s := c.services[id]
		if s == nil {
			if rr.Header.TTL == 0 || len(c.services) >= 512 {
				continue
			}
			s = new(service)
			c.services[id] = s
		}
		until := expiry(now, rr.Header.TTL)
		switch body := rr.Body.(type) {
		case *dns.PTRResource:
			s.ptr = until
		case *dns.SRVResource:
			host := strings.ToLower(body.Target.String())
			// The host survives an instance rename. Ignore looped-back
			// advertisements for our previous name, even if still queued.
			if (host == local.host && body.Port == local.port) || len(host) > 254 || !strings.HasSuffix(host, ".local.") {
				continue
			}
			if rr.Header.TTL == 0 && (s.host != host || s.port != body.Port) {
				continue
			}
			s.srv, s.host, s.port = until, host, body.Port
			if c.hosts[host] == nil {
				c.hosts[host] = make(map[netip.Addr]time.Time)
			}
		case *dns.TXTResource:
			s.txt, s.version = until, ""
			for _, item := range body.TXT {
				if key, v, ok := strings.Cut(item, "="); ok && strings.EqualFold(key, "v") {
					s.version = v
					break
				}
			}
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
		host := strings.ToLower(rr.Header.Name.String())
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

func (c *cache) browse(now time.Time) dns.Message {
	qs := []dns.Question{question(serviceName, dns.TypePTR)}
	for id, s := range c.services {
		if !now.Before(s.ptr) || len(qs) >= 10 {
			continue
		}
		if !now.Before(s.srv) || !now.Before(s.txt) {
			qs = append(qs, question(id+"."+serviceName, dns.TypeALL))
		}
		if now.Before(s.srv) && len(c.hosts[s.host]) == 0 {
			qs = append(qs, question(s.host, dns.TypeALL))
		}
	}
	return dns.Message{Questions: qs}
}
