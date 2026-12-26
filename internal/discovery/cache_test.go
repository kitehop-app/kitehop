package discovery

import (
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
)

func TestNameBytesAndBrowse(t *testing.T) {
	now := time.Unix(100, 0)
	local := register(8000)
	l := testLink("lan", "192.168.0.1/24")
	// U+023A grows from two to three bytes under Unicode case folding.
	label := strings.Repeat("Ⱥ", 31) + "X"
	peer := registration{"Aİ\xff", label + ".LOCAL.", 8001}
	m := wire(t, peer.response(nil, ^uint32(0)))
	l.receive(now, local, l.network, m.Answers)
	s := l.services["aİ\xff"]
	wantHost := strings.Repeat("Ⱥ", 31) + "x.local."
	if s == nil || s.host != wantHost {
		t.Fatalf("changed non-ASCII bytes: %+v", s)
	}
	// Even a broken cache entry must not poison the rest of the query.
	l.services["bad"] = &service{ptr: s.ptr, srv: s.srv, txt: s.txt, host: strings.Repeat("x", 64) + ".local."}
	l.services[strings.Repeat("y", 64)] = &service{ptr: s.ptr, ptrTTL: s.ptrTTL}
	var q dns.Message
	if err := q.Unpack(l.browse(now, local)); err != nil {
		t.Fatal(err)
	}
	if len(q.Questions) != 2 || q.Questions[0] != question(serviceName, dns.TypePTR) ||
		q.Questions[1] != question(wantHost, dns.TypeALL) || len(q.Answers) != 2 {
		t.Fatalf("lost valid questions or PTRs: %+v", q)
	}
}

func TestInvalidSRVDoesNotAllocate(t *testing.T) {
	now := time.Unix(100, 0)
	local := register(8000)
	var c cache
	for _, peer := range []registration{
		{"a", "a.local.", 0}, {"b", "b.invalid.", 8001}, {"c", "c..local.", 8001},
		{"d", local.host, local.port}, {"e", strings.Repeat("x", 64) + ".local.", 8001},
		{"f", ".local.", 8001}, {strings.Repeat("z", 64), "z.local.", 8001},
	} {
		c.receive(now, local, network{}, peer.records(nil, ttl)[1:2])
	}
	if len(c.services) != 0 || len(c.hosts) != 0 {
		t.Fatalf("invalid SRVs cached: %v %v", c.services, c.hosts)
	}
}

func TestCacheTTL(t *testing.T) {
	now := time.Unix(100, 0)
	local, peer := register(8000), register(8001)
	l := testLink("lan", "192.168.0.1/24")
	l.receive(now, local, l.network, wire(t, peer.response(l.addrs, ^uint32(0))).Answers)
	s := l.services[peer.instance]
	end := now.Add(120 * time.Second)
	if s == nil || s.ptr != end || s.srv != end || s.txt != end || l.hosts[peer.host][l.addrs[0].Addr()] != end {
		t.Fatalf("uncapped lifetime: %+v %v", s, l.hosts)
	}
	l.expire(end)
	if len(l.services) != 0 || len(l.hosts) != 0 {
		t.Fatal("expired records remain cached")
	}
}

func TestCacheEviction(t *testing.T) {
	now := time.Unix(100, 0)
	local := register(8000)
	l := testLink("lan", "192.168.0.1/24")
	add := func(i int, resolved bool) {
		r := registration{fmt.Sprint(i), fmt.Sprintf("host%d.local.", i), 8001}
		rrs := r.records(l.addrs, ttl)
		if !resolved {
			rrs = rrs[:1]
		}
		l.receive(now, local, l.network, rrs)
	}
	for i := range maxEntries {
		add(i, i != 1 && i != 2)
	}
	add(maxEntries, true)
	if len(l.services) != maxEntries || l.services["1"] != nil || l.services["2"] == nil || l.services["0"] == nil {
		t.Fatal("did not evict oldest unresolved service first")
	}
	add(maxEntries+1, true)
	add(maxEntries+2, true)
	if len(l.services) != maxEntries || len(l.hosts) != maxEntries || l.services["0"] != nil || l.services["2"] != nil || l.hosts["host0.local."] != nil {
		t.Fatal("did not reclaim oldest resolved service and its target")
	}
	// Repeated target changes before the next clock tick must stay bounded.
	for i := range maxEntries + 1 {
		r := registration{"3", fmt.Sprintf("new%d.local.", i), 8001}
		l.receive(now, local, l.network, r.records(nil, ttl)[1:2])
		if len(l.hosts) > maxEntries || l.hosts[r.host] == nil || l.hosts["host4.local."] == nil {
			t.Fatalf("target change %d: %d hosts", i, len(l.hosts))
		}
	}
}

func TestKnownAnswers(t *testing.T) {
	now := time.Unix(100, 0)
	local, peer := register(8000), register(8001)
	l := testLink("lan", "192.168.0.1/24")
	b := browser{local: local, links: map[string]*link{l.Name: l}}
	l.receive(now, local, l.network, peer.records(l.addrs, ttl))
	query := decoded(t, l.browse(now.Add(15*time.Second), local))
	if len(query.Answers) != 2 || query.Answers[1].Header.TTL != 15 || peer.requested(query) {
		t.Fatalf("expected peer suppression at half life: %+v", query.Answers)
	}
	b.receive(now, packet{sock: l.sockets["udp4"], msg: query})
	if l.pending {
		t.Fatal("looped-back query triggered an announcement")
	}
	query.Answers[0].Header.TTL = ttl/2 - 1
	b.receive(now, packet{sock: l.sockets["udp4"], msg: query})
	if !l.pending {
		t.Fatal("stale PTR suppressed an answer")
	}
	query = decoded(t, l.browse(now.Add(16*time.Second), local))
	if len(query.Answers) != 1 || !peer.requested(query) {
		t.Fatal("stale PTR still advertised as known")
	}
	delete(l.hosts, peer.host)
	if !peer.requested(decoded(t, l.browse(now, local))) {
		t.Fatal("known PTR suppressed a missing address lookup")
	}
}

func TestReportStableVersion(t *testing.T) {
	now := time.Unix(100, 0)
	a, z := testLink("a", "192.168.1.1/24"), testLink("z", "10.0.0.1/24")
	var events []Event
	b := browser{local: register(8000), links: map[string]*link{"z": z, "a": a}, notify: func(e Event) { events = append(events, e) }}
	peer := register(8001)
	for _, l := range b.links {
		l.receive(now, b.local, l.network, peer.records(l.addrs, ttl))
		l.services[peer.instance].version = l.Name
	}
	for range 50 {
		b.report(now)
	}
	if len(events) != 1 || events[0].Version != "a" || len(events[0].Addresses) != 2 || events[0].Addresses[0].Addr() != netip.MustParseAddr("10.0.0.1") {
		t.Fatalf("unstable aggregation: %+v", events)
	}
}
