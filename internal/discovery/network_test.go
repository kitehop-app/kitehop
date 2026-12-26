package discovery

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"slices"
	"testing"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
	"syscall"
)

func TestJoinAddresses(t *testing.T) {
	nets := []network{
		{addrs: prefixes("169.254.1.1/16", "fe80::1/64", "fd00::5/64")},
		{addrs: prefixes("169.254.1.2/16", "192.0.2.9/24", "2001:db8::1/64")},
		{addrs: prefixes("192.0.2.9/24")},
		{addrs: prefixes("fe80::2/64")},
	}
	for _, tc := range []struct {
		listen string
		want   []string
	}{
		{"[::]:40123", []string{"192.0.2.9:40123", "[fd00::5]:40123"}},
		{"0.0.0.0:40123", []string{"169.254.1.1:40123", "192.0.2.9:40123"}},
		{"[2001:db8::1]:45873", []string{"[2001:db8::1]:45873"}},
		{"127.0.0.1:45873", nil},
		{"192.0.2.10:45873", nil},
	} {
		var got []string
		for _, a := range joinAddresses(netip.MustParseAddrPort(tc.listen), nets) {
			got = append(got, a.String())
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.listen, got, tc.want)
		}
	}
}

func TestSecondaryAddressChange(t *testing.T) {
	l := testLink("lan", "192.168.1.1/24", "2001:db8::1/64", "2001:db8::2/64")
	l.sockets["udp6"] = &socket{nic: l.network}
	l.last, l.probes = time.Unix(100, 0), 3
	b := browser{local: register(8000), links: map[string]*link{l.Name: l}}
	peer := register(8001)
	l.receive(l.last, b.local, l.network, peer.records(l.addrs, ttl))
	next := l.network
	next.addrs = prefixes("192.168.1.1/24", "2001:db8::1/64", "2001:db8::3/64")
	b.refresh([]network{next})
	if b.links[l.Name] != l || !slices.Equal(l.addrs, next.addrs) || l.services[peer.instance] == nil || !l.pending || l.probes != 3 {
		t.Fatal("address rotation should refresh the announcement in place")
	}
	next.addrs = prefixes("10.0.0.1/24", "2001:db8::1/64", "2001:db8::3/64")
	if l.sameLink(next) {
		t.Fatal("a new subnet must retire the old link")
	}
}

func TestRetiredLinkSendsNoGoodbye(t *testing.T) {
	listenLocal := func() *net.UDPConn {
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	receiver := listenLocal()
	l := testLink("lan", "192.168.1.1/24")
	l.last = time.Unix(100, 0)
	s := l.sockets["udp4"]
	s.UDPConn, s.done = listenLocal(), make(chan struct{})
	s.group = receiver.LocalAddr().(*net.UDPAddr).AddrPort()
	b := browser{local: register(8000), links: map[string]*link{l.Name: l}}
	b.refresh(nil)
	if err := receiver.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := receiver.ReadFromUDP(make([]byte, maxPacketSize)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("unexpected packet or read error on retired link: %v", err)
	}
}

func TestMulticastSocketReuse(t *testing.T) {
	nets, err := networks("")
	if err != nil {
		t.Fatal(err)
	}
	if len(nets) == 0 {
		t.Skip("no active multicast interface")
	}
	for _, family := range []string{"udp4", "udp6"} {
		for _, n := range nets {
			if !slices.ContainsFunc(n.addrs, func(p netip.Prefix) bool { return p.Addr().Is4() == (family == "udp4") }) {
				continue
			}
			rx, err := listen(n, family)
			if err != nil {
				t.Logf("%s %s: %v", n.Name, family, err)
				continue
			}
			tx, err := listen(n, family)
			if err != nil {
				rx.stop()
				t.Fatalf("cannot share port 5353 on %s: %v", n.Name, err)
			}
			defer tx.stop()
			packets := make(chan packet, 4)
			done := make(chan struct{})
			go func() {
				defer close(done)
				rx.read(packets)
			}()
			defer func() { rx.stop(); <-done }()
			q := question(register(8000).name(), dns.TypeTXT)
			buf := packed(t, dns.Message{Questions: []dns.Question{q}})
			if _, err := tx.WriteToUDPAddrPort(buf, tx.group); err != nil {
				// Some hosts, such as sandboxed CI runners, block multicast.
				if errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) {
					t.Logf("%s %s: %v", n.Name, family, err)
					continue
				}
				t.Fatal(err)
			}
			deadline := time.After(2 * time.Second)
			for {
				select {
				case p := <-packets:
					if p.err != nil {
						t.Fatal(p.err)
					}
					if slices.Contains(p.msg.Questions, q) {
						t.Logf("%s %s: multicast query received on shared port 5353", n.Name, family)
						return
					}
				case <-deadline:
					t.Fatalf("no multicast loopback on %s %s", n.Name, family)
				}
			}
		}
	}
	t.Skip("no interface could join the multicast group")
}
