package chats

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

func TestInvitationProofAndQuota(t *testing.T) {
	s := start(t, config(t))
	request(t, s, "POST", "/add", `{"history":"new"}`, "input")
	request(t, s, "POST", "/pair-device", "{}", "input")
	request(t, s, "POST", "/pair-device", `{"history":"unknown"}`, "input")
	request(t, s, "POST", "/init", "{}", "")
	chat := call[Chat](t, s, "POST", "/chats", `{"name":"Scoped","icon":"heart","devices":[]}`)
	svc := s.active[chat.ID]
	binding, _, _ := svc.app.PairContext()
	peer := deviceString(s.primary.DeviceID())
	msg := signalFor(svc.app.Node(), binding, pb.ChatControl_OFFER)
	if !s.prove(svc.app.Node(), msg) || !s.proved(peer, msg) {
		t.Fatal("could not verify local proof")
	}
	changed := proto.CloneOf(msg)
	changed.Binding[0] ^= 1
	if s.proved(peer, changed) || s.proved(deviceString(node.ID{42}), msg) {
		t.Fatal("proof changed scope")
	}
	changed = proto.CloneOf(msg)
	changed.Spki = s.primary.Node().PublicKey()
	if s.proved(peer, changed) {
		t.Fatal("unverified key")
	}
	// Slots that already replied must retain their key through disconnects.
	s.edit.Lock()
	for i := 1; i <= 4; i++ {
		src := &offerSource{Peer: peer, Sender: chat.Device, Binding: deviceString(node.ID{byte(i)})}
		_, err := s.create(t.Context(), location{Name: "pending", Incoming: src, Owner: peer}, true)
		if err != nil {
			s.edit.Unlock()
			t.Fatal(err)
		}
	}
	if s.roomForOffer(peer) {
		s.edit.Unlock()
		t.Fatal("sender exceeded pending slot budget")
	}
	s.edit.Unlock()
	entries := list(t, s)
	request(t, s, "DELETE", "/chats/"+entries[len(entries)-1].ID, "", "busy")
	s.reconcile()
	after := list(t, s)
	if len(after) != len(entries) || after[1].ID != chat.ID {
		t.Fatalf("wrong set of preserved chats: %d", len(after))
	}
}

func TestInvitationScheduling(t *testing.T) {
	var notices []*pb.ChatControl
	for i := 1; i <= 24; i++ {
		step := pb.ChatControl_ADDRESS
		if i > 12 {
			step = pb.ChatControl_OFFER
		}
		notices = append(notices, &pb.ChatControl{Step: step, Port: uint32(i)})
	}
	seen := map[uint32]bool{}
	for turn := range 12 {
		batch := ordered(append([]*pb.ChatControl(nil), notices...), turn)
		if batch[0].Step != pb.ChatControl_OFFER {
			t.Fatal("address refresh ran ahead of invitations")
		}
		seen[batch[0].Port] = true
	}
	if len(seen) != 12 {
		t.Fatal("starved an invitation after a full rotation")
	}
}

func TestCanceledWithReplacement(t *testing.T) {
	old, active := link.Device{ID: link.ID{1}, Removed: true}, link.Device{ID: link.ID{2}, Current: true}
	c := location{Peers: map[string]string{deviceString(old.ID): "paired", deviceString(active.ID): "paired"}}
	if !canceled(c, []link.Device{old}, "paired") || canceled(c, []link.Device{old, active}, "paired") || canceled(c, []link.Device{active, old}, "paired") {
		t.Fatal("wrong invitation state after membership change")
	}
}

func TestPendingInvitesUseBothMemberships(t *testing.T) {
	owner, local, peer, active := link.ID{1}, link.ID{2}, link.ID{3}, link.ID{4}
	c := location{Owner: deviceString(owner), Invites: []string{deviceString(peer), "offline"},
		Peers: map[string]string{deviceString(active): deviceString(peer)}}
	original := slices.Clone(c.Invites)
	for _, tc := range []struct {
		name             string
		primary, members []link.Device
		want             []string
	}{
		{"not loaded", nil, nil, original},
		{"owner removed", []link.Device{{ID: owner, Removed: true}}, nil, nil},
		{"local removed", nil, []link.Device{{ID: local, Removed: true}}, nil},
		{"peer removed before mapping", []link.Device{{ID: peer, Removed: true}}, nil, original[1:]},
		{"peer removed after grant", []link.Device{{ID: peer, Removed: true}}, []link.Device{{ID: active, Current: true}}, original[1:]},
		{"member removed", nil, []link.Device{{ID: active, Removed: true}}, original[1:]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := pendingInvites(c, c.Owner, deviceString(local), tc.primary, tc.members)
			if !slices.Equal(got, tc.want) || !slices.Equal(c.Invites, original) {
				t.Fatal("inconsistent invitations or modified persisted input")
			}
		})
	}
	if len(pendingInvites(c, "other", deviceString(local), nil, nil)) != 0 {
		t.Fatal("invitation survived a change of owner")
	}
}

func TestRecoverInvitationAfterLostGrant(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	ac, bc := config(t), config(t)
	a, b := start(t, ac), start(t, bc)
	request(t, a, "POST", "/init", "{}", "")
	add := stream(t, ctx, a, "POST", "/pair-device", api.Input{History: "all"})
	event(t, add, "waiting")
	join := stream(t, ctx, b, "POST", "/join", api.Input{Address: a.Addr()})
	event(t, join, "waiting")
	answer := func(s *Server, e api.Event, v string) {
		data, _ := json.Marshal(api.Input{Prompt: e.Prompt, Answer: v})
		request(t, s, "POST", "/answer", string(data), "")
	}
	answer(a, event(t, add, "digits"), event(t, join, "code").Code)
	answer(a, event(t, add, "matched"), "displayed")
	answer(b, event(t, join, "confirm"), "y")
	event(t, add, "added")
	event(t, join, "joined")
	if a.Close() != nil || b.Close() != nil {
		t.Fatal("close")
	}
	// Reopen without discovery and deliver each authenticated step explicitly.
	a, b = start(t, ac), start(t, bc)
	ai, bi := deviceString(a.primary.DeviceID()), deviceString(b.primary.DeviceID())
	validate := func(msg *pb.ChatControl) error {
		return wire.Validate(wire.SyncChats, &pb.Packet{Body: &pb.Packet_Chat{Chat: msg}})
	}
	send := func(s *Server, from, to string, msg *pb.ChatControl) *pb.ChatControl {
		t.Helper()
		if msg == nil {
			t.Fatal("missing control message")
		}
		if err := validate(msg); err != nil {
			t.Fatal("invalid invitation control", msg.Step, err)
		}
		return s.handleInvitation(ctx, to, from, "127.0.0.1", msg)
	}
	chat := call[Chat](t, a, "POST", "/chats", `{"name":"Share","devices":["`+bi+`"]}`)
	offers, _ := a.notices(ai, bi, nil)
	if len(offers) != 1 {
		t.Fatal("missing invitation")
	}
	accept := send(b, ai, bi, offers[0])
	grant := send(a, bi, ai, accept)
	if grant == nil || grant.Step != pb.ChatControl_GRANT {
		t.Fatal("missing grant")
	}
	slot := list(t, b)[1]
	request(t, b, "DELETE", "/chats/"+slot.ID, "", "busy")
	b.reconcile()
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	b = start(t, bc)
	b.reconcile()
	retry, _ := b.notices(bi, ai, nil)
	if len(retry) != 1 || node.ID(retry[0].Sender) != node.ID(accept.Sender) {
		t.Fatal("candidate changed while grant was in flight")
	}
	ack := send(b, ai, bi, send(a, bi, ai, retry[0]))
	if ack == nil || ack.Step != pb.ChatControl_READY {
		t.Fatal("lost grant was not recoverable")
	}
	send(a, bi, ai, ack)
	final := list(t, a)[1]
	got := list(t, b)[1]
	if final.ID != chat.ID || len(final.Members) != 1 || len(final.PendingDevices) != 0 || got.ID != slot.ID || got.Device != slot.Device || !got.Grouped || got.Incoming {
		t.Fatal("lost grant created an orphan or duplicate")
	}
	// A normal association or a signed leave cannot be repurposed to
	// dissolve a chat. Only the secondary chat's current member can do so.
	secondary := a.active[chat.ID].app.Node()
	binding := node.ID(grant.Binding)
	proof, err := secondary.SignDeparture(binding, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, wrong := range [][]byte{proof, grant.MemberProof} {
		msg := &pb.ChatControl{Step: pb.ChatControl_DISSOLVE, Binding: grant.Binding, Sender: grant.Sender, MemberProof: wrong}
		if reply := b.handleInvitation(ctx, bi, ai, "127.0.0.1", msg); reply != nil || list(t, b)[1].Dissolved {
			t.Fatal("unrelated proof dissolved chat")
		}
	}
	// A committed grant cannot be revoked by a stale withdrawal packet.
	withdrawn := proto.CloneOf(offers[0])
	withdrawn.Step = pb.ChatControl_WITHDRAWN
	withdrawn.Candidate = accept.Sender
	withdrawn.Spki = nil
	withdrawn.MemberProof = nil
	send(b, ai, bi, withdrawn)
	if len(list(t, b)) != 2 {
		t.Fatal("withdrew a committed chat")
	}
	// Removing a granted key before delivery must end both sides of the
	// exchange. The first chat must keep running undisturbed.
	second := call[Chat](t, a, "POST", "/chats", `{"name":"Second","devices":["`+bi+`"]}`)
	find := func(s *Server, from, to string, step pb.ChatControl_Step) *pb.ChatControl {
		t.Helper()
		items, _ := s.notices(from, to, nil)
		for _, m := range items {
			if m.Step == step {
				return m
			}
		}
		t.Fatal("missing invitation step", step)
		return nil
	}
	pending := send(b, ai, bi, find(a, ai, bi, pb.ChatControl_OFFER))
	if g := send(a, bi, ai, pending); g == nil || g.Step != pb.ChatControl_GRANT {
		t.Fatal("second grant")
	}
	path := "/chats/" + second.ID
	member := deviceString(node.ID(pending.Sender))
	request(t, a, "DELETE", path+"/devices/"+member, "", "")
	if len(list(t, a)[2].PendingDevices) != 0 {
		t.Fatal("revoked invitation still visible before cleanup")
	}
	request(t, a, "POST", path+"/invite", `{"devices":["`+bi+`"]}`, "device")
	stored := func() []string {
		t.Helper()
		catalog, err := a.load(ctx)
		if err != nil || len(catalog.Entries) != 3 || catalog.Entries[2].ID != second.ID {
			t.Fatal("missing persisted chat", err)
		}
		return catalog.Entries[2].Invites
	}
	if !slices.Contains(stored(), bi) {
		t.Fatal("expected pending invitation until cleanup")
	}
	a.reconcile()
	if len(stored()) != 0 || len(list(t, a)[2].PendingDevices) > 0 {
		t.Fatal("revocation left a pending invitation")
	}
	release := send(a, bi, ai, find(b, bi, ai, pb.ChatControl_ACCEPT))
	if release == nil || release.Step != pb.ChatControl_WITHDRAWN {
		t.Fatal("no withdrawal")
	}
	invalid := proto.CloneOf(release)
	invalid.Candidate = nil
	if validate(invalid) == nil {
		t.Fatal("accepted withdrawal without a candidate")
	}
	invalid = proto.CloneOf(release)
	invalid.Candidate[0] ^= 1
	send(b, ai, bi, invalid)
	invalid = proto.CloneOf(release)
	invalid.Sender[0] ^= 1
	send(b, ai, bi, invalid)
	if entries := list(t, b); len(entries) != 3 || !entries[2].Incoming {
		t.Fatal("mismatched withdrawal discarded the pending chat")
	}
	send(b, ai, bi, release)
	if entries := list(t, b); len(entries) != 2 || entries[1].ID != slot.ID {
		t.Fatal("incorrect candidate cleanup")
	}
	third := call[Chat](t, a, "POST", "/chats", `{"name":"Closing","devices":["`+bi+`"]}`)
	candidate := send(b, ai, bi, find(a, ai, bi, pb.ChatControl_OFFER))
	request(t, a, "POST", "/chats/"+third.ID+"/dissolve", confirm(third), "")
	for _, enabled := range []bool{false, true} {
		var sent map[string]string
		if enabled {
			sent = map[string]string{}
		}
		items, _ := a.notices(ai, bi, sent)
		receipt := slices.IndexFunc(items, func(p *pb.ChatControl) bool { return p.Step == pb.ChatControl_DISSOLVE })
		if (receipt >= 0) != enabled {
			t.Fatal("wrong negotiated notice capability")
		}
		if enabled {
			if reply := b.handleInvitation(ctx, bi, ai, "127.0.0.1", items[receipt]); reply != nil {
				t.Fatal("candidate accepted a dissolution without a grant")
			}
			sent[deviceString(node.ID(candidate.Binding))] = ""
			batch, _ := a.notices(ai, bi, sent)
			for _, p := range batch {
				if p.Step == pb.ChatControl_DISSOLVE {
					t.Fatal("replayed a confirmed receipt")
				}
			}
		}
	}
	release = send(a, bi, ai, candidate)
	if release == nil || release.Step != pb.ChatControl_WITHDRAWN {
		t.Fatal("in-flight acceptance not released")
	}
	send(b, ai, bi, release)
	if len(list(t, b)) != 2 {
		t.Fatal("candidate slot survived dissolution")
	}
	// A genuine signature issued before removal no longer authorizes
	// dissolution once the recipient has observed the revocation.
	signed, err := b.active[slot.ID].app.Node().SignDeparture(binding, true)
	if err != nil {
		t.Fatal(err)
	}
	request(t, a, "DELETE", "/chats/"+chat.ID+"/devices/"+slot.Device, "", "")
	stale := &pb.ChatControl{Step: pb.ChatControl_DISSOLVE, Binding: grant.Binding, Sender: accept.Sender, MemberProof: signed}
	if ack := a.handleInvitation(ctx, ai, bi, "127.0.0.1", stale); ack != nil || list(t, a)[1].Dissolved {
		t.Fatal("removed device dissolved chat")
	}
	request(t, a, "POST", path+"/invite", `{"devices":["`+bi+`"]}`, "device")
}
