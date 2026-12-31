package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
)

func TestPanelSnapshots(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	sample := WebPanel{Seq: 1, Active: id, URL: "https://example.test/a?q=a%26b&title=two+words#x",
		Pages: []string{id, strings.Repeat("b", 32)}, Bounds: [4]float64{.45, .12, .55, .88}}
	for _, verb := range []string{"", "back", "forward", "reload", "stop"} {
		sample.Action = verb
		data, _ := json.Marshal(sample)
		p, ok := decodePanel(strings.NewReader(string(data)))
		if !ok || p.Active != sample.Active || p.Action != sample.Action || p.URL != sample.URL || p.Bounds != sample.Bounds || len(p.Pages) != 2 {
			t.Fatalf("failed to round trip %q", verb)
		}
	}
	const hidden = `{"seq":1,"pages":[],"active":"","url":"","bounds":[0,0,0,0],"action":""}`
	if _, ok := decodePanel(strings.NewReader(hidden)); !ok {
		t.Fatal("cannot close all tabs")
	}
	for _, bad := range []string{`{}`, hidden + hidden, hidden[:len(hidden)-1], `{"seq":1,` + hidden[1:],
		strings.Replace(hidden, "[]", "null", 1), strings.Replace(hidden, `"url":""`, `"url":null`, 1),
		strings.Replace(hidden, `"active":""`, `"active":"x"`, 1), strings.Replace(hidden, "[0,0,0,0]", "[0,0,0,null]", 1),
		strings.Replace(hidden, `"action":""`, `"action":"reload"`, 1), strings.Replace(hidden, ",\"url\":\"\"", "", 1),
		strings.Replace(hidden, "[0,0,0,0]", "[0,0,0,0,0]", 1), strings.Replace(hidden, "[]", `["page"]`, 1),
	} {
		if _, ok := decodePanel(strings.NewReader(bad)); ok {
			t.Errorf("accepted invalid snapshot %q", bad)
		}
	}
	for i, mutate := range []func(*WebPanel){
		func(p *WebPanel) { p.Active = strings.Repeat("a", 32) },
		func(p *WebPanel) { p.Pages = []string{id, id} },
		func(p *WebPanel) { p.Pages = append([]string{id}, make([]string, 8)...) },
		func(p *WebPanel) { p.Seq = 0 },
		func(p *WebPanel) { p.Action = "evaluate" },
		func(p *WebPanel) { p.URL = "file:///bad" },
		func(p *WebPanel) { p.Bounds[1] = 0 },
		func(p *WebPanel) { p.Bounds[3] = 0 },
		func(p *WebPanel) { p.Bounds[0] = -1 },
		func(p *WebPanel) { p.Bounds[2] = 0.9 },
	} {
		p := sample
		mutate(&p)
		data, _ := json.Marshal(p)
		if _, ok := decodePanel(strings.NewReader(string(data))); ok {
			t.Errorf("accepted bad snapshot %d", i)
		}
	}
}

func TestPanelWindowOnly(t *testing.T) {
	const path = "/api/web-panel"
	dir := t.TempDir()
	other := window(t, t.Context(), dir)
	const body = `{"seq":4,"pages":[],"active":"","url":"","bounds":[0,0,0,0],"action":""}`
	otherAuth := login(t, other)
	perform(t, request(t, other, "POST", path, body, otherAuth), 404)
	var locked atomic.Bool
	var calls atomic.Int32
	bridge := &WebActions{Panel: func(ctx context.Context, p WebPanel, epoch uint64) WebStatus {
		if ctx.Err() != nil || p.Seq != 4 || epoch != 3 {
			t.Error("unexpected snapshot")
		}
		if count := calls.Add(1); count == 3 {
			locked.Store(true)
			return WebStatus{URL: "https://example.org/"}
		} else if count > 1 {
			return WebStatus{Error: "stale"}
		}
		return WebStatus{URL: "file:///not-a-webpage", Close: true}
	}}
	s, err := StartDesktop(t.Context(), dir, fstest.MapFS{"index.html": {}}, nil, nil, nil,
		&AppLock{Locked: locked.Load, Epoch: func() uint64 { return 3 }}, bridge)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	auth := login(t, s)
	post := func() *http.Request { return request(t, s, "POST", path, body, auth) }
	perform(t, request(t, s, "POST", path, body, otherAuth), 403)
	perform(t, request(t, s, "POST", "/api/chats/"+strings.Repeat("a", 32)+"/web-panel", body, auth), 404)
	perform(t, request(t, s, "POST", path+"?url=x", body, auth), 404)
	perform(t, request(t, s, "GET", path, "", auth), 404)
	wrong := post()
	wrong.Header.Set("Content-Type", "text/plain")
	perform(t, wrong, 400)
	locked.Store(true)
	perform(t, post(), http.StatusLocked)
	locked.Store(false)
	if calls.Load() != 0 {
		t.Fatal("unauthorized host call")
	}
	var result WebStatus
	if err := json.NewDecoder(perform(t, post(), 200).Body).Decode(&result); err != nil || !result.Close || result.URL != "" {
		t.Fatal("bad panel status")
	}
	perform(t, post(), 409)
	perform(t, post(), http.StatusLocked)
}

func TestPanelAddress(t *testing.T) {
	for _, path := range []string{"/path%ZZ", "/?q=" + strings.Repeat("x", maxLinkSize)} {
		if got := panelAddress("https://example.test:8080" + path); got != "https://example.test:8080/" {
			t.Fatal("lost the real origin")
		}
	}
	if panelAddress("file:///path") != "" || panelAddress("http://user@example.org/") != "" {
		t.Fatal("invalid toolbar URL")
	}
}
