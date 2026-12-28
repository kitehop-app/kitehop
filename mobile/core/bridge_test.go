package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/chats"
)

func req[T any](t *testing.T, d *Device, method, path string, in any) T {
	t.Helper()
	var body []byte
	if in != nil {
		b, err := json.Marshal(in)
		check(t, err)
		body = b
	}
	data, err := d.Request(method, path, string(body))
	check(t, err)
	var result T
	check(t, json.Unmarshal([]byte(data), &result))
	return result
}

func directory(t *testing.T, d *Device) []chats.Chat {
	t.Helper()
	return req[chats.List](t, d, "GET", "/chats", nil).Chats
}

func addPhone(t *testing.T, owner, child *Device, choice string) {
	t.Helper()
	check(t, owner.StartAdd("Main", choice))
	wait(t, owner, func(v view) bool { return v.Step == "waiting_join" })
	check(t, child.Join(owner.n.Addr(), "Phone"))
	digits := wait(t, child, func(v view) bool { return v.Step == "code" })
	challenge := wait(t, owner, func(v view) bool { return v.Step == "digits" })
	if owner.SubmitDigits("wrong", digits.Code) == nil {
		t.Fatal("stale response")
	}
	check(t, owner.SubmitDigits(challenge.Token, digits.Code))
	match := wait(t, owner, func(v view) bool { return v.Step == "matched" })
	if owner.AcknowledgeMatch("wrong") == nil || snapshot(t, child).Step != "code" {
		t.Fatal("missing display acknowledgment")
	}
	check(t, owner.AcknowledgeMatch(match.Token))
	confirm := wait(t, child, func(v view) bool { return v.Step == "confirm" })
	check(t, child.Confirm(confirm.Token, true))
	wait(t, owner, func(v view) bool { return v.Step == "added" })
	wait(t, child, func(v view) bool { return v.Online > 0 })
}

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	until := time.Now().Add(20 * time.Second)
	for !condition() {
		if time.Now().After(until) {
			t.Fatalf("did not converge: %s", what)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestMobileDirectoryAndExport(t *testing.T) {
	dir, keys := t.TempDir(), &vault{}
	d := phone(t, dir, keys)
	main := directory(t, d)[0]
	base := "/chats/" + main.ID
	for _, bad := range []string{"/stop", "/status", base + "/stop", base + "/events", base + "/messages?follow=true", base + "/../status", base + "/%73tatus"} {
		if _, err := d.Request("GET", bad, ""); err == nil {
			t.Fatalf("unsupported operation: %s", bad)
		}
	}
	req[api.Result](t, d, "POST", base+"/alias", map[string]string{"device": main.Device, "name": "Pocket"})
	chat := req[chats.Chat](t, d, "POST", "/chats", map[string]any{"name": "Study", "icon": "book", "devices": []string{}})
	path := "/chats/" + chat.ID
	var first string
	for _, text := range []string{"one", "two", "three"} {
		r := req[api.Result](t, d, "POST", path+"/messages", api.Input{Text: text})
		if first == "" {
			first = r.ID
		}
	}
	page := req[api.Page](t, d, "GET", path+"/history?limit=2", nil)
	if len(page.Messages) != 2 || page.Messages[0].Text != "two" || !page.More {
		t.Fatalf("bad page: %+v", page)
	}
	older := req[api.Page](t, d, "GET", path+"/history?limit=2&before="+page.Messages[0].ID, nil)
	if len(older.Messages) != 1 || older.More || older.Messages[0].ID != first {
		t.Fatal("overlap or omission")
	}
	source := filepath.Join(t.TempDir(), "input")
	check(t, os.WriteFile(source, []byte("document"), 0600))
	id, err := d.SendFile(chat.ID, source, "notes.pdf", "class")
	check(t, err)
	if err := d.ExportFile(chat.ID, id, source); err == nil {
		t.Fatal("overwrote existing export")
	}
	check(t, d.Close())
	d = phone(t, dir, keys)
	st := req[api.Status](t, d, "GET", base+"/status", nil)
	if st.Name != "Pocket" || len(st.Devices) != 1 || st.Devices[0].OriginalName == "" {
		t.Fatal("local name lost after restart")
	}
	after := directory(t, d)[1]
	if after.Icon != "book" || after.LastMessage == nil || after.LastMessage.File != "notes.pdf" || after.AuthorName != "Pocket" {
		t.Fatalf("wrong summary: %+v", after)
	}
	names := req[api.Page](t, d, "GET", path+"/history?kind=file&q=NOTES", nil)
	if len(names.Messages) != 1 || names.Messages[0].ID != id {
		t.Fatal("lost file search")
	}
	dst := filepath.Join(t.TempDir(), "output")
	if err := d.ExportFile(main.ID, id, dst); err == nil {
		t.Fatal("cross-chat export")
	}
	check(t, d.ExportFile(chat.ID, id, dst))
	b, err := os.ReadFile(dst)
	check(t, err)
	if string(b) != "document" {
		t.Fatal("wrong bytes")
	}
}

func TestMobileInvitationsAndHistory(t *testing.T) {
	a := phone(t, t.TempDir(), &vault{})
	b := phone(t, t.TempDir(), &vault{})
	cdir, ckeys := t.TempDir(), &vault{}
	c := phone(t, cdir, ckeys)
	other := phone(t, t.TempDir(), &vault{})
	if a.StartAdd("Main", "") == nil {
		t.Fatal("implicit history")
	}
	addPhone(t, a, b, "all")
	old, err := a.Send("old")
	check(t, err)
	source := filepath.Join(t.TempDir(), "source")
	check(t, os.WriteFile(source, []byte("old bytes"), 0600))
	doc, err := a.SendFile(a.server.PrimaryID(), source, "old.txt", "")
	check(t, err)
	wait(t, b, func(v view) bool { return len(v.Messages) == 1 && v.Messages[0].ID == old })
	addPhone(t, a, c, "new")
	addPhone(t, a, other, "all")
	check(t, c.SetPeers(b.n.Addr()+"\n"+a.n.Addr()))
	wait(t, c, func(v view) bool { return v.Online >= 2 })
	latest, err := b.Send("fresh")
	check(t, err)
	wait(t, c, func(v view) bool {
		return slices.ContainsFunc(v.Messages, func(m message) bool { return m.ID == latest })
	})
	if v := snapshot(t, c); len(v.Messages) != 1 || v.Messages[0].Text != "fresh" {
		t.Fatal("historical message forwarded")
	}
	if files := req[api.FileList](t, c, "GET", "/chats/"+c.server.PrimaryID()+"/files", nil); len(files.Files) != 0 {
		t.Fatal("historical file leaked")
	}
	if err := c.ExportFile(c.server.PrimaryID(), doc, filepath.Join(t.TempDir(), "blocked")); err == nil {
		t.Fatal("old file exported")
	}
	target := id(c.n.ID())
	check(t, c.Close())
	group := req[chats.Chat](t, a, "POST", "/chats", map[string]any{"name": "Private", "icon": "home", "devices": []string{id(b.n.ID()), target}})
	path := "/chats/" + group.ID
	msg := req[api.Result](t, a, "POST", path+"/messages", api.Input{Text: "private"})
	eventually(t, "online invite", func() bool {
		entries := directory(t, b)
		return len(entries) == 2 && entries[1].LastMessage != nil && entries[1].LastMessage.ID == msg.ID
	})
	eventually(t, "offline recipient pending", func() bool {
		g := directory(t, a)[1]
		return len(g.PendingDevices) == 1 && g.PendingDevices[0] == target
	})
	c = phone(t, cdir, ckeys)
	check(t, c.SetPeers(a.n.Addr()+"\n"+b.n.Addr()))
	eventually(t, "queued invitation", func() bool {
		rows := directory(t, c)
		return len(rows) == 2 && rows[1].Name == "Private" && rows[1].Icon == "home" && rows[1].LastMessage != nil && rows[1].LastMessage.ID == msg.ID
	})
	eventually(t, "batch committed", func() bool {
		g := directory(t, a)[1]
		return len(g.Members) == 2 && len(g.PendingDevices) == 0
	})
	eventually(t, "direct association between invitees", func() bool {
		for _, d := range []*Device{b, c} {
			g := directory(t, d)[1]
			if len(g.Members) != 2 {
				return false
			}
			status := req[api.Status](t, d, "GET", "/chats/"+g.ID+"/status", nil)
			var connected int
			for _, peer := range status.Devices {
				if peer.Online && peer.Current {
					connected++
				}
			}
			if connected < 3 {
				return false
			}
		}
		return true
	})
	if len(directory(t, other)) != 1 {
		t.Fatal("unselected device received an invitation")
	}
	for _, d := range []*Device{a, b, c, other} {
		rows := req[api.Page](t, d, "GET", "/chats/"+d.server.PrimaryID()+"/history", nil)
		for _, m := range rows.Messages {
			if m.ID == msg.ID || strings.Contains(m.Text, "private") {
				t.Fatal("private content in all devices")
			}
		}
	}
	check(t, a.Close())
	bc := directory(t, b)[1]
	cc := directory(t, c)[1]
	direct := req[api.Result](t, b, "POST", "/chats/"+bc.ID+"/messages", api.Input{Text: "without inviter"})
	eventually(t, "direct message without inviter", func() bool {
		return directory(t, c)[1].LastMessage.ID == direct.ID
	})
	req[api.Result](t, b, "POST", "/chats/"+b.server.PrimaryID()+"/alias", map[string]string{"device": target, "name": "Pocket C"})
	status := req[api.Status](t, b, "GET", "/chats/"+bc.ID+"/status", nil)
	if !slices.ContainsFunc(status.Devices, func(d api.Device) bool { return d.ID == cc.Device && d.Name == "Pocket C" && d.PrimaryID == target }) {
		t.Fatal("lost mapped alias")
	}
}
func TestForegroundRelayLease(t *testing.T) {
	a := phone(t, t.TempDir(), &vault{})
	b := phone(t, t.TempDir(), &vault{})
	addPhone(t, a, b, "all")
	if a.CopyNow("text", []byte("disabled")) == nil {
		t.Fatal("enabled without consent")
	}
	check(t, a.SetRelay(true))
	check(t, a.CopyNow("text", []byte("before consent")))
	check(t, b.SetRelay(true))
	assertEmpty := func() {
		t.Helper()
		packet, err := b.TakeCopy()
		check(t, err)
		if len(packet) != 1 || packet[0] != 0 {
			t.Fatal("empty bridge result must carry exactly the no-change tag")
		}
	}
	assertEmpty()
	eventually(t, "new foreground copy", func() bool {
		buf := []byte("recent")
		check(t, a.CopyNow("text", buf))
		clear(buf)
		time.Sleep(10 * time.Millisecond)
		packet, err := b.TakeCopy()
		check(t, err)
		if len(packet) == 1 && packet[0] == 0 {
			return false
		}
		if string(packet) != "\x01recent" {
			t.Fatal("copied stale or mutated data")
		}
		return true
	})
	check(t, b.SetRelay(false))
	assertEmpty()
	if b.CopyNow("text", []byte("disabled")) == nil {
		t.Fatal("background copy accepted")
	}
	if len(snapshot(t, a).Messages) != 0 || len(snapshot(t, b).Messages) != 0 {
		t.Fatal("copy retained in messages")
	}
}

func TestNewOnlyCannotDelegateOlderHistory(t *testing.T) {
	a := phone(t, t.TempDir(), &vault{})
	b := phone(t, t.TempDir(), &vault{})
	c := phone(t, t.TempDir(), &vault{})
	d := phone(t, t.TempDir(), &vault{})
	addPhone(t, a, b, "all")
	_, err := a.Send("before")
	check(t, err)
	src := filepath.Join(t.TempDir(), "private")
	check(t, os.WriteFile(src, []byte("hidden"), 0600))
	previous, err := a.SendFile(a.server.PrimaryID(), src, "private.txt", "")
	check(t, err)
	addPhone(t, a, c, "new")
	shared, err := a.Send("after")
	check(t, err)
	wait(t, c, func(v view) bool { return len(v.Messages) == 1 && v.Messages[0].ID == shared })
	addPhone(t, c, d, "all")
	check(t, d.SetPeers(a.n.Addr()+"\n"+b.n.Addr()+"\n"+c.n.Addr()))
	wait(t, d, func(v view) bool { return v.Online == 3 })
	marker, err := a.Send("marker")
	check(t, err)
	wait(t, d, func(v view) bool {
		return slices.ContainsFunc(v.Messages, func(m message) bool { return m.ID == marker })
	})
	page := req[api.Page](t, d, "GET", "/chats/"+d.server.PrimaryID()+"/history", nil)
	if len(page.Messages) != 2 || page.Messages[0].ID != shared || page.Messages[1].ID != marker {
		t.Fatalf("scope expanded: %+v", page)
	}
	if d.ExportFile(d.server.PrimaryID(), previous, filepath.Join(t.TempDir(), "blocked")) == nil {
		t.Fatal("inherited grant leaked attachment")
	}
}
