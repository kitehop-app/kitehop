package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/relay"
)

// Exercise the private API over loopback, including the real peer TLS link.
func TestRelayEndpoints(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	a, b := testServer(t, ctx), testServer(t, ctx)
	b.hostname = "Phone"
	ha, hb := httptest.NewServer(a), httptest.NewServer(b)
	defer ha.Close()
	defer hb.Close()
	request := func(h *httptest.Server, path string, in map[string]string, out any, status int) {
		t.Helper()
		method := "GET"
		var body io.Reader
		if in != nil {
			method = "POST"
			data, err := json.Marshal(in)
			if err != nil {
				t.Fatal(err)
			}
			body = bytes.NewReader(data)
		}
		req, err := http.NewRequestWithContext(ctx, method, h.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := h.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != status || res.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: status %d", path, res.StatusCode)
		}
		dec := json.NewDecoder(res.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(out); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if _, err := dec.Token(); err != io.EOF {
			t.Fatal("extra response data", err)
		}
	}
	list := func(h *httptest.Server) RelayList {
		t.Helper()
		var v RelayList
		request(h, "/relay", nil, &v, 200)
		if len(v.Device) != 64 || v.Peers == nil || v.Pending == nil {
			t.Fatal("incomplete relay metadata")
		}
		return v
	}
	if got := list(ha); len(got.Peers) != 0 || len(got.Pending) != 0 {
		t.Fatal("unpaired relay enabled")
	}
	call(t, a, "POST", "/init", Input{Name: "Desk"})
	add := openStream(t, ctx, a, "/add")
	join := requestStream(t, ctx, b, "POST", "/join", Input{Address: a.Addr()})
	nextEvent(t, join, "waiting")
	code := nextEvent(t, join, "code").Code
	call(t, a, "POST", "/answer", Input{Prompt: nextEvent(t, add, "digits").Prompt, Answer: code})
	call(t, a, "POST", "/answer", Input{Prompt: nextEvent(t, add, "matched").Prompt, Answer: "displayed"})
	call(t, b, "POST", "/answer", Input{Prompt: nextEvent(t, join, "confirm").Prompt, Answer: "y"})
	nextEvent(t, add, "added")
	nextEvent(t, join, "joined")
	aid, bid := id(a.n.ID()), id(b.n.ID())
	for {
		left, right := list(ha), list(hb)
		if len(left.Peers) == 1 && len(right.Peers) == 1 {
			if left.Device != aid || right.Device != bid || left.Peers[0] != (RelayPeer{bid, "Phone"}) || right.Peers[0] != (RelayPeer{aid, "Desk"}) {
				t.Fatal("incorrect relay targets")
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("timeout waiting for relay targets")
		case <-time.After(time.Millisecond * 10):
		}
	}
	events := requestStream(t, ctx, b, "GET", "/events", Input{})
	nextEvent(t, events, "ready")
	text := []byte("private clipboard 剪贴板")
	data := base64.StdEncoding.EncodeToString(text)
	before := time.Now().UnixMilli()
	request(ha, "/relay/send", map[string]string{"device": aid, "peer": bid, "kind": "text", "data": data}, &struct{}{}, 200)
	for {
		var event map[string]any
		if err := events.Decode(&event); err != nil {
			t.Fatal(err)
		}
		if event["type"] == "relay" {
			if len(event) != 1 {
				t.Fatal("notification exposed clipboard metadata or content")
			}
			break
		}
	}
	pending := list(hb).Pending
	if len(pending) != 1 {
		t.Fatal("missing relay")
	}
	o := pending[0]
	if _, ok := relayID(o.ID, 16); !ok || o.Name != "Desk" || o.Peer != aid || o.Kind != relay.Text || o.Size != len(text) || o.Expires <= before || o.Expires > time.Now().Add(time.Minute).UnixMilli() {
		t.Fatal("incorrect offer metadata")
	}
	var problem Result
	action := map[string]string{"device": aid, "id": o.ID}
	request(hb, "/relay/take", action, &problem, 409)
	if problem.Error != "relay_expired" || len(list(hb).Pending) != 1 {
		t.Fatal("wrong identity consumed offer")
	}
	action["device"] = bid
	var received map[string]string
	request(hb, "/relay/take", action, &received, 200)
	if len(received) != 2 || received["kind"] != "text" || received["data"] != data {
		t.Fatal("invalid take response")
	}
	request(hb, "/relay/take", action, &problem, 409)
	if problem.Error != "relay_expired" || len(list(hb).Pending) != 0 {
		t.Fatal("offer reused")
	}

	var img bytes.Buffer
	if err := png.Encode(&img, image.NewGray(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	picture := map[string]string{"device": bid, "peer": aid, "kind": "png", "data": base64.StdEncoding.EncodeToString(img.Bytes())}
	for range 4 {
		request(hb, "/relay/send", picture, &struct{}{}, 200)
	}
	request(hb, "/relay/send", picture, &problem, 409)
	if problem.Error != "relay_busy" {
		t.Fatal("pending limit not applied")
	}
	pending = list(ha).Pending
	if len(pending) != 4 || pending[0].Kind != relay.PNG || pending[0].Size != img.Len() {
		t.Fatal("missing images")
	}
	for i, o := range pending {
		action := map[string]string{"device": aid, "id": o.ID}
		if i == 0 {
			var p RelayData
			request(ha, "/relay/take", action, &p, 200)
			if p.Kind != relay.PNG || !bytes.Equal(p.Data, img.Bytes()) {
				t.Fatal("PNG changed")
			}
		} else {
			request(ha, "/relay/dismiss", action, &struct{}{}, 200)
			request(ha, "/relay/take", action, &problem, 409)
			if problem.Error != "relay_expired" {
				t.Fatal("dismissed offer survived")
			}
		}
	}
	for _, s := range []*Server{a, b} {
		nextEvent(t, call(t, s, "GET", "/messages", Input{}), "done")
	}
	call(t, a, "DELETE", "/devices/"+bid, Input{})
	request(ha, "/relay/send", map[string]string{"device": aid, "peer": bid, "kind": "text", "data": data}, &problem, 409)
	if problem.Error != "relay_unavailable" || len(list(ha).Peers) != 0 {
		t.Fatal("relay available after removal")
	}
}

func TestRelayValidation(t *testing.T) {
	s := testServer(t, t.Context())
	call(t, s, "POST", "/init", Input{Name: "Desk"})
	device, peer := id(s.n.ID()), strings.Repeat("f", 64)
	send := func(kind, data string) string {
		return fmt.Sprintf(`{"device":%q,"peer":%q,"kind":%q,"data":%q}`, device, peer, kind, data)
	}
	post := func(path, body string, unknown bool, want string) {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), "POST", path, strings.NewReader(body))
		if unknown {
			req.ContentLength = -1
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		var res Result
		if w.Code < 400 || json.Unmarshal(w.Body.Bytes(), &res) != nil || res.Error != want {
			t.Fatalf("%s: size %d, error %q, want %q", path, len(body), res.Error, want)
		}
	}
	valid := send("text", "YQ==")
	for _, v := range []string{
		"{}", valid + "{}", send("text", ""), send("text", "YQ"), send("text", "YR=="), send("text", "YQ==\n"),
		send("text", "/w=="), send("png", "YQ=="), send("html", "YQ=="),
		strings.Replace(valid, "peer", "Peer", 1), strings.Replace(valid, peer, peer[:12], 1),
		strings.Replace(valid, peer, strings.ToUpper(peer), 1), strings.Replace(valid, "device", "peer", 1),
		strings.Replace(valid, `"kind":"text"`, `"kind":null`, 1), strings.Replace(valid, "}", `,"peer":"other"}`, 1),
	} {
		post("/relay/send", v, false, "relay_invalid")
	}
	post("/relay/send?peer=other", valid, false, "relay_invalid")
	for _, kind := range []relay.Kind{relay.Text, relay.PNG} {
		size := relay.MaxText
		if kind == relay.PNG {
			size = relay.MaxPNG
		}
		// One byte over the decoded limit can have the same encoded length.
		post("/relay/send", send(string(kind), base64.StdEncoding.EncodeToString(make([]byte, size+1))), false, "relay_large")
	}
	action := fmt.Sprintf(`{"device":%q,"id":"00112233445566778899aabbccddeeff"}`, device)
	for _, tc := range []struct {
		path, body string
		limit      int
		want       string
	}{
		{"/relay/send", valid, MaxRelayBody, "relay_unavailable"},
		{"/relay/take", action, MaxRelayAction, "relay_expired"},
		{"/relay/dismiss", action, MaxRelayAction, "relay_expired"},
	} {
		body := tc.body + strings.Repeat(" ", tc.limit-len(tc.body))
		post(tc.path, body, true, tc.want)
		post(tc.path, body+" ", true, "relay_large")
		post(tc.path, body+" ", false, "relay_large")
	}
	w := httptest.NewRecorder()
	relayError(w, relay.ErrUnconfirmed)
	var e Result
	if w.Code != http.StatusGatewayTimeout || json.Unmarshal(w.Body.Bytes(), &e) != nil || e.Error != "relay_unconfirmed" {
		t.Fatal("uncertain delivery lost")
	}
}
