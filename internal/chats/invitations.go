package chats

import (
	"context"
	"encoding/hex"
	"maps"
	"net"
	"slices"
	"strconv"
	"time"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

// Only a mutually authenticated primary session carries invitations.
// Reconnects retry outstanding offers from the encrypted catalog.
func (s *Server) runInvitations(ctx context.Context, local, remote node.ID, host string, departures bool, in <-chan *pb.ChatControl, send func(*pb.ChatControl) error) {
	select {
	case <-ctx.Done():
		return
	case <-s.started:
	}
	owner, peer := deviceString(local), deviceString(remote)
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	var changed <-chan struct{}
	// One receipt per binding per connection. Missing replies are retried
	// with invitations. A reconnect rechecks the durable state on both ends.
	var sent map[string]string
	if departures {
		sent = map[string]string{}
	}
	round := 0
	for ctx.Err() == nil {
		if changed == nil {
			notices, wake := s.notices(owner, peer, sent)
			notices = ordered(notices, round)
			round++
			changed = wake
			for _, packet := range notices {
				if packet.Step == pb.ChatControl_LEAVE || packet.Step == pb.ChatControl_DISSOLVE {
					sent[hex.EncodeToString(packet.Binding)] = string(packet.MemberProof)
				}
				if send(packet) != nil {
					return
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
			changed = nil
		case <-tick.C:
			changed = nil
		case packet := <-in:
			if packet.Step == pb.ChatControl_DEPARTED {
				key := hex.EncodeToString(packet.Binding)
				if sent[key] == string(packet.MemberProof) {
					sent[key] = ""
				}
				continue
			}
			reply := s.handleInvitation(ctx, owner, peer, host, packet)
			if reply != nil && send(reply) != nil {
				return
			}
		}
	}
}

func signalFor(n *node.Node, binding node.ID, step pb.ChatControl_Step) *pb.ChatControl {
	_, port, _ := net.SplitHostPort(n.Addr())
	p, _ := strconv.Atoi(port)
	id := n.ID()
	return &pb.ChatControl{Step: step, Binding: binding[:], Sender: id[:], Port: uint32(p)}
}
func current(n *node.Node, id string) bool {
	for _, d := range n.Devices() {
		if deviceString(d.ID) == id {
			return d.Current && !d.Removed
		}
	}
	return false
}
func (s *Server) notices(owner, peer string, sent map[string]string) ([]*pb.ChatControl, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var result []*pb.ChatControl
	if s.ctx.Err() != nil || deviceString(s.primary.DeviceID()) != owner {
		return nil, s.changed
	}
	// A 2.0 peer cannot receive receipts. Bound each 2.1 batch so
	// acknowledgements and invitations keep moving after long absences.
	if sent != nil {
		for binding, d := range s.catalog.Departures {
			if proof, ok := sent[binding]; ok && proof == "" {
				continue
			}
			if d.Owner == owner && d.Signer == d.Local && slices.Contains(d.Targets, peer) {
				result = append(result, d.packet(binding))
				if len(result) == 8 {
					break
				}
			}
		}
	}
	for _, c := range s.catalog.Entries[1:] {
		if c.Dissolved || c.Owner != owner {
			continue
		}
		app := s.active[c.ID].app
		if c.Incoming != nil {
			if c.Incoming.Peer == peer {
				raw, err := hex.DecodeString(c.Incoming.Binding)
				if err == nil && len(raw) == 32 {
					retry := signalFor(app.Node(), node.ID(raw), pb.ChatControl_ACCEPT)
					if s.prove(app.Node(), retry) {
						result = append(result, retry)
					}
				}
			}
			continue
		}
		binding, grouped, _ := app.PairContext()
		if !grouped || !current(app.Node(), deviceString(app.DeviceID())) {
			continue
		}
		restoring, blocked := s.restoreOffer(c, peer)
		if blocked != "" {
			continue
		}
		if restoring || slices.Contains(c.Invites, peer) {
			if canceled(c, app.Node().Devices(), peer) {
				continue
			}
			offer := signalFor(app.Node(), binding, pb.ChatControl_OFFER)
			offer.Name, offer.Icon = c.Name, c.Icon
			if s.prove(app.Node(), offer) {
				result = append(result, offer)
			}
			continue
		}
		for id, paired := range c.Peers {
			if paired == peer && current(app.Node(), id) {
				notice := signalFor(app.Node(), binding, pb.ChatControl_ADDRESS)
				notice.Links = s.sharedLinks(s.active[c.ID], c, binding)
				result = append(result, notice)
				break
			}
		}
	}
	return result, s.changed
}

func (s *Server) lookupBinding(binding node.ID) int {
	for i, c := range s.catalog.Entries {
		b, grouped, pending := s.active[c.ID].app.PairContext()
		if (grouped || pending) && b == binding || c.Incoming != nil && c.Incoming.Binding == deviceString(binding) {
			return i
		}
	}
	return -1
}

func (s *Server) handleInvitation(ctx context.Context, owner, peer, host string, p *pb.ChatControl) *pb.ChatControl {
	// Never wait behind shutdown, a user pairing prompt, or retirement on a
	// connection worker. Each outstanding offer retries independently.
	if !s.beginControl() {
		return nil
	}
	defer s.endControl()
	return s.handleAdmittedInvitation(ctx, owner, peer, host, p)
}

// The caller holds the control slot for the duration of this packet.
func (s *Server) handleAdmittedInvitation(ctx context.Context, owner, peer, host string, p *pb.ChatControl) *pb.ChatControl {
	if !s.joining.TryLock() {
		return nil
	}
	defer s.joining.Unlock()
	if !s.edit.TryLock() {
		return nil
	}
	defer s.edit.Unlock()
	if ctx.Err() != nil || s.ctx.Err() != nil || deviceString(s.primary.DeviceID()) != owner || !s.validTargets([]string{peer}) {
		return nil
	}
	binding := node.ID(p.Binding)
	sender := hex.EncodeToString(p.Sender)
	address := net.JoinHostPort(host, strconv.Itoa(int(p.Port)))
	i := s.lookupBinding(binding)
	if p.Step == pb.ChatControl_OFFER || p.Step == pb.ChatControl_ACCEPT || p.Step == pb.ChatControl_GRANT {
		if !s.proved(peer, p) {
			return nil
		}
	}
	if i == 0 {
		return nil
	}
	d, closed := s.catalog.Departures[deviceString(binding)]
	if p.Step == pb.ChatControl_DISSOLVE || p.Step == pb.ChatControl_LEAVE {
		if closed || i < 0 || s.acceptDeparture(ctx, i, owner, peer, p) {
			return &pb.ChatControl{Step: pb.ChatControl_DEPARTED, Binding: p.Binding, Sender: p.Sender, MemberProof: p.MemberProof}
		}
		return nil
	}
	if closed {
		// An ACCEPT may still be in flight. Release only the exact
		// uncommitted candidate on the original authenticated connection.
		if p.Step == pb.ChatControl_ACCEPT && d.Owner == owner && (slices.Contains(d.Targets, peer) || slices.Contains(d.Withdrawals, peer)) {
			old, _ := hex.DecodeString(d.Local)
			return &pb.ChatControl{Step: pb.ChatControl_WITHDRAWN, Binding: p.Binding, Sender: old, Port: 1, Candidate: p.Sender}
		}
		return nil
	}
	if p.Step == pb.ChatControl_OFFER {
		if !validName(p.Name) || (p.Icon != "" && !validIcon(p.Icon)) {
			return nil
		}
		if i < 0 {
			if !s.roomForOffer(peer) {
				return nil
			}
			c := location{Name: p.Name, Icon: p.Icon, Owner: owner, Incoming: &offerSource{Peer: peer, Binding: deviceString(binding), Sender: sender}}
			if _, err := s.create(ctx, c, true); err != nil {
				return nil
			}
			i = len(s.catalog.Entries) - 1
		}
	}
	if i < 1 {
		return nil
	}
	c := s.catalog.Entries[i]
	service := s.active[c.ID]
	n := service.app.Node()
	if c.Dissolved || sender == deviceString(n.ID()) || c.Owner != "" && c.Owner != owner {
		return nil
	}
	if c.Incoming != nil && (c.Incoming.Peer != peer || c.Incoming.Sender != sender) {
		return nil
	}
	if paired := c.Peers[sender]; paired != "" && paired != peer {
		return nil
	}
	switch p.Step {
	case pb.ChatControl_OFFER:
		if c.Incoming == nil {
			if c.Peers[sender] != peer || !current(n, sender) || !current(n, deviceString(n.ID())) {
				return nil
			}
			return signalFor(n, binding, pb.ChatControl_READY)
		}
		reply := signalFor(n, binding, pb.ChatControl_ACCEPT)
		if !s.prove(n, reply) {
			return nil
		}
		return reply
	case pb.ChatControl_WITHDRAWN:
		if c.Incoming != nil && n.ID() == node.ID(p.Candidate) {
			_, _ = s.drop(ctx, i)
		}
		return nil
	case pb.ChatControl_ACCEPT:
		if c.Incoming != nil {
			return nil
		}
		restoring, blocked := s.restoreOffer(c, peer)
		if blocked == oldOnline || blocked == newOffline {
			return nil
		}
		// Definitive revocation must release an uncommitted recipient slot.
		// An in-flight grant which is already current must not be retracted.
		if blocked != "" && current(n, sender) {
			return nil
		}
		if blocked != "" || canceled(c, n.Devices(), peer) || withdrawn(n, deviceString(n.ID())) || (!restoring && !slices.Contains(c.Invites, peer) && (c.Peers[sender] != peer || !current(n, sender))) {
			reply := signalFor(n, binding, pb.ChatControl_WITHDRAWN)
			reply.Candidate = p.Sender
			return reply
		}
		for _, d := range n.Devices() {
			if deviceString(d.ID) == sender && (c.Peers[sender] != peer || !d.Current || d.Removed) {
				return nil
			}
		}
		// Pin the exact secondary identity before signing. A retry after losing
		// the reply may not grant another key for the same invitation.
		for id, mapped := range c.Peers {
			if mapped == peer && id != sender {
				return nil
			}
		}
		if c.Peers[sender] == "" {
			c = associate(c, sender, peer)
			if _, err := s.update(ctx, i, c); err != nil {
				return nil
			}
		}
		var name string
		for _, d := range s.primary.Node().Devices() {
			if deviceString(d.ID) == peer {
				name = d.Name
			}
		}
		if restoring {
			if _, blocked := s.restoreOffer(c, peer); blocked != "" {
				return nil
			}
		}
		g, rows, err := n.Grant(ctx, binding, p.Spki, name)
		if err != nil {
			return nil
		}
		reply := signalFor(n, binding, pb.ChatControl_GRANT)
		reply.Group, reply.Root, reply.Records = g.ID[:], g.RootID[:], rows
		if !s.prove(n, reply) || proto.Size(reply) > 1<<20 {
			return nil
		}
		return reply
	case pb.ChatControl_GRANT:
		if c.Incoming == nil {
			if c.Peers[sender] != peer || !current(n, sender) || !current(n, deviceString(n.ID())) {
				return nil
			}
			return signalFor(n, binding, pb.ChatControl_READY)
		}
		g := home.Group{ID: [16]byte(p.Group), RootID: node.ID(p.Root)}
		if record.PairContext(g.ID, g.RootID) != binding {
			return nil
		}
		if _, grouped := n.Group(); !grouped {
			if n.AcceptGrant(ctx, node.ID(p.Sender), g, address, p.Records) != nil {
				return nil
			}
		}
		if !current(n, sender) || !current(n, deviceString(n.ID())) {
			return nil
		}
		c = associate(c, sender, peer)
		c.Incoming = nil
		c.Owner = owner
		if _, err := s.update(ctx, i, c); err != nil {
			return nil
		}
		service.remember(sender, address)
		return signalFor(n, binding, pb.ChatControl_READY)
	case pb.ChatControl_READY, pb.ChatControl_ADDRESS:
		if c.Incoming != nil || c.Peers[sender] != peer || !current(n, sender) || !current(n, deviceString(n.ID())) {
			return nil
		}
		updated := false
		ordinary := slices.Contains(c.Invites, peer)
		if pos := slices.Index(c.Invites, peer); pos >= 0 {
			c.Invites = slices.Delete(slices.Clone(c.Invites), pos, pos+1)
			updated = true
		}
		if len(p.Links) > 0 {
			s.mu.Lock()
			updated = s.learnLinks(service, &c, binding, p.Links) || updated
			s.mu.Unlock()
		}
		if updated {
			if _, err := s.update(ctx, i, c); err != nil {
				return nil
			}
		}
		if !ordinary {
			s.restoreReady(ctx, c, peer, sender)
		}
		service.remember(sender, address)
	}
	return nil
}

func associate(c location, sender, paired string) location {
	c.Peers = maps.Clone(c.Peers)
	if c.Peers == nil {
		c.Peers = map[string]string{}
	}
	c.Peers[sender] = paired
	return c
}

func (s *service) remember(id, addr string) {
	if s.addresses[id] == addr {
		return
	}
	if s.addresses == nil {
		s.addresses = map[string]string{}
	}
	s.addresses[id] = addr
	targets := s.app.Node().SavedAddresses()
	for _, addr := range s.addresses {
		if len(targets) < wire.MaxCandidates {
			targets = append(targets, addr)
		}
	}
	_ = s.app.Node().SetManual(targets)
}
