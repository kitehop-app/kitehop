package chats

import (
	"context"
	"encoding/hex"
	"maps"
	"slices"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/record"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

// A durable receipt is keyed by the shared binding, never the local slot
// name. It survives erasing this copy, without retaining any chat contents,
// labels, or signing keys. Targets are paired IDs, not network addresses.
type departure struct {
	Owner, Local, Signer string
	Proof                []byte
	Dissolve             bool
	Targets              []string
	Withdrawals          []string `json:",omitempty"` // replies only, never proactive departure notices
}

func (d departure) valid() bool {
	if !validDevice(d.Owner) || !validDevice(d.Local) || !validDevice(d.Signer) || len(d.Proof) < 8 || len(d.Proof) > 72 || !d.Dissolve && d.Local != d.Signer {
		return false
	}
	for _, target := range slices.Concat(d.Targets, d.Withdrawals) {
		if !validDevice(target) {
			return false
		}
	}
	return true
}

func isDeparture(path string) bool { return path == "/leave" || path == "/dissolve" }

// Legacy direct joins can connect a secondary slot to an unrelated
// installation's primary. They have no paired control channel. Do not
// report a local-only transition as a dissolution for those devices.
func (s *Server) canDissolve(c location, n *node.Node) bool {
	local, others, reachable := false, false, false
	self := n.ID()
	owner := deviceString(s.primary.DeviceID())
	for _, d := range n.Devices() {
		if !d.Current || d.Removed {
			continue
		}
		if d.ID == self {
			local = true
			continue
		}
		others = true
		if peer := c.Peers[deviceString(d.ID)]; c.Owner == owner && peer != "" && s.validTargets([]string{peer}) {
			reachable = true
		}
	}
	return local && (!others || reachable)
}

func (d departure) packet(binding string) *pb.ChatControl {
	b, _ := hex.DecodeString(binding)
	member, _ := hex.DecodeString(d.Signer)
	step := pb.ChatControl_LEAVE
	if d.Dissolve {
		step = pb.ChatControl_DISSOLVE
	}
	return &pb.ChatControl{Step: step, Binding: b, Sender: member, MemberProof: d.Proof}
}

// The edit and joining locks pin the slot and membership transition.
// Block new writers before checking the device supplied by the confirmation.
func (s *Server) depart(ctx context.Context, i int, device string, dissolve bool) (api.Result, string) {
	if i <= 0 {
		return api.Result{}, "forbidden"
	}
	c := s.catalog.Entries[i]
	svc := s.active[c.ID]
	n := svc.app.Node()
	if c.Incoming != nil {
		return api.Result{}, "busy"
	}
	phase := erasing
	if dissolve {
		phase = freezing
	}
	restore := s.beginRetire(svc, phase)
	if restore == nil {
		return api.Result{}, "busy"
	}
	defer restore()
	if deviceString(n.ID()) != device {
		return api.Result{}, "expired"
	}
	if !dissolve && s.finishCleanup(ctx) != nil {
		return api.Result{}, "storage"
	}
	if c.Dissolved {
		if dissolve {
			return api.Result{}, "read_only"
		}
		return s.erase(ctx, i, s.catalog)
	}
	binding, grouped, pending := svc.app.PairContext()
	if !grouped || pending {
		return api.Result{}, "busy"
	}
	if dissolve && !s.canDissolve(c, n) {
		return api.Result{}, "forbidden"
	}
	proof, err := n.SignDeparture(binding, dissolve)
	if err != nil {
		return api.Result{}, "storage"
	}
	d := departure{Signer: device, Proof: proof, Dissolve: dissolve}
	return s.commitDeparture(ctx, i, deviceString(binding), d)
}

func (s *Server) beginRetire(svc *service, phase access) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := svc.access
	if previous == erasing || previous == freezing || svc.writes != 0 {
		return nil
	}
	svc.access = phase
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if svc.access == phase {
			svc.access = previous
		}
	}
}

func (s *Server) commitDeparture(ctx context.Context, i int, binding string, d departure) (api.Result, string) {
	next := s.catalog
	c := next.Entries[i]
	svc := s.active[c.ID]
	n := svc.app.Node()
	d.Owner = deviceString(s.primary.DeviceID())
	d.Local = deviceString(n.ID())
	// Even a removed inviter must answer an in-flight ACCEPT with
	// WITHDRAWN. Only current signers can broadcast a dissolution.
	if c.Owner == d.Owner {
		d.Targets = slices.Clone(c.Invites)
		d.Withdrawals = slices.Clone(c.Withdrawals)
		// A candidate can reply after the local slot has been erased.
		// Remember the recipient so that this exact late ACCEPT is released.
		for peer, plan := range s.catalog.Restores {
			if slot, ok := plan.Chats[c.ID]; ok && slot.Ready == "" && slot.Binding == binding && s.ownsRestore(plan) && !slices.Contains(d.Withdrawals, peer) {
				d.Withdrawals = append(d.Withdrawals, peer)
			}
		}
	}
	if c.Owner == d.Owner && d.Signer == d.Local {
		for member, target := range c.Peers {
			if current(n, member) && !slices.Contains(d.Targets, target) {
				d.Targets = append(d.Targets, target)
			}
		}
	}
	next.Departures = maps.Clone(next.Departures)
	if next.Departures == nil {
		next.Departures = map[string]departure{}
	}
	next.Departures[binding] = d
	if !d.Dissolve {
		return s.erase(ctx, i, next)
	}
	c.Invites = nil
	c.Withdrawals = nil
	c.Dissolved = true
	next.Entries = slices.Clone(next.Entries)
	next.Entries[i] = c
	if err := s.save(ctx, next); err != nil {
		return api.Result{}, "storage"
	}
	// Persist first. Even after a crash this slot must never start networking
	// again. Only the secondary runtime is stopped, not the primary session.
	s.mu.Lock()
	svc.access = readOnly
	s.catalog = next
	s.mu.Unlock()
	if err := n.MakeLocalOnly(); err != nil {
		s.cancel()
		return api.Result{}, "storage"
	}
	s.mu.Lock()
	s.notify("chats", nil)
	s.mu.Unlock()
	return api.Result{}, ""
}

// The primary session authenticates the relay. The secondary membership
// and signature, not the relay's statement, authorize the precise action.
func (s *Server) acceptDeparture(ctx context.Context, i int, owner, peer string, p *pb.ChatControl) bool {
	if i <= 0 {
		return false
	}
	c := s.catalog.Entries[i]
	if c.Dissolved || c.Owner != owner || c.Incoming != nil {
		return false
	}
	svc := s.active[c.ID]
	n := svc.app.Node()
	binding, grouped, pending := svc.app.PairContext()
	signer := node.ID(p.Sender)
	if !grouped || pending || binding != node.ID(p.Binding) || signer == n.ID() {
		return false
	}
	dissolve := p.Step == pb.ChatControl_DISSOLVE
	if !dissolve && c.Peers[deviceString(signer)] != peer {
		return false
	}
	if !dissolve && withdrawn(n, deviceString(signer)) {
		return true
	}
	if !n.VerifyAssociation(signer, record.Departure(binding, signer, dissolve), p.MemberProof) {
		return false
	}
	if !dissolve {
		if _, err := n.RemoveDevice(ctx, signer); err == nil {
			s.mu.Lock()
			s.notify("chats", nil)
			s.mu.Unlock()
			return true
		}
		return false
	}
	restore := s.beginRetire(svc, freezing)
	if restore == nil {
		return false
	}
	defer restore()
	// A member that was offline during the signer's admission may know
	// only us. Attest the verified result under our own current membership.
	// A removed device must never endorse it or propagate it further.
	d := departure{Signer: deviceString(signer), Proof: p.MemberProof, Dissolve: true}
	if current(n, deviceString(n.ID())) {
		proof, err := n.SignDeparture(binding, true)
		if err != nil {
			return false
		}
		d.Signer, d.Proof = deviceString(n.ID()), proof
	}
	_, code := s.commitDeparture(ctx, i, deviceString(binding), d)
	return code == ""
}
