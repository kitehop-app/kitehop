package chats

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
)

func TestUploadDuringRenameAndOtherRequests(t *testing.T) {
	s := start(t, config(t))
	request(t, s, "POST", "/init", "{}", "")
	a := list(t, s)[0]
	b := call[Chat](t, s, "POST", "/chats", `{"name":"B"}`)
	base := "/chats/" + b.ID
	reader, writer := io.Pipe()
	defer writer.Close()
	r := httptest.NewRequestWithContext(t.Context(), "POST", base+"/files?name=private.txt&device="+b.Device, reader)
	r.Header.Set("Content-Type", "application/octet-stream")
	done := make(chan struct{})
	w := httptest.NewRecorder()
	go func() {
		defer close(done)
		defer reader.Close()
		s.ServeHTTP(w, r)
	}()
	// The first successful write means the upload has already selected B.
	if _, err := io.WriteString(writer, "only in "); err != nil {
		t.Fatal(err)
	}
	request(t, s, "POST", base+"/name", `{"name":"Renamed"}`, "")
	c := call[Chat](t, s, "POST", "/chats", `{"name":"B"}`)
	for _, other := range []Chat{a, c} {
		request(t, s, "POST", "/chats/"+other.ID+"/messages", `{"text":"public"}`, "")
	}
	if _, err := io.WriteString(writer, "B"); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("upload blocked")
	}
	var result api.Result
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.ID) != 64 {
		t.Fatalf("upload failed: %d %s", w.Code, w.Body.String())
	}
	file := "/files/" + result.ID + "/content?device="
	for _, other := range []Chat{a, c} {
		route := "/chats/" + other.ID
		if got := call[api.FileList](t, s, "GET", route+"/files", ""); len(got.Files) != 0 {
			t.Fatal("attachment crossed a chat boundary")
		}
		request(t, s, "GET", route+file+b.Device, "", "expired")
		request(t, s, "GET", route+file+other.Device, "", "unavailable")
		request(t, s, "DELETE", route+"/messages/"+result.ID, "", "not_found")
	}
	w = httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", base+file+b.Device, nil))
	if w.Code != 200 || w.Body.String() != "only in B" || w.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("attachment not available in original location: %d", w.Code)
	}
}

func TestInstallationEventsCarryNoForeignMessages(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s := start(t, config(t))
	request(t, s, "POST", "/init", "{}", "")
	a := list(t, s)[0]
	primary := stream(t, ctx, s, "GET", "/events", api.Input{})
	if ready := event(t, primary, "ready"); ready.ID != a.Device {
		t.Fatal("wrong event stream")
	}
	await := func(d *json.Decoder, kind string) api.Event {
		t.Helper()
		for {
			var e api.Event
			if err := d.Decode(&e); err != nil {
				t.Fatal(err)
			}
			if e.Type == kind {
				return e
			}
			if e.Type != "refresh" && e.Type != "devices" {
				t.Fatalf("unexpected event in %s stream: %+v", kind, e)
			}
		}
	}
	b := call[Chat](t, s, "POST", "/chats", `{"name":"Other"}`)
	if e := await(primary, "chats"); e != (api.Event{Type: "chats"}) {
		t.Fatalf("unexpected catalog details: %+v", e)
	}
	base := "/chats/" + b.ID
	secondary := stream(t, ctx, s, "GET", base+"/events", api.Input{})
	if e := event(t, secondary, "ready"); e.ID != b.Device {
		t.Fatal("wrong second event stream")
	}
	msg := call[api.Result](t, s, "POST", base+"/messages", `{"text":"private"}`)
	if e := await(secondary, "message"); e.ID != msg.ID {
		t.Fatalf("wrong message event: %+v", e)
	}
	if e := await(primary, "chats"); e != (api.Event{Type: "chats"}) {
		t.Fatalf("message details escaped through catalog: %+v", e)
	}
	request(t, s, "POST", base+"/preferences", `{"preview":"full"}`, "")
	if e := await(primary, "preferences"); e != (api.Event{Type: "preferences"}) {
		t.Fatalf("unexpected settings details: %+v", e)
	}
	request(t, s, "POST", "/chats/"+a.ID+"/name", `{"name":"Renamed"}`, "")
	await(secondary, "preferences")
	await(secondary, "chats")
}

func TestMissingDeviceCannotBecomeANewIdentity(t *testing.T) {
	cfg := config(t)
	s := start(t, cfg)
	c := call[Chat](t, s, "POST", "/chats", `{"name":"Account"}`)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(cfg.Dir, "local", "chats", c.ID, "local", "store.db")
	if err := os.Rename(db, db+".saved"); err != nil {
		t.Fatal(err)
	}
	if other, err := Start(t.Context(), cfg, "test"); err == nil {
		other.Close()
		t.Fatal("missing chat silently replaced")
	}
	if err := os.Rename(db+".saved", db); err != nil {
		t.Fatal(err)
	}
	s = start(t, cfg)
	if got := list(t, s); len(got) != 2 || !reflect.DeepEqual(got[1], c) {
		t.Fatalf("identity changed: %+v", got)
	}
}
