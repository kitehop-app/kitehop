package chats

import (
	"context"
	"encoding/hex"
	"maps"
	"slices"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/node"
)

// The replacement is the authenticated primary key from this installation's
// completed pairing, never a name or a difference between two device lists.
// Secondary grants use their own keys. Pin both scopes before sending offers.
type restoration struct {
	Owner, Binding, Previous string
	Chats                    map[string]restoreSlot
	Complete                 bool
}

type restoreSlot struct {
	Name, Binding, Local, Member string
	Ready                        string // authenticated secondary key, after the recipient joins
}

func (p restoration) valid(peer string) bool {
	if !validDevice(peer) || !validDevice(p.Owner) || peer == p.Owner || !validDevice(p.Binding) {
		return false
	}
	if p.Previous == "" {
		return len(p.Chats) == 0 && !p.Complete
	}
	if !validDevice(p.Previous) || p.Previous == peer || p.Previous == p.Owner {
		return false
	}
	for id, slot := range p.Chats {
		if !validID(id) || !validName(slot.Name) || !validDevice(slot.Binding) ||
			!validDevice(slot.Member) || !validDevice(slot.Local) || slot.Local == slot.Member ||
			slot.Ready != "" && (!validDevice(slot.Ready) || slot.Ready == slot.Member || slot.Ready == slot.Local) ||
			p.Complete && slot.Ready == "" {
			return false
		}
	}
	return true
}

// Pairing callbacks can run while shutdown is waiting for network handlers.
// Do not queue on the edit lock after Close has begun.
func (s *Server) requestRestore(owner, peer string) error {
	for !s.edit.TryLock() {
		select {
		case <-s.ctx.Done():
			return s.ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	defer s.edit.Unlock()
	binding, grouped, _ := s.primary.PairContext()
	if s.ctx.Err() != nil || !grouped || deviceString(s.primary.DeviceID()) != owner ||
		!s.validTargets([]string{peer}) {
		return home.ErrState
	}
	if _, exists := s.catalog.Restores[peer]; exists {
		return home.ErrState
	}
	return s.saveRestore(s.ctx, peer, restoration{Owner: owner, Binding: deviceString(binding)})
}

// Catalog snapshots are immutable to readers. A confirmed plan is also the
// entire durable offer queue; never copy these grants into normal invitations.
func (s *Server) saveRestore(ctx context.Context, peer string, p restoration) error {
	next := s.catalog
	next.Restores = maps.Clone(next.Restores)
	if p.Owner == "" {
		// Cancel the uncommitted pins and the plan in one catalog write.
		// A signed addition, including one still waiting for READY, survives.
		prior := next.Restores[peer]
		next.Entries = slices.Clone(next.Entries)
		for id, slot := range prior.Chats {
			if slot.Ready == "" {
				if i := s.restoreIndex(id); i > 0 {
					next.Entries[i] = s.releaseRestorePin(next.Entries[i], peer, true)
				}
			}
		}
		delete(next.Restores, peer)
	} else {
		if next.Restores == nil {
			next.Restores = make(map[string]restoration)
		}
		next.Restores[peer] = p
		if p.Complete {
			if stale, ok := next.Restores[p.Previous]; ok && stale.Previous == "" && stale.Owner == p.Owner && stale.Binding == p.Binding {
				delete(next.Restores, p.Previous)
			}
		}
	}
	if err := s.save(ctx, next); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.catalog = next
	s.notify("chats", nil)
	return nil
}

func deviceByID(devices []link.Device, id string) link.Device {
	for _, d := range devices {
		if deviceString(d.ID) == id {
			return d
		}
	}
	return link.Device{}
}

func liveDevice(d link.Device) bool { return d.Current && !d.Removed }

// A peer association is pinned before Grant writes the device record. On
// cancellation discard only a pin with no corresponding admission record.
// Never remove mappings for current or retired authors, even if READY was lost.
func (s *Server) releaseRestorePin(c location, peer string, stopped bool) location {
	p := s.catalog.Restores[peer]
	slot, ok := p.Chats[c.ID]
	if !ok || slot.Ready != "" || c.Owner != p.Owner || !s.ownsRestore(p) {
		return c
	}
	app := s.active[c.ID].app
	binding, grouped, _ := app.PairContext()
	if !grouped || deviceString(binding) != slot.Binding || deviceString(app.DeviceID()) != slot.Local {
		return c
	}
	// A stopped offer can still have an ACCEPT in transit when this
	// slot later closes. Retain a reply target, never a new invitation.
	if stopped && !c.Dissolved && !slices.Contains(c.Withdrawals, peer) {
		c.Withdrawals = append(slices.Clone(c.Withdrawals), peer)
	}
	members := app.Node().Devices()
	if len(members) == 0 {
		return c
	}
	for key, id := range c.Peers {
		if id == peer && deviceByID(members, key).ID == (node.ID{}) {
			c.Peers = maps.Clone(c.Peers)
			delete(c.Peers, key)
		}
	}
	return c
}

func (s *Server) ownsRestore(p restoration) bool {
	binding, grouped, _ := s.primary.PairContext()
	return grouped && deviceString(binding) == p.Binding && p.Owner == deviceString(s.primary.DeviceID())
}

const (
	invalidMember   = "membership"
	oldOnline       = "previous_online"
	newOffline      = "replacement_offline"
	unavailableChat = "chat_unavailable"
)

// Every transition needs a fresh primary membership snapshot. An addition
// alone does not establish that the new installation received the result.
func primaryCheck(p restoration, peer string, devices []link.Device) string {
	local, replacement := deviceByID(devices, p.Owner), deviceByID(devices, peer)
	if !liveDevice(local) || !liveDevice(replacement) {
		return invalidMember
	}
	if p.Previous != "" {
		old := deviceByID(devices, p.Previous)
		if !liveDevice(old) {
			return invalidMember
		}
		if old.Online {
			return oldOnline
		}
	}
	if !replacement.Online {
		return newOffline
	}
	return ""
}

// An active group is eligible only through a single verified association.
// In particular, stale invitations and independently paired slots do not count.
func (s *Server) eligibleRestore(c location, owner, previous, peer string) (restoreSlot, bool) {
	if c.Dissolved || c.Incoming != nil || c.Owner != owner ||
		slices.Contains(c.Invites, previous) || slices.Contains(c.Invites, peer) {
		return restoreSlot{}, false
	}
	app := s.active[c.ID].app
	binding, grouped, pending := app.PairContext()
	local := deviceString(app.DeviceID())
	members := app.Node().Devices()
	if !grouped || pending || !liveDevice(deviceByID(members, local)) {
		return restoreSlot{}, false
	}
	slot := restoreSlot{Name: c.Name, Binding: deviceString(binding), Local: local}
	for id, mapped := range c.Peers {
		if mapped == peer {
			return restoreSlot{}, false
		}
		if mapped != previous {
			continue
		}
		d := deviceByID(members, id)
		if !d.Current || d.Removed {
			continue
		}
		if id == local || slot.Member != "" || d.Online {
			return restoreSlot{}, false
		}
		slot.Member = id
	}
	return slot, slot.Member != ""
}

func slotState(c location, app *api.Server, p restoration, peer string, slot restoreSlot) (string, string) {
	n := app.Node()
	binding, grouped, _ := app.PairContext()
	if !grouped || c.Dissolved || c.Incoming != nil || c.Owner != p.Owner ||
		deviceString(n.ID()) != slot.Local || c.Peers[slot.Member] != p.Previous ||
		deviceString(binding) != slot.Binding {
		return "attention", unavailableChat
	}
	members := n.Devices()
	old := deviceByID(members, slot.Member)
	if !liveDevice(deviceByID(members, slot.Local)) || canceled(c, members, peer) {
		return "attention", invalidMember
	}
	if slot.Ready != "" {
		if c.Peers[slot.Ready] != peer || !liveDevice(deviceByID(members, slot.Ready)) {
			return "attention", invalidMember
		}
		if old.Removed {
			return "complete", ""
		}
	}
	if !liveDevice(old) {
		return "attention", invalidMember
	}
	if old.Online {
		return "attention", oldOnline
	}
	return "waiting", ""
}

// Check when sending an offer and again before granting. A delayed response
// cannot resurrect an invitation after either membership has been revoked.
func (s *Server) restoreOffer(c location, peer string) (pending bool, reason string) {
	p := s.catalog.Restores[peer]
	slot, found := p.Chats[c.ID]
	if !found || slot.Ready != "" || slices.Contains(c.Invites, peer) {
		return false, ""
	}
	if !s.ownsRestore(p) {
		return true, invalidMember
	}
	why := primaryCheck(p, peer, s.primary.Node().Devices())
	if why == invalidMember {
		return true, why
	}
	if _, slotReason := slotState(c, s.active[c.ID].app, p, peer, slot); slotReason != "" {
		return true, slotReason
	}
	return true, why
}

func (s *Server) restoreReady(ctx context.Context, c location, peer, sender string) {
	p := s.catalog.Restores[peer]
	slot, found := p.Chats[c.ID]
	if !found || slot.Ready != "" || !s.ownsRestore(p) {
		return
	}
	// Ordinary invitations issued after an invalidated request carry no
	// authority to continue the old membership transfer.
	if pending, why := s.restoreOffer(c, peer); !pending || why == invalidMember || why == unavailableChat {
		return
	}
	slot.Ready = sender
	p.Chats = maps.Clone(p.Chats)
	p.Chats[c.ID] = slot
	// On a failed write the offer remains pending. A repeated READY or
	// ADDRESS from this exact member can finish it later.
	_ = s.saveRestore(ctx, peer, p)
}

func (s *Server) resumeRestores() {
	// A fresh catalog or membership event drives retries. An offline or
	// revoked identity cannot make progress by running a timer.
	for {
		s.mu.Lock()
		changed := s.changed
		pending := false
		for _, p := range s.catalog.Restores {
			if p.Previous != "" && !p.Complete && s.ownsRestore(p) {
				pending = true
				break
			}
		}
		s.mu.Unlock()
		var retry <-chan time.Time
		if pending && s.advanceRestores() {
			retry = time.After(2 * time.Second)
		}
		select {
		case <-s.ctx.Done():
			return
		case <-changed:
		case <-s.restoreWake:
		case <-retry:
		}
	}
}

// Only lock contention and transient write failures require a timed retry.
func (s *Server) advanceRestores() bool {
	if !s.beginControl() {
		return true
	}
	defer s.endControl()
	if !s.joining.TryLock() {
		return true
	}
	defer s.joining.Unlock()
	if !s.edit.TryLock() {
		return true
	}
	defer s.edit.Unlock()
	if s.ctx.Err() != nil {
		return false
	}
	failed := make(map[string]bool)
	for peer, p := range s.catalog.Restores {
		if p.Previous == "" || p.Complete || !s.ownsRestore(p) {
			continue
		}
		primary := s.primary.Node().Devices()
		old := deviceByID(primary, p.Previous)
		if old.Removed {
			if !liveDevice(deviceByID(primary, p.Owner)) || !liveDevice(deviceByID(primary, peer)) {
				continue
			}
		} else if primaryCheck(p, peer, primary) != "" {
			continue
		}
		// Wait for every selected grant to be acknowledged before the first
		// retirement. Each removal is itself durable, so a restart skips
		// already-retired keys and still checks every remaining association.
		done := true
		ids := slices.Sorted(maps.Keys(p.Chats))
		for _, id := range ids {
			slot := p.Chats[id]
			i := s.restoreIndex(id)
			if i < 1 || slot.Ready == "" {
				done = false
				break
			}
			// If the primary removal already committed, only a failed final
			// catalog write can be resumed. Never retire another group key.
			if state, why := slotState(s.catalog.Entries[i], s.active[id].app, p, peer, slot); why != "" || old.Removed && state != "complete" {
				done = false
				break
			}
		}
		if !done {
			continue
		}
		for _, id := range ids {
			slot := p.Chats[id]
			c := s.catalog.Entries[s.restoreIndex(id)]
			app := s.active[id].app
			state, why := slotState(c, app, p, peer, slot)
			if state == "complete" {
				continue
			}
			if why != "" || primaryCheck(p, peer, s.primary.Node().Devices()) != "" {
				done = false
				break
			}
			if !removeMember(s.ctx, app.Node(), slot.Member) {
				failed[peer] = true
				done = false
				break
			}
		}
		if !done {
			continue
		}
		if !old.Removed {
			if primaryCheck(p, peer, s.primary.Node().Devices()) != "" {
				continue
			}
			if !removeMember(s.ctx, s.primary.Node(), p.Previous) {
				failed[peer] = true
				continue
			}
		}
		p.Complete = true
		if s.saveRestore(s.ctx, peer, p) != nil {
			failed[peer] = true
		}
	}
	s.mu.Lock()
	s.restoreFailed = failed
	s.mu.Unlock()
	return len(failed) != 0
}

func removeMember(ctx context.Context, n *node.Node, id string) bool {
	key, err := hex.DecodeString(id)
	if err != nil || len(key) != 32 {
		return false
	}
	_, err = n.RemoveDevice(ctx, node.ID(key))
	return err == nil
}

func (s *Server) restoreIndex(id string) int {
	return slices.IndexFunc(s.catalog.Entries, func(c location) bool { return c.ID == id })
}
