package chats

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/keystore"
	"github.com/kitehop-app/kitehop/internal/node"
)

type testKeys struct {
	mu          sync.Mutex
	keys        map[string][]byte
	blockDelete bool
}

func (k *testKeys) Get(name string) ([]byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if v, ok := k.keys[name]; ok {
		return bytes.Clone(v), nil
	}
	return nil, keystore.ErrNotFound
}
func (k *testKeys) Set(name string, b []byte) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.keys[name] = bytes.Clone(b)
	return nil
}
func (k *testKeys) Delete(name string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.blockDelete {
		return errors.New("unavailable")
	}
	delete(k.keys, name)
	return nil
}
func (*testKeys) IsFallback() bool { return false }

func config(t *testing.T) node.Config {
	return node.Config{Dir: t.TempDir(), Keys: &testKeys{keys: make(map[string][]byte)}, Listen: "127.0.0.1:0", NoDiscovery: true}
}

func start(t *testing.T, cfg node.Config) *Server {
	t.Helper()
	s, err := Start(t.Context(), cfg, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func request(t *testing.T, s http.Handler, method, path, data, wantError string) *json.Decoder {
	t.Helper()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(data)))
	if wantError != "" {
		var r api.Result
		if w.Code < 400 || json.Unmarshal(w.Body.Bytes(), &r) != nil || r.Error != wantError {
			t.Fatalf("%s %s: want %s, got %d %s", method, path, wantError, w.Code, w.Body.String())
		}
	} else if w.Code != 200 {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
	}
	return json.NewDecoder(w.Body)
}

func call[T any](t *testing.T, s http.Handler, method, path, data string) T {
	t.Helper()
	var result T
	if err := request(t, s, method, path, data, "").Decode(&result); err != nil {
		t.Fatal(err)
	}
	return result
}

func list(t *testing.T, s *Server) []Chat {
	t.Helper()
	return call[List](t, s, "GET", "/chats", "").Chats
}

func event(t *testing.T, dec *json.Decoder, kind string) api.Event {
	t.Helper()
	var e api.Event
	if err := dec.Decode(&e); err != nil || e.Type != kind {
		t.Fatalf("want %s, got %+v (%v)", kind, e, err)
	}
	return e
}

func TestUpgradeAndScopedHistory(t *testing.T) {
	cfg := config(t)
	old, err := api.Start(t.Context(), cfg, "old")
	if err != nil {
		t.Fatal(err)
	}
	request(t, old, "POST", "/init", `{"name":"Old"}`, "")
	request(t, old, "POST", "/messages", `{"text":"only in A"}`, "")
	device := call[api.Status](t, old, "GET", "/status", "").ID
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s := start(t, cfg)
	chats := list(t, s)
	if len(chats) != 1 || !chats[0].Primary || !chats[0].Grouped || chats[0].Name != "" || chats[0].Device != device || !validID(chats[0].ID) {
		t.Fatalf("changed primary: %+v", chats)
	}
	a := "/chats/" + chats[0].ID
	request(t, s, "POST", a+"/name", `{"name":"Private Label"}`, "")
	second := call[Chat](t, s, "POST", "/chats", `{"name":"Private Label"}`)
	b := "/chats/" + second.ID
	if !second.Grouped || second.Primary || second.Device == device || a == b {
		t.Fatalf("unexpected secondary: %+v", second)
	}
	if st := call[api.Status](t, s, "GET", b+"/status", ""); st.ID != second.Device || st.Address == s.Addr() || !strings.HasPrefix(st.Address, "127.0.0.1:") || len(st.Devices) != 1 {
		t.Fatalf("bad secondary status: %+v", st)
	}
	request(t, s, "POST", "/messages", `{"text":"no scope"}`, "chat_required")
	request(t, s, "DELETE", "/devices/bad", "", "chat_required")
	request(t, s, "POST", b+"/messages", `{"text":"only in B"}`, "")
	request(t, s, "POST", b+"/preferences", `{"preview":"private"}`, "")
	request(t, s, "POST", "/preferences", `{"language":"zh"}`, "")
	request(t, s, "DELETE", a, "", "grouped")
	request(t, s, "DELETE", b, "", "grouped")
	before := list(t, s)
	if before[0].Name != second.Name {
		t.Fatal("rename failed")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(cfg.Dir, "local", "chats", "store.db"))
	if err != nil || bytes.Contains(data, []byte("Private Label")) {
		t.Fatalf("missing or unencrypted catalog: %v", err)
	}
	s = start(t, cfg)
	if after := list(t, s); !reflect.DeepEqual(before, after) {
		t.Fatalf("changed catalog: %+v vs %+v", before, after)
	}
	for route, want := range map[string]string{a: "only in A", b: "only in B", "": "only in A"} {
		if p := call[api.Preferences](t, s, "GET", route+"/preferences", ""); p.Language != "zh" || p.Preview != "private" {
			t.Fatalf("settings not shared: %+v", p)
		}
		d := request(t, s, "GET", route+"/messages", "", "")
		if e := event(t, d, "message"); e.Message.Text != want {
			t.Fatalf("%s read %q", route, e.Message.Text)
		}
		event(t, d, "done")
	}
}

func TestCandidateCleanup(t *testing.T) {
	cfg := config(t)
	s := start(t, cfg)
	keys := cfg.Keys.(*testKeys)
	original := len(keys.keys)
	create := func() Chat { return call[Chat](t, s, "POST", "/chats", `{"name":"测试","join":true}`) }
	a := create()
	path := "/chats/" + a.ID
	if a.Grouped || a.Pending || len(keys.keys) <= original {
		t.Fatal("wrong candidate state")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = start(t, cfg)
	keys.blockDelete = true
	if result := call[api.Result](t, s, "DELETE", path, ""); !result.Cleanup {
		t.Fatal("expected deferred cleanup")
	}
	if len(list(t, s)) != 1 {
		t.Fatal("cancelled candidate remained visible")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	keys.blockDelete = false
	s = start(t, cfg)
	if len(list(t, s)) != 1 || len(keys.keys) != original {
		t.Fatalf("incomplete cleanup: %d keys, want %d", len(keys.keys), original)
	}
	if _, err := os.Lstat(filepath.Join(cfg.Dir, "local", "chats", a.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("candidate directory not removed: %v", err)
	}
	b := create()
	if b.ID == a.ID || b.Device == a.Device {
		t.Fatal("reused an abandoned ID")
	}
	request(t, s, "POST", path+"/init", "{}", "not_found")
	request(t, s, "DELETE", "/chats/"+b.ID, "", "")
	if len(keys.keys) != original {
		t.Fatal("candidate keys retained")
	}
	request(t, s, "POST", "/init", "{}", "")
}

func TestRejectInvalidScopeAndAmbiguousInput(t *testing.T) {
	s := start(t, config(t))
	primary := "/chats/" + list(t, s)[0].ID
	for _, bad := range []string{"/chats/../stop", primary + "/../stop", primary + "//stop", primary + "/%73top", primary + "%2Fstop"} {
		request(t, s, "POST", bad, "{}", "input")
	}
	request(t, s, "POST", primary+"/stop", "{}", "not_found")
	request(t, s, "POST", "/chats/invalid/init", "{}", "not_found")
	request(t, s, "DELETE", primary, "", "grouped")
	for _, bad := range []string{`{"name":"x","join":false,"join":true}`, `{"name":"x","join":null}`, `{"name":"x","other":1}`, `{"name":"x"} {}`} {
		request(t, s, "POST", "/chats", bad, "input")
	}
	for _, bad := range []string{"", "  ", "a\nb", "a\u202eb", strings.Repeat("中", 43)} {
		data, _ := json.Marshal(map[string]string{"name": bad})
		request(t, s, "POST", "/chats", string(data), "name")
	}
	if len(list(t, s)) != 1 {
		t.Fatal("invalid operation changed the catalog")
	}
}

func stream(t *testing.T, ctx context.Context, s *Server, method, path string, body api.Input) *json.Decoder {
	t.Helper()
	host := httptest.NewServer(s)
	t.Cleanup(host.Close)
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, method, host.URL+path, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	res, err := host.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != 200 {
		t.Fatalf("%s: %d", path, res.StatusCode)
	}
	return json.NewDecoder(res.Body)
}

func TestPairScopedJoinRejectsDuplicateBeforeDigits(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	old := start(t, config(t))
	fresh := start(t, config(t))
	request(t, old, "POST", "/init", `{"name":"Desk"}`, "")
	oldPrimary := "/chats/" + list(t, old)[0].ID
	other := call[Chat](t, old, "POST", "/chats", `{"name":"Other"}`)
	joinPath := func() string {
		c := call[Chat](t, fresh, "POST", "/chats", `{"name":"Desk","join":true}`)
		return "/chats/" + c.ID
	}
	begin := func(s *Server, path, addr string) *json.Decoder {
		t.Helper()
		d := stream(t, ctx, s, "POST", path, api.Input{Address: addr})
		event(t, d, "waiting")
		return d
	}
	answer := func(s *Server, path string, e api.Event, answer, code string) {
		t.Helper()
		data, _ := json.Marshal(api.Input{Prompt: e.Prompt, Answer: answer})
		request(t, s, "POST", path+"/answer", string(data), code)
	}
	a := joinPath()
	otherLocal := call[Chat](t, fresh, "POST", "/chats", `{"name":"Another"}`)
	add := begin(old, oldPrimary+"/add", "")
	request(t, old, "POST", "/chats/"+other.ID+"/add", "{}", "busy")
	join := begin(fresh, a+"/join", old.Addr())
	code := event(t, join, "code").Code
	// Neither way of starting a membership may change the binding set
	// after admission starts. An empty slot and normal sends remain safe.
	request(t, fresh, "POST", "/chats/"+list(t, fresh)[0].ID+"/init", "{}", "busy")
	request(t, fresh, "POST", "/chats", `{"name":"New","join":false}`, "busy")
	empty := joinPath()
	request(t, fresh, "DELETE", empty, "", "")
	request(t, fresh, "POST", "/chats/"+otherLocal.ID+"/messages", `{"text":"unrelated message"}`, "")
	request(t, fresh, "DELETE", a, "", "busy")
	request(t, fresh, "POST", "/chats/"+list(t, fresh)[0].ID+"/join", "{}", "busy")
	digits := event(t, add, "digits")
	answer(old, "/chats/"+other.ID, digits, code, "expired")
	answer(old, oldPrimary, digits, code, "")
	answer(old, oldPrimary, event(t, add, "matched"), "displayed", "")
	answer(fresh, a, event(t, join, "confirm"), "y", "")
	event(t, add, "added")
	event(t, join, "joined")
	for _, d := range []*json.Decoder{add, join} {
		if err := d.Decode(new(api.Event)); !errors.Is(err, io.EOF) {
			t.Fatalf("dialog did not end: %v", err)
		}
	}
	if chats := list(t, fresh); !chats[1].Grouped || chats[0].Grouped {
		t.Fatal("wrong membership")
	}
	legacy := list(t, fresh)[1]
	if legacy.CanDissolve {
		t.Fatal("direct join cannot dissolve another installation's primary")
	}
	request(t, fresh, "POST", a+"/dissolve", confirm(legacy), "forbidden")
	b := joinPath()
	begin(old, oldPrimary+"/add", "")
	dup := begin(fresh, b+"/join", old.Addr())
	if e := event(t, dup, "error"); e.Error != "duplicate_chat" {
		t.Fatalf("expected duplicate_chat, got %+v", e)
	}
	if err := dup.Decode(new(api.Event)); !errors.Is(err, io.EOF) {
		t.Fatalf("duplicate dialog did not end: %v", err)
	}
	request(t, fresh, "DELETE", b, "", "")
	request(t, fresh, "DELETE", a, "", "grouped")
}
