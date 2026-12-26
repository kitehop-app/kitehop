package discovery

import (
	"crypto/rand"
	"net/netip"
	"strings"

	dns "golang.org/x/net/dns/dnsmessage"
)

const (
	serviceName = "_kitehop._tcp.local."
	version     = "1.0"
	ttl         = 30 // seconds; browse again well before expiry
	flush       = dns.Class(1 << 15)
)

type registration struct {
	instance string
	host     string
	port     uint16
}

func randomLabel() string { return strings.ToLower(rand.Text()) }

func register(port uint16) registration {
	// A separate random SRV target distinguishes even same-name, same-port
	// registrations. Never ask the OS for the computer or account name.
	return registration{randomLabel(), randomLabel() + ".local.", port}
}

func (r registration) name() string { return r.instance + "." + serviceName }

func question(name string, typ dns.Type) dns.Question {
	return dns.Question{Name: dns.MustNewName(name), Type: typ, Class: dns.ClassINET}
}

func (r registration) records(addrs []netip.Prefix, lifetime uint32) []dns.Resource {
	unique := func(name string, data dns.ResourceBody) dns.Resource {
		return dns.Resource{
			Header: dns.ResourceHeader{Name: dns.MustNewName(name), Class: dns.ClassINET | flush, TTL: lifetime},
			Body:   data,
		}
	}
	host := dns.MustNewName(r.host)
	rrs := []dns.Resource{
		{
			Header: dns.ResourceHeader{Name: dns.MustNewName(serviceName), Class: dns.ClassINET, TTL: lifetime},
			Body:   &dns.PTRResource{PTR: dns.MustNewName(r.name())},
		},
		unique(r.name(), &dns.SRVResource{Target: host, Port: r.port}),
		unique(r.name(), &dns.TXTResource{TXT: []string{"v=" + version}}),
	}
	for _, prefix := range addrs {
		ip := prefix.Addr()
		if ip.Is4() {
			rrs = append(rrs, unique(r.host, &dns.AResource{A: ip.As4()}))
		} else {
			rrs = append(rrs, unique(r.host, &dns.AAAAResource{AAAA: ip.As16()}))
		}
	}
	return rrs
}

func (r registration) response(addrs []netip.Prefix, lifetime uint32) dns.Message {
	return dns.Message{
		Header:  dns.Header{Response: true, Authoritative: true},
		Answers: r.records(addrs, lifetime),
	}
}

func (r registration) probe(addrs []netip.Prefix) dns.Message {
	// RFC 6762 section 8.1: propose the unique records, not the shared PTR.
	rrs := r.records(addrs, ttl)[1:]
	for i := range rrs {
		rrs[i].Header.Class = dns.ClassINET
	}
	return dns.Message{
		Questions:   []dns.Question{question(r.name(), dns.TypeALL), question(r.host, dns.TypeALL)},
		Authorities: rrs,
	}
}

func (r registration) requested(questions []dns.Question) bool {
	for _, q := range questions {
		if c := q.Class &^ flush; c != dns.ClassINET && c != dns.ClassANY {
			continue
		}
		anyType := q.Type == dns.TypeALL
		switch strings.ToLower(q.Name.String()) {
		case serviceName:
			if anyType || q.Type == dns.TypePTR {
				return true
			}
		case r.name():
			if anyType || q.Type == dns.TypeSRV || q.Type == dns.TypeTXT {
				return true
			}
		case r.host:
			if anyType || q.Type == dns.TypeA || q.Type == dns.TypeAAAA {
				return true
			}
		}
	}
	return false
}

func (r registration) conflict(rrs []dns.Resource) bool {
	for _, rr := range rrs {
		srv, ok := rr.Body.(*dns.SRVResource)
		if ok && rr.Header.TTL != 0 && strings.EqualFold(rr.Header.Name.String(), r.name()) &&
			(srv.Port != r.port || !strings.EqualFold(srv.Target.String(), r.host)) {
			return true
		}
	}
	return false
}
