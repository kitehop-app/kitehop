package discovery

import (
	"errors"
	"maps"
	"net"
	"net/netip"
	"runtime"
	"slices"
	"strings"

	dns "golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

type network struct {
	net.Interface
	addrs []netip.Prefix
}

func (n network) subnets() map[netip.Prefix]bool {
	result := make(map[netip.Prefix]bool)
	for _, p := range n.addrs {
		result[p.Masked()] = true
	}
	return result
}

func (n network) sameLink(next network) bool {
	if n.Name != next.Name || n.Index != next.Index {
		return false
	}
	if slices.Equal(n.addrs, next.addrs) {
		return true
	}
	// Keep the socket's immutable on-link filter valid across temporary
	// address rotation. Require a stable address and unchanged subnets.
	return slices.ContainsFunc(n.addrs, func(p netip.Prefix) bool {
		return slices.Contains(next.addrs, p)
	}) && maps.Equal(n.subnets(), next.subnets())
}

func eligible(n net.Interface, only string) bool {
	const required = net.FlagUp | net.FlagMulticast
	if n.Flags&required != required || n.Flags&net.FlagLoopback != 0 {
		return false
	}
	if only != "" {
		return n.Name == only
	}
	if n.Flags&net.FlagPointToPoint != 0 {
		return false
	}
	// There is no portable virtual-interface flag. Skip common local-only
	// bridges, tunnels and Apple peer-to-peer links; allow explicit opt-in.
	name := strings.ToLower(n.Name)
	for _, prefix := range []string{"awdl", "llw", "utun", "tun", "tap", "wg", "tailscale", "docker", "veth", "virbr", "br-", "vmnet", "vboxnet", "vethernet"} {
		if strings.HasPrefix(name, prefix) {
			return false
		}
	}
	return true
}

func usable(ip netip.Addr) bool {
	return !ip.Is4In6() && (ip.IsGlobalUnicast() || ip.IsLinkLocalUnicast())
}

func (n network) scoped(ip netip.Addr) netip.Addr {
	if ip.Is6() && ip.IsLinkLocalUnicast() {
		return ip.WithZone(n.Name)
	}
	return ip
}

func (n network) onLink(ip netip.Addr) bool {
	if !usable(ip) || (ip.Zone() != "" && ip.Zone() != n.Name) {
		return false
	}
	for _, p := range n.addrs {
		if p.Contains(ip.WithZone("")) {
			return true
		}
	}
	return false
}

func networks(only string) ([]network, error) {
	nics, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var result []network
	for _, nic := range nics {
		if !eligible(nic, only) {
			continue
		}
		addrs, err := nic.Addrs()
		if err != nil {
			continue // The interface may have disappeared since enumeration.
		}
		n := network{Interface: nic}
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil && usable(p.Addr()) {
				n.addrs = append(n.addrs, p)
			}
		}
		if len(n.addrs) > 0 {
			slices.SortFunc(n.addrs, netip.Prefix.Compare)
			result = append(result, n)
		}
	}
	return result, nil
}

// JoinAddresses returns manual pairing targets even when multicast discovery
// is blocked. Use the actual listener port, including for an ephemeral bind.
func JoinAddresses(listen string) []netip.AddrPort {
	bound, err := netip.ParseAddrPort(listen)
	if err != nil || bound.Port() == 0 {
		return nil
	}
	nets, _ := networks("")
	return joinAddresses(bound, nets)
}

func joinAddresses(bound netip.AddrPort, nets []network) []netip.AddrPort {
	host := bound.Addr().Unmap()
	var result []netip.AddrPort
	for _, n := range nets {
		// Addresses are sorted IPv4 first. Show one per interface, without
		// copying an IPv6 scope that only means something on this computer.
		var fallback netip.Addr
		for _, p := range n.addrs {
			ip := p.Addr()
			if !usable(ip) || ip.Is6() && ip.IsLinkLocalUnicast() {
				continue
			}
			if host.Is4() && !ip.Is4() || !host.IsUnspecified() && host != ip {
				continue
			}
			fallback = ip
			if !ip.IsLinkLocalUnicast() {
				break
			}
		}
		if fallback.IsValid() {
			result = append(result, netip.AddrPortFrom(fallback, bound.Port()))
		}
	}
	slices.SortFunc(result, netip.AddrPort.Compare)
	return slices.Compact(result)
}

// A socket belongs to one interface and one address family. ListenMulticastUDP
// sets the outbound interface and the OS-specific reuse options for port 5353.
type socket struct {
	*net.UDPConn
	nic   network
	group netip.AddrPort
	done  chan struct{}
}

func listen(n network, family string) (*socket, error) {
	group := netip.MustParseAddrPort("224.0.0.251:5353")
	if family == "udp6" {
		group = netip.MustParseAddrPort("[ff02::fb]:5353")
	}
	conn, err := net.ListenMulticastUDP(family, &n.Interface, net.UDPAddrFromAddrPort(group))
	if err != nil {
		return nil, err
	}
	// ListenMulticastUDP disables loopback. Local browsers (including the
	// system's Bonjour daemon) need to see our packets too.
	if family == "udp4" {
		p := ipv4.NewPacketConn(conn)
		_ = p.SetControlMessage(ipv4.FlagInterface, true)
		err = errors.Join(p.SetMulticastLoopback(true), p.SetMulticastTTL(255))
	} else {
		p := ipv6.NewPacketConn(conn)
		_ = p.SetControlMessage(ipv6.FlagInterface, true)
		err = errors.Join(p.SetMulticastLoopback(true), p.SetMulticastHopLimit(255))
		group = netip.AddrPortFrom(group.Addr().WithZone(n.Name), group.Port())
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return &socket{conn, n, group, make(chan struct{})}, nil
}

func (s *socket) stop() {
	close(s.done)
	s.Close()
}

type packet struct {
	sock *socket
	msg  dns.Message
	err  error
}

func (s *socket) read(out chan<- packet) {
	// One extra byte makes even a truncated datagram exceed the limit.
	// Windows reports truncation as a socket error instead of a short read.
	size := maxPacketSize + 1
	if runtime.GOOS == "windows" {
		size = 65536
	}
	buf := make([]byte, size)
	control := make([]byte, 256)
	for {
		n, cn, _, from, err := s.ReadMsgUDPAddrPort(buf, control)
		if n > maxPacketSize {
			continue
		}
		p := packet{sock: s, err: err}
		if err == nil {
			// Linux can deliver packets from other joins on the same port.
			// Windows may supply no interface metadata; still check zone and subnet.
			if from.Port() != 5353 || !s.nic.onLink(from.Addr().Unmap()) || !s.incoming(control[:cn]) {
				continue
			}
			var ok bool
			if p.msg, ok = parsePacket(buf[:n]); !ok {
				continue
			}
		}
		select {
		case out <- p:
		case <-s.done:
			return
		}
		if err != nil {
			return
		}
	}
}

func (s *socket) incoming(control []byte) bool {
	if len(control) == 0 {
		return true
	}
	if s.group.Addr().Is4() {
		var cm ipv4.ControlMessage
		return cm.Parse(control) == nil && (cm.IfIndex == 0 || cm.IfIndex == s.nic.Index)
	}
	var cm ipv6.ControlMessage
	return cm.Parse(control) == nil && (cm.IfIndex == 0 || cm.IfIndex == s.nic.Index)
}
