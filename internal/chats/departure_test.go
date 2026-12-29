package chats

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

func confirm(c Chat) string { return `{"device":"` + c.Device + `"}` }

func TestDissolveAndEraseLocalHistory(t *testing.T) {
	cfg := config(t)
	s := start(t, cfg)
	main := list(t, s)[0]
	request(t, s, "POST", "/init", "{}", "")
	group := call[Chat](t, s, "POST", "/chats", `{"name":"Field"}`)
	path := "/chats/" + group.ID
	if !group.CanDissolve || main.CanDissolve {
		t.Fatal("wrong permissions")
	}
	for _, op := range []string{"/dissolve", "/leave"} {
		request(t, s, "POST", "/chats/"+main.ID+op, confirm(main), "forbidden")
		request(t, s, "POST", path+op, confirm(main), "expired")
		request(t, s, "POST", path+op, "{}", "input")
		request(t, s, "POST", path+op, `{"device":"`+group.Device+`","name":"ignored"}`, "input")
		held, _, err := s.acquire(group.ID, "/files", true)
		if err != "" {
			t.Fatal(err)
		}
		request(t, s, "POST", path+op, confirm(group), "busy")
		s.release(held, "/files")
	}
	// Reading during a transition is needed for newly mounted windows.
	// In particular, a transient 409 on the initial /status is terminal.
	restore := s.beginRetire(s.active[group.ID], freezing)
	if restore == nil {
		t.Fatal("could not start transition")
	}
	request(t, s, "GET", path+"/status", "", "")
	request(t, s, "POST", path+"/messages", `{"text":"racing"}`, "busy")
	restore()
	request(t, s, "POST", path+"/messages", `{"text":"on this device"}`, "")
	request(t, s, "POST", path+"/dissolve", confirm(group), "")
	for i := range 2 {
		row := list(t, s)[1]
		if !row.Dissolved || row.CanDissolve || !row.Grouped || row.LastMessage == nil || row.LastMessage.Text != "on this device" {
			t.Fatal("wrong archive", i, row)
		}
		if st := call[api.Status](t, s, "GET", path+"/status", ""); st.Address != "" || st.ID != group.Device {
			t.Fatal("live archived service")
		}
		for _, op := range []string{"/name", "/messages", "/files", "/rejoin", "/invite", "/pair-device", "/dissolve"} {
			body := "{}"
			switch op {
			case "/name":
				body = `{"name":"other"}`
			case "/invite":
				body = `{"devices":["` + main.Device + `"]}`
			case "/dissolve":
				body = confirm(group)
			}
			request(t, s, "POST", path+op, body, "read_only")
		}
		request(t, s, "DELETE", path+"/messages/"+row.LastMessage.ID, "", "read_only")
		if i == 0 {
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s = start(t, cfg)
		}
	}
	keys := cfg.Keys.(*testKeys)
	keys.blockDelete = true
	if r := call[api.Result](t, s, "POST", path+"/leave", confirm(group)); !r.Cleanup {
		t.Fatal("concealed cleanup retry")
	}
	if len(list(t, s)) != 1 {
		t.Fatal("retired chat remained exposed")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	keys.blockDelete = false
	s = start(t, cfg)
	if _, err := os.Stat(filepath.Join(s.dir, group.ID)); !os.IsNotExist(err) {
		t.Fatal("retired directory remains", err)
	}
	keys.mu.Lock()
	for name := range keys.keys {
		if strings.HasPrefix(name, "chat/"+group.ID+"/") {
			t.Error("leftover credentials")
		}
	}
	keys.mu.Unlock()
	request(t, s, "POST", "/chats/"+main.ID+"/messages", `{"text":"still live"}`, "")
	if list(t, s)[0].Device != main.Device {
		t.Fatal("default identity changed")
	}
}

func TestDepartureReceiptScopeAndWire(t *testing.T) {
	s := start(t, config(t))
	request(t, s, "POST", "/init", "{}", "")
	group := call[Chat](t, s, "POST", "/chats", `{"name":"Trip"}`)
	n := s.active[group.ID].app.Node()
	b, _, _ := s.active[group.ID].app.PairContext()
	for _, dissolve := range []bool{false, true} {
		sig, err := n.SignDeparture(b, dissolve)
		if err != nil {
			t.Fatal(err)
		}
		receipt := departure{Signer: group.Device, Proof: sig, Dissolve: dissolve}
		original := receipt.packet(deviceString(b))
		validate := func(version wire.Purpose, control *pb.ChatControl) error {
			return wire.Validate(version, &pb.Packet{Body: &pb.Packet_Chat{Chat: control}})
		}
		if validate(wire.SyncDeparture, original) != nil || validate(wire.SyncChats, original) == nil {
			t.Fatal("incorrect version gate")
		}
		for _, mutate := range []func(*pb.ChatControl){
			func(p *pb.ChatControl) { p.Sender = nil }, func(p *pb.ChatControl) { p.Port = 1 },
			func(p *pb.ChatControl) { p.MemberProof = nil }, func(p *pb.ChatControl) { p.Candidate = p.Sender },
		} {
			wrong := proto.CloneOf(original)
			mutate(wrong)
			if validate(wire.SyncDeparture, wrong) == nil {
				t.Fatal("malformed notice accepted")
			}
		}
		if _, err := n.SignDeparture(node.ID{}, dissolve); err == nil {
			t.Fatal("signed wrong scope")
		}
		// Offering a deleted chat again cannot silently recreate local history.
		if !dissolve {
			continue
		}
		request(t, s, "POST", "/chats/"+group.ID+"/leave", confirm(group), "")
		if s.catalog.Departures[deviceString(b)].Signer != group.Device || s.lookupBinding(b) >= 0 {
			t.Fatal("lost durable receipt")
		}
	}
}
