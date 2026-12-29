package core

import (
	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/chats"
	"testing"
)

func endChat(t *testing.T, d *Device, g chats.Chat, action string) {
	t.Helper()
	r := req[api.Result](t, d, "POST", "/chats/"+g.ID+"/"+action, map[string]string{"device": g.Device})
	if r.Cleanup || r.Error != "" {
		t.Fatalf("failed %s: %+v", action, r)
	}
}

func TestMobileDepartureAndOfflineDissolution(t *testing.T) {
	ad, ak := t.TempDir(), &vault{}
	bd, bk := t.TempDir(), &vault{}
	cd, ck := t.TempDir(), &vault{}
	a, b, c := phone(t, ad, ak), phone(t, bd, bk), phone(t, cd, ck)
	addPhone(t, a, b, "all")
	addPhone(t, a, c, "all")
	check(t, c.SetPeers(a.n.Addr()+"\n"+b.n.Addr()))
	wait(t, c, func(v view) bool { return v.Online >= 2 })
	create := func(name string, targets ...string) chats.Chat {
		return req[chats.Chat](t, a, "POST", "/chats", map[string]any{"name": name, "devices": targets})
	}
	member := func(d *Device, name string, count int) chats.Chat {
		t.Helper()
		var row chats.Chat
		eventually(t, "members of "+name, func() bool {
			for _, r := range directory(t, d) {
				if r.Name == name && len(r.Members) == count && len(r.PendingDevices) == 0 && r.CanDissolve {
					row = r
					return true
				}
			}
			return false
		})
		return row
	}
	create("First", id(b.n.ID()), id(c.n.ID()))
	for _, d := range []*Device{a, b, c} {
		member(d, "First", 2)
	}
	endChat(t, b, member(b, "First", 2), "leave")
	member(a, "First", 1)
	member(c, "First", 1)
	if len(directory(t, b)) != 1 {
		t.Fatal("left chat returned")
	}
	first := member(a, "First", 1)
	req[api.Result](t, a, "POST", "/chats/"+first.ID+"/messages", api.Input{Text: "after leave"})
	eventually(t, "other members continue", func() bool { m := directory(t, c)[1].LastMessage; return m != nil && m.Text == "after leave" })
	g := create("Second", id(b.n.ID()), id(c.n.ID()))
	req[api.Result](t, a, "POST", "/chats/"+g.ID+"/messages", api.Input{Text: "saved locally"})
	for _, d := range []*Device{a, b, c} {
		member(d, "Second", 2)
		eventually(t, "local history", func() bool {
			for _, r := range directory(t, d) {
				if r.Name == "Second" && r.LastMessage != nil && r.LastMessage.Text == "saved locally" {
					return true
				}
			}
			return false
		})
	}
	check(t, c.Close())
	// A non-founder dissolves. It erases its own copy, then goes offline.
	// The creator must be able to pass the signed decision on after restart.
	endChat(t, b, member(b, "Second", 2), "dissolve")
	archived := func(d *Device) chats.Chat {
		t.Helper()
		var result chats.Chat
		eventually(t, "read-only copy", func() bool {
			for _, r := range directory(t, d) {
				if r.Name == "Second" && r.Dissolved {
					result = r
					return true
				}
			}
			return false
		})
		page := req[api.Page](t, d, "GET", "/chats/"+result.ID+"/history", nil)
		if len(page.Messages) != 1 || page.Messages[0].Text != "saved locally" {
			t.Fatal("missing local history")
		}
		return result
	}
	endChat(t, b, archived(b), "leave")
	archived(a)
	req[chats.Chat](t, a, "POST", "/chats/"+first.ID+"/name", map[string]string{"name": "Renamed"})
	check(t, b.Close())
	check(t, a.Close())
	a = phone(t, ad, ak)
	c = phone(t, cd, ck)
	check(t, c.SetPeers(a.n.Addr()))
	archived(c)
	member(a, "Renamed", 1)
	if len(directory(t, c)) != 3 {
		t.Fatal("unexpected cross-chat change")
	}
}
