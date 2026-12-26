package discovery

import (
	"errors"
	"net"
	"net/netip"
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
	buf := make([]byte, 65536)
	control := make([]byte, 256)
	for {
		n, cn, _, from, err := s.ReadMsgUDPAddrPort(buf, control)
		p := packet{sock: s, err: err}
		if err == nil {
			// Linux can deliver packets from other joins on the same port.
			// Windows may supply no interface metadata; still check zone and subnet.
			if from.Port() != 5353 || !s.nic.onLink(from.Addr().Unmap()) || !s.incoming(control[:cn]) {
				continue
			}
			if p.msg.Unpack(buf[:n]) != nil || p.msg.OpCode != 0 || p.msg.RCode != dns.RCodeSuccess {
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
