package chats

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/node"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

func pairForRestore(t *testing.T, host, peer *Server, history string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	a, b := "/chats/"+host.PrimaryID(), "/chats/"+peer.PrimaryID()
	add := stream(t, ctx, host, "POST", a+"/pair-device", api.Input{History: history})
	event(t, add, "waiting")
	join := stream(t, ctx, peer, "POST", b+"/join", api.Input{Address: host.Addr()})
	event(t, join, "waiting")
	respond := func(s *Server, path string, e api.Event, v string) {
		t.Helper()
		raw, _ := json.Marshal(api.Input{Prompt: e.Prompt, Answer: v})
		request(t, s, "POST", path+"/answer", string(raw), "")
	}
	respond(host, a, event(t, add, "digits"), event(t, join, "code").Code)
	respond(host, a, event(t, add, "matched"), "displayed")
	respond(peer, b, event(t, join, "confirm"), "y")
	event(t, add, "added")
	event(t, join, "joined")
	for _, d := range []*json.Decoder{add, join} {
		if err := d.Decode(new(api.Event)); !errors.Is(err, io.EOF) {
			t.Fatal("unexpected pairing response", err)
		}
	}
	connectForRestore(t, host, peer)
}

func connectForRestore(t *testing.T, host, peer *Server) {
	t.Helper()
	if err := peer.primary.Node().SetManual([]string{host.Addr()}); err != nil {
		t.Fatal(err)
	}
	waitRestore(t, "both primary sessions", func() bool {
		return deviceByID(host.primary.Node().Devices(), deviceString(peer.primary.DeviceID())).Online &&
			deviceByID(peer.primary.Node().Devices(), deviceString(host.primary.DeviceID())).Online
	})
}

func waitRestore(t *testing.T, what string, f func() bool) {
	t.Helper()
	bound := time.NewTimer(15 * time.Second)
	defer bound.Stop()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for !f() {
		select {
		case <-poll.C:
		case <-bound.C:
			t.Fatal("not reached:", what)
		}
	}
}

func restorePayload(owner, replacement, previous string, chats ...string) string {
	b, _ := json.Marshal(map[string]any{"device": owner, "replacement": replacement, "previous": previous, "chats": append([]string{}, chats...)})
	return string(b)
}

func TestRestoreSelectedMemberships(t *testing.T) {
	cfg := config(t)
	host, old, replacement := start(t, cfg), start(t, config(t)), start(t, config(t))
	request(t, host, "POST", "/init", "{}", "")
	pairForRestore(t, host, old, "all")
	owner, target, fresh := deviceString(host.primary.DeviceID()), deviceString(old.primary.DeviceID()), deviceString(replacement.primary.DeviceID())
	create := func(name string) Chat {
		t.Helper()
		return call[Chat](t, host, "POST", "/chats", `{"name":"`+name+`","devices":["`+target+`"]}`)
	}
	shared, untouched := create("Study"), create("Other")
	waitRestore(t, "original invitations", func() bool {
		chats := list(t, host)
		return len(chats) == 3 && slices.Contains(chats[1].Members, target) && slices.Contains(chats[2].Members, target)
	})
	var author string
	for _, c := range list(t, old) {
		if c.Name == "Study" {
			author = c.Device
			request(t, old, "POST", "/chats/"+c.ID+"/messages", `{"text":"Original author"}`, "")
		}
	}
	waitRestore(t, "original message", func() bool { return list(t, host)[1].LastMessage != nil })
	first := "/chats/" + host.PrimaryID()
	path := first + "/restore"
	request(t, host, "POST", first+"/messages", `{"text":"Only older devices"}`, "")
	pairForRestore(t, host, replacement, "new")
	payload := restorePayload(owner, fresh, target, shared.ID)
	request(t, host, "POST", path, payload, "expired")
	if err := host.requestRestore(owner, fresh); err != nil {
		t.Fatal(err)
	}
	plan := func() restoreRequest {
		t.Helper()
		res := call[restoreResponse](t, host, "GET", path, "")
		if len(res.Requests) != 1 {
			t.Fatalf("expected one request, got %+v", res)
		}
		return res.Requests[0]
	}
	request(t, host, "POST", path, payload, "device")
	if len(plan().Options) != 0 {
		t.Fatal("online original was replaceable")
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	waitRestore(t, "offline old primary and secondary", func() bool {
		r := plan()
		return r.State == "choose" && len(r.Options) == 1 && r.Options[0].Device == target && len(r.Options[0].Chats) == 2
	})
	request(t, host, "GET", "/chats/"+shared.ID+"/restore", "", "not_found")
	request(t, host, "POST", path, restorePayload(target, fresh, target), "expired")
	request(t, host, "POST", path, restorePayload(owner, fresh, owner), "device")
	request(t, host, "POST", path, restorePayload(owner, fresh, target, host.PrimaryID()), "expired")
	request(t, host, "POST", path, restorePayload(owner, fresh, target, shared.ID, shared.ID), "input")
	if plan().State != "choose" {
		t.Fatal("invalid submission changed the request")
	}
	// Restart the trusted installation. Only the recorded pairing may resume.
	if err := host.Close(); err != nil {
		t.Fatal(err)
	}
	host = start(t, cfg)
	if plan().Replacement != fresh {
		t.Fatal("lost choice after restart")
	}
	connectForRestore(t, host, replacement)
	if !deviceByID(host.primary.Node().Devices(), target).Current {
		t.Fatal("retired before explicit approval")
	}
	request(t, host, "POST", path, payload, "")
	waitRestore(t, "membership transfer", func() bool { return plan().State == "complete" })
	request(t, host, "POST", path, payload, "")
	request(t, host, "POST", path, restorePayload(owner, fresh, target, untouched.ID), "expired")
	if !deviceByID(host.primary.Node().Devices(), target).Removed || !deviceByID(host.primary.Node().Devices(), fresh).Current {
		t.Fatal("wrong primary membership")
	}
	ownerSlot := host.active[shared.ID].app.Node()
	if !deviceByID(ownerSlot.Devices(), author).Removed {
		t.Fatal("old secondary was not retired")
	}
	if a := list(t, host); !slices.Equal(a[1].Members, []string{fresh}) || !slices.Equal(a[2].Members, []string{target}) || len(a[2].PendingDevices) > 0 {
		t.Fatalf("wrong scoped replacement: %+v", a)
	}
	waitRestore(t, "selected group history", func() bool {
		c := list(t, replacement)
		return len(c) == 2 && c[1].Name == "Study" && c[1].LastMessage != nil
	})
	chats := list(t, replacement)
	if chats[0].LastMessage != nil || chats[1].LastMessage.Author != author || chats[1].LastMessage.Text != "Original author" {
		t.Fatalf("history choice or author changed: %+v", chats)
	}
	if err := host.Close(); err != nil {
		t.Fatal(err)
	}
	host = start(t, cfg)
	if p := plan(); p.State != "complete" || len(p.Chats) != 1 || p.Chats[0].State != "complete" {
		t.Fatal(p)
	}
	dismiss := `{"device":"` + owner + `","replacement":"` + fresh + `","dismiss":true}`
	request(t, host, "POST", path, dismiss, "")
	if len(call[restoreResponse](t, host, "GET", path, "").Requests) != 0 {
		t.Fatal("dismissed request survived")
	}
}

func TestRestoreChoiceRequiresExplicitScope(t *testing.T) {
	a, b, c := deviceString(node.ID{1}), deviceString(node.ID{2}), deviceString(node.ID{3})
	base := `{"device":"` + a + `","replacement":"` + b + `",`
	for _, bad := range []string{
		`"previous":"` + c + `"}`, `"chats":[]}`, `"previous":"` + c + `","chats":null}`,
		`"previous":"` + c + `","chats":[],"chats":[]}`, `"dismiss":true,"previous":"` + c + `"}`,
		`"stop":true}`, `"stop":false,"previous":"` + c + `"}`, `"stop":true,"previous":"` + c + `","chats":[]}`, `"stop":true,"previous":"` + c + `","dismiss":true}`,
		`"dismiss":true,"chats":[]}`, `"dismiss":true}{}`, `"dismiss":true,"extra":true}`,
	} {
		if _, ok := readChoice(strings.NewReader(base + bad)); ok {
			t.Fatal("accepted ambiguous choice", bad)
		}
	}
	if _, ok := readChoice(strings.NewReader(restorePayload(a, b, c))); !ok {
		t.Fatal("rejected explicit empty selection")
	}
}

// Keep the replacement from handling OFFERs while we interrupt the trusted
// side. No amount of local approval can stand in for the recipient's READY.
type blockedRestore struct {
	host, fresh                                   *Server
	owner, previous, replacement, path, oldMember string
	chat, candidate                               Chat
	accept                                        *pb.ChatControl
	release                                       func()
}

func blockRestore(t *testing.T) blockedRestore {
	t.Helper()
	cfg := config(t)
	host, old, fresh := start(t, cfg), start(t, config(t)), start(t, config(t))
	request(t, host, "POST", "/init", "{}", "")
	pairForRestore(t, host, old, "all")
	owner, previous, replacement := deviceString(host.primary.DeviceID()), deviceString(old.primary.DeviceID()), deviceString(fresh.primary.DeviceID())
	chat := call[Chat](t, host, "POST", "/chats", `{"name":"Shared","devices":["`+previous+`"]}`)
	waitRestore(t, "original joined", func() bool { return slices.Contains(list(t, host)[1].Members, previous) })
	oldMember := list(t, old)[1].Device
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	pairForRestore(t, host, fresh, "all")
	if err := host.requestRestore(owner, replacement); err != nil {
		t.Fatal(err)
	}
	path := "/chats/" + host.PrimaryID() + "/restore"
	decision := restorePayload(owner, replacement, previous, chat.ID)
	fresh.joining.Lock()
	release := sync.OnceFunc(fresh.joining.Unlock)
	t.Cleanup(release)
	request(t, host, "POST", path, decision, "")
	if err := host.Close(); err != nil {
		t.Fatal(err)
	}
	host = start(t, cfg)
	connectForRestore(t, host, fresh)
	waitRestore(t, "restored offer after restart", func() bool {
		offers, _ := host.notices(owner, replacement, nil)
		return len(offers) == 1 && offers[0].Step == pb.ChatControl_OFFER
	})
	if !deviceByID(host.primary.Node().Devices(), previous).Current {
		t.Fatal("removed primary without secondary receipt")
	}
	// Construct a real proof from the fresh installation for a delayed
	// ACCEPT. The prior identity is revoked before that response arrives.
	candidate := call[Chat](t, fresh, "POST", "/chats", `{"name":"Candidate","join":true}`)
	n := fresh.active[candidate.ID].app.Node()
	binding, _, _ := host.active[chat.ID].app.PairContext()
	accept := signalFor(n, binding, pb.ChatControl_ACCEPT)
	if !fresh.prove(n, accept) || !host.proved(replacement, accept) {
		t.Fatal("candidate proof invalid")
	}
	return blockedRestore{host, fresh, owner, previous, replacement, path, oldMember, chat, candidate, accept, release}
}

func (f blockedRestore) stop(t *testing.T) {
	t.Helper()
	request(t, f.host, "POST", f.path, stopPayload(f.owner, f.replacement, f.previous), "")
	if len(call[restoreResponse](t, f.host, "GET", f.path, "").Requests) != 0 {
		t.Fatal("stop did not clear pending plan")
	}
}

func stopPayload(owner, peer, previous string) string {
	data, _ := json.Marshal(map[string]any{"device": owner, "replacement": peer, "previous": previous, "stop": true})
	return string(data)
}

// Revocation wakes the restore worker, which may still own the control
// slot when the delayed ACCEPT arrives. Exercise both outcomes explicitly.
func (f blockedRestore) delayedAcceptance(t *testing.T) *pb.ChatControl {
	t.Helper()
	waitRestore(t, "restore control slot", f.host.beginControl)
	defer f.host.endControl()
	if p := f.host.handleInvitation(t.Context(), f.owner, f.replacement, "127.0.0.1", f.accept); p != nil {
		t.Fatal("processed an invitation while control was busy")
	}
	return f.host.handleAdmittedInvitation(t.Context(), f.owner, f.replacement, "127.0.0.1", f.accept)
}

func TestRestorePendingRevocation(t *testing.T) {
	f := blockRestore(t)
	host, owner, previous, replacement := f.host, f.owner, f.previous, f.replacement
	path, chat, oldMember, candidate := f.path, f.chat, f.oldMember, f.candidate
	n := f.fresh.active[candidate.ID].app.Node()
	request(t, host, "DELETE", "/chats/"+chat.ID+"/devices/"+oldMember, "", "")
	r := call[restoreResponse](t, host, "GET", path, "").Requests[0]
	if r.State != "attention" || r.Chats[0].Reason != "membership" {
		t.Fatalf("revoked group not reported: %+v", r)
	}
	if result := f.delayedAcceptance(t); result == nil || result.Step != pb.ChatControl_WITHDRAWN || node.ID(result.Candidate) != n.ID() {
		t.Fatal("did not withdraw the exact obsolete invitation")
	}
	if items, _ := host.notices(owner, replacement, nil); len(items) != 0 {
		t.Fatal("replayed a revoked offer")
	}
	if deviceByID(host.active[chat.ID].app.Node().Devices(), candidate.Device).Current ||
		!deviceByID(host.primary.Node().Devices(), previous).Current {
		t.Fatal("late response changed membership")
	}
	request(t, host, "POST", path, restorePayload(owner, replacement, previous), "expired")
	if len(list(t, host)[1].PendingDevices) != 0 {
		t.Fatal("invalidated restore shadowed manual invitations")
	}
	request(t, host, "POST", "/chats/"+chat.ID+"/invite", `{"devices":["`+replacement+`"]}`, "")
	if offers, _ := host.notices(owner, replacement, nil); len(offers) != 1 || offers[0].Step != pb.ChatControl_OFFER {
		t.Fatal("new invitation suppressed by old plan")
	}
	f.stop(t)
	f.release()
	waitRestore(t, "normal invitation after invalidation", func() bool { return slices.Contains(list(t, host)[1].Members, replacement) })
	next := start(t, config(t))
	pairForRestore(t, host, next, "all")
	if err := host.requestRestore(owner, deviceString(next.primary.DeviceID())); err != nil {
		t.Fatal(err)
	}
	options := call[restoreResponse](t, host, "GET", path, "").Requests[0].Options
	if !slices.ContainsFunc(options, func(o restoreOption) bool { return o.Device == previous }) {
		t.Fatal("stop did not release the previous identity")
	}
}

func TestRestoreCanKeepNewDevice(t *testing.T) {
	host, old, fresh := start(t, config(t)), start(t, config(t)), start(t, config(t))
	request(t, host, "POST", "/init", "{}", "")
	pairForRestore(t, host, old, "all")
	owner, previous, replacement := deviceString(host.primary.DeviceID()), deviceString(old.primary.DeviceID()), deviceString(fresh.primary.DeviceID())
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	pairForRestore(t, host, fresh, "all")
	if err := host.requestRestore(owner, replacement); err != nil {
		t.Fatal(err)
	}
	path := "/chats/" + host.PrimaryID() + "/restore"
	dismiss := `{"device":"` + owner + `","replacement":"` + replacement + `","dismiss":true}`
	request(t, host, "POST", path, dismiss, "")
	request(t, host, "POST", path, restorePayload(owner, replacement, previous), "expired")
	if !host.validTargets([]string{previous, replacement}) {
		t.Fatal("dismissal modified membership")
	}
}

func TestRestoreStopDoesNotGrantAnUncommittedPin(t *testing.T) {
	f := blockRestore(t)
	h := f.host
	// Simulate interruption between the durable candidate pin and Grant.
	h.edit.Lock()
	_, err := h.update(t.Context(), 1, associate(h.catalog.Entries[1], f.candidate.Device, f.replacement))
	h.edit.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	stale := `{"device":"` + f.owner + `","replacement":"` + f.replacement + `","dismiss":true}`
	request(t, h, "POST", f.path, stale, "busy")
	request(t, h, "POST", f.path, stopPayload(f.owner, f.replacement, f.owner), "expired")
	f.stop(t)
	if p := h.handleInvitation(t.Context(), f.owner, f.replacement, "127.0.0.1", f.accept); p == nil || p.Step != pb.ChatControl_WITHDRAWN || deviceString(node.ID(p.Candidate)) != f.candidate.Device {
		t.Fatal("obsolete acceptance authorized after stop")
	}
	if !h.validTargets([]string{f.previous, f.replacement}) {
		t.Fatal("stopped plan removed a primary")
	}
	snapshot, err := h.load(t.Context())
	if err != nil || len(snapshot.Restores) != 0 || snapshot.Entries[1].Peers[f.candidate.Device] != "" {
		t.Fatal("durable pin survived cancellation")
	}
	request(t, h, "POST", "/chats/"+f.chat.ID+"/invite", `{"devices":["`+f.replacement+`"]}`, "")
	f.release()
	waitRestore(t, "explicit invitation after pin cleanup", func() bool { return slices.Contains(list(t, h)[1].Members, f.replacement) })
}

func TestRestoreStopKeepsCommittedGrant(t *testing.T) {
	f := blockRestore(t)
	h := f.host
	deliver := func(p *pb.ChatControl) *pb.ChatControl {
		return h.handleInvitation(t.Context(), f.owner, f.replacement, "127.0.0.1", p)
	}
	if grant := deliver(f.accept); grant == nil || grant.Step != pb.ChatControl_GRANT {
		t.Fatal("grant did not commit")
	}
	f.stop(t)
	if replay := deliver(f.accept); replay == nil || replay.Step != pb.ChatControl_GRANT {
		t.Fatal("signed grant lost after stop")
	}
	ready := signalFor(f.fresh.active[f.candidate.ID].app.Node(), node.ID(f.accept.Binding), pb.ChatControl_READY)
	deliver(ready)
	h.advanceRestores()
	if !h.validTargets([]string{f.previous, f.replacement}) || !slices.Contains(list(t, h)[1].Members, f.replacement) || !slices.Contains(list(t, h)[1].Members, f.previous) {
		t.Fatal("late receipt resumed removals or concealed the granted member")
	}
}

func TestRestoreEarlyPrimaryRemovalDoesNotAuthorizeFurtherRemovals(t *testing.T) {
	f := blockRestore(t)
	h := f.host
	p := h.handleInvitation(t.Context(), f.owner, f.replacement, "127.0.0.1", f.accept)
	if p == nil || p.Step != pb.ChatControl_GRANT {
		t.Fatal("grant missing")
	}
	// Hold the exact boundary between receipt and the retirement worker.
	h.edit.Lock()
	h.restoreReady(t.Context(), h.catalog.Entries[1], f.replacement, f.candidate.Device)
	removed := removeMember(t.Context(), h.primary.Node(), f.previous)
	h.edit.Unlock()
	if !removed {
		t.Fatal("premature primary removal not simulated")
	}
	h.advanceRestores()
	r := call[restoreResponse](t, h, "GET", f.path, "").Requests[0]
	if r.State != "attention" || r.Reason != invalidMember {
		t.Fatal("missing terminal warning")
	}
	if !current(h.active[f.chat.ID].app.Node(), f.oldMember) {
		t.Fatal("retired secondary after primary authority changed")
	}
	f.stop(t)
	if !current(h.active[f.chat.ID].app.Node(), f.candidate.Device) {
		t.Fatal("revoked committed membership on stop")
	}
}

func TestRestoreUnconfirmedRequestDoesNotLockPrevious(t *testing.T) {
	h, b, c := start(t, config(t)), start(t, config(t)), start(t, config(t))
	request(t, h, "POST", "/init", "{}", "")
	pairForRestore(t, h, b, "all")
	owner, previous, replacement := deviceString(h.primary.DeviceID()), deviceString(b.primary.DeviceID()), deviceString(c.primary.DeviceID())
	if err := h.requestRestore(owner, previous); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	pairForRestore(t, h, c, "all")
	if err := h.requestRestore(owner, replacement); err != nil {
		t.Fatal(err)
	}
	path := "/chats/" + h.PrimaryID() + "/restore"
	choices := call[restoreResponse](t, h, "GET", path, "")
	if !slices.ContainsFunc(choices.Requests, func(r restoreRequest) bool {
		return r.Replacement == replacement && len(r.Options) == 1 && r.Options[0].Device == previous
	}) {
		t.Fatal("ignored request excluded an offline candidate")
	}
	request(t, h, "POST", path, restorePayload(owner, replacement, previous), "")
	waitRestore(t, "empty selection retires the primary and clears the ignored request", func() bool {
		rows := call[restoreResponse](t, h, "GET", path, "").Requests
		return len(rows) == 1 && rows[0].State == "complete" && rows[0].Replacement == replacement
	})
	request(t, h, "POST", path, stopPayload(owner, replacement, previous), "expired")
}

func TestRestoreDissolutionReleasesLateAcceptance(t *testing.T) {
	f := blockRestore(t)
	h := f.host
	request(t, h, "POST", "/chats/"+f.chat.ID+"/dissolve", confirm(f.chat), "")
	state := call[restoreResponse](t, h, "GET", f.path, "").Requests[0]
	if state.State != "attention" || state.Reason != unavailableChat {
		t.Fatal("dissolved group still eligible")
	}
	f.stop(t)
	reply := h.handleInvitation(t.Context(), f.owner, f.replacement, "127.0.0.1", f.accept)
	if reply == nil || reply.Step != pb.ChatControl_WITHDRAWN || deviceString(node.ID(reply.Candidate)) != f.candidate.Device {
		t.Fatal("in-flight acceptance after dissolution was not released")
	}
}

func TestRestoreStopBeforeDissolutionReleasesLateAcceptance(t *testing.T) {
	f := blockRestore(t)
	f.stop(t)
	h := f.host
	request(t, h, "POST", "/chats/"+f.chat.ID+"/dissolve", confirm(f.chat), "")
	reply := h.handleInvitation(t.Context(), f.owner, f.replacement, "127.0.0.1", f.accept)
	if reply == nil || reply.Step != pb.ChatControl_WITHDRAWN || deviceString(node.ID(reply.Candidate)) != f.candidate.Device {
		t.Fatal("late candidate survived stop followed by dissolution")
	}
}
