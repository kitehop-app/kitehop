package discovery

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
)

func packed(t *testing.T, m dns.Message) []byte {
	t.Helper()
	buf, err := m.Pack()
	if err != nil {
		t.Fatal(err)
	}
	return buf
}

func decoded(t *testing.T, buf []byte) dns.Message {
	t.Helper()
	m, ok := parsePacket(buf)
	if !ok {
		t.Fatal("packet rejected")
	}
	return m
}

func wire(t *testing.T, m dns.Message) dns.Message {
	t.Helper()
	return decoded(t, packed(t, m))
}

func prefixes(addrs ...string) []netip.Prefix {
	var result []netip.Prefix
	for _, a := range addrs {
		result = append(result, netip.MustParsePrefix(a))
	}
	return result
}

func TestRegistration(t *testing.T) {
	r, other := register(4321), register(4321)
	if r.instance == other.instance || r.host == other.host || r.instance == "" || !strings.HasSuffix(r.host, ".local.") {
		t.Fatalf("bad random labels: %+v, %+v", r, other)
	}
	addrs := prefixes("192.168.1.8/24", "fe80::1/64")
	m := wire(t, r.response(addrs, ttl))
	if !m.Response || !m.Authoritative || len(m.Answers) != 5 {
		t.Fatalf("unexpected announcement: %+v", m)
	}
	ptr, srv, txt := m.Answers[0], m.Answers[1], m.Answers[2]
	if ptr.Header.Name.String() != "_kitehop._tcp.local." || ptr.Header.Class != dns.ClassINET ||
		ptr.Body.(*dns.PTRResource).PTR.String() != r.name() || srv.Header.Name.String() != r.name() ||
		srv.Body.(*dns.SRVResource).Port != 4321 || srv.Body.(*dns.SRVResource).Target.String() != r.host ||
		!slices.Equal(txt.Body.(*dns.TXTResource).TXT, []string{"v=1.0"}) {
		t.Fatalf("unexpected service metadata: %+v", m.Answers)
	}
	for i, rr := range wire(t, r.response(addrs, 0)).Answers {
		if rr.Header.TTL != 0 || (rr.Header.Class&flush != 0) != (i > 0) {
			t.Fatalf("invalid goodbye: %+v", rr)
		}
	}
	probe := wire(t, r.probe(addrs))
	if r.conflict(probe.Authorities) || len(probe.Authorities) != 4 || !r.requested(probe) {
		t.Fatal("own probe should be recognizable and non-conflicting")
	}
	q := question(strings.ToUpper(serviceName), dns.TypePTR)
	q.Class |= flush // QU bit in a question
	if !r.requested(dns.Message{Questions: []dns.Question{q}}) ||
		r.requested(dns.Message{Questions: []dns.Question{question("_other._tcp.local.", dns.TypePTR)}}) {
		t.Fatal("incorrect question filtering")
	}
}

func testLink(name string, addrs ...string) *link {
	n := network{Interface: net.Interface{Name: name}, addrs: prefixes(addrs...)}
	s := &socket{nic: n, group: netip.MustParseAddrPort("224.0.0.251:5353")}
	return &link{network: n, sockets: map[string]*socket{"udp4": s}}
}

func TestPeerLifecycle(t *testing.T) {
	now := time.Unix(1000, 0)
	a := testLink("lan", "192.168.1.5/24", "fe80::1/64")
	b := testLink("wifi", "10.0.0.5/24", "fe80::1/64")
	var events []Event
	br := browser{local: register(1234), links: map[string]*link{a.Name: a, b.Name: b}, notify: func(e Event) { events = append(events, e) }}
	step := func(elapsed time.Duration) {
		now = now.Add(elapsed)
		for _, l := range br.links {
			l.expire(now)
		}
		br.report(now)
	}
	peer := register(1234) // A different process can share our IP or port.
	check := func(kind Kind, addresses ...string) {
		t.Helper()
		if len(events) != 1 {
			t.Fatalf("want one %s, got %+v", kind, events)
		}
		e := events[0]
		var want []netip.AddrPort
		for _, addr := range addresses {
			want = append(want, netip.MustParseAddrPort(addr))
		}
		if e.Kind != kind || e.Instance != peer.instance || e.Host != peer.host || e.Version != version || !slices.Equal(e.Addresses, want) {
			t.Fatalf("want %s %v; got %+v", kind, want, e)
		}
		events = nil
	}
	send := func(l *link, m dns.Message) { br.receive(now, packet{sock: l.sockets["udp4"], msg: wire(t, m)}) }
	send(a, br.local.response(a.addrs, ttl))
	ips := prefixes("192.168.1.5/24", "fe80::2/64", "10.0.0.6/24", "127.0.0.1/8", "0.0.0.0/0", "224.0.0.1/4")
	msg := peer.response(ips, ttl)
	ptr := msg
	ptr.Answers = msg.Answers[:1]
	send(a, ptr)
	step(time.Second)
	if len(events) > 0 || len(decoded(t, a.browse(now, br.local)).Questions) < 2 {
		t.Fatal("self or unresolved service reported, or no follow-up query")
	}
	// The SRV and TXT arrive later. Addresses in the additional section
	// can arrive in any order; only those on this link are candidates.
	rest := msg
	rest.Answers, rest.Additionals = msg.Answers[1:3], msg.Answers[3:]
	send(a, rest)
	step(0)
	check(Found, "192.168.1.5:1234", "[fe80::2%lan]:1234")
	send(a, msg)
	step(0)
	send(b, msg)
	step(0)
	check(Updated, "10.0.0.6:1234", "192.168.1.5:1234", "[fe80::2%lan]:1234", "[fe80::2%wifi]:1234")
	send(a, peer.response(ips, 0))
	step(500 * time.Millisecond)
	if len(events) != 0 {
		t.Fatal("goodbye should allow a one-second grace period")
	}
	step(500 * time.Millisecond)
	check(Updated, "10.0.0.6:1234", "[fe80::2%wifi]:1234")
	step((ttl - 1) * time.Second)
	check(Lost, "10.0.0.6:1234", "[fe80::2%wifi]:1234")
	send(a, msg)
	step(0)
	check(Found, "192.168.1.5:1234", "[fe80::2%lan]:1234")
	send(a, peer.response(ips, 0))
	step(time.Second)
	check(Lost, "192.168.1.5:1234", "[fe80::2%lan]:1234")
}

func TestConflictAndNetworkChange(t *testing.T) {
	for _, probe := range []bool{true, false} {
		now := time.Unix(100, 0)
		l := testLink("lan", "192.168.1.5/24")
		local, other := register(4321), register(4321)
		other.instance = local.instance
		br := browser{local: local, links: map[string]*link{"lan": l}}
		msg := other.response(l.addrs, ttl)
		if probe {
			msg = other.probe(l.addrs)
		} else {
			l.last = now
		}
		br.receive(now, packet{sock: l.sockets["udp4"], msg: wire(t, msg)})
		if br.local.instance == local.instance || !l.last.IsZero() || l.probes != 0 || br.local.port != 4321 {
			t.Fatal("must reprobe with a fresh name on collision")
		}
		var events []Event
		br.notify = func(e Event) { events = append(events, e) }
		sock := l.sockets["udp4"]
		br.receive(now, packet{sock: sock, msg: wire(t, other.response(l.addrs, ttl))})
		br.receive(now, packet{sock: sock, msg: wire(t, local.response(l.addrs, ttl))})
		br.report(now)
		if len(events) != 1 || events[0].Host != other.host || events[0].Kind != Found {
			t.Fatalf("expected only the other owner: %+v", events)
		}
		l.sockets = nil // simulate the link going down before the next scan
		br.refresh(nil)
		br.report(now)
		if len(events) != 2 || events[1].Kind != Lost {
			t.Fatalf("network removal should discard its peer cache: %+v", events)
		}
		// A delayed packet from the old link must not leak into the new LAN.
		replacement := testLink("lan", "10.1.2.3/24")
		br.links["lan"] = replacement
		br.receive(now, packet{sock: sock, msg: wire(t, other.response(replacement.addrs, ttl))})
		if len(replacement.services) != 0 {
			t.Fatal("received a packet from a retired socket")
		}
	}
}

func TestInterfaceSelection(t *testing.T) {
	for _, name := range []string{"lan", "en0", "Wi-Fi", "Ethernet 2", "wlp3s0"} {
		if !eligible(net.Interface{Name: name, Flags: net.FlagUp | net.FlagMulticast}, "") {
			t.Errorf("skipped %s", name)
		}
	}
	for _, name := range []string{"docker0", "awdl0", "llw0", "utun2", "vEthernet (WSL)", "veth12", "virbr0"} {
		n := net.Interface{Name: name, Flags: net.FlagUp | net.FlagMulticast}
		if eligible(n, "") || !eligible(n, name) || eligible(n, "en0") {
			t.Errorf("unexpected interface filter for %s", name)
		}
	}
	for _, flags := range []net.Flags{net.FlagUp, net.FlagMulticast, net.FlagLoopback | net.FlagUp | net.FlagMulticast, net.FlagPointToPoint | net.FlagUp | net.FlagMulticast} {
		if eligible(net.Interface{Name: "lan", Flags: flags}, "") {
			t.Errorf("unexpected flags %v", flags)
		}
	}
}

func TestRun(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	notify := func(Event) { t.Fatal("unexpected notification") }
	if err := (Config{}).Run(ctx, notify); err == nil {
		t.Fatal("accepted port zero")
	}
	if err := (Config{Port: 1234}).Run(ctx, notify); err != nil {
		t.Fatal(err)
	}
}
