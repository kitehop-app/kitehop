package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kitehop-app/kitehop/internal/node"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

func preferenceRequest(t *testing.T, s *Server, body string, code int) Preferences {
	t.Helper()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "POST", "/preferences", strings.NewReader(body)))
	if w.Code != code {
		t.Fatalf("preferences: got %d, want %d", w.Code, code)
	}
	var p Preferences
	if code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func TestPreferences(t *testing.T) {
	cfg := node.Config{Dir: t.TempDir(), Keys: make(testKeys), Listen: "127.0.0.1:0", NoDiscovery: true}
	start := func() *Server {
		t.Helper()
		s, err := Start(t.Context(), cfg, "test")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	s := start()
	var st Status
	if err := call(t, s, "GET", "/status", Input{}).Decode(&st); err != nil || st.Preferences != (Preferences{"system", "source"}) {
		t.Fatal("wrong defaults", st.Preferences, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	events := requestStream(t, ctx, s, "GET", "/events", Input{})
	nextEvent(t, events, "ready")
	if got := preferenceRequest(t, s, `{"preview":"full"}`, 200); got != (Preferences{"system", "full"}) {
		t.Fatal(got)
	}
	if got := nextEvent(t, events, "preferences"); got != (Event{Type: "preferences"}) {
		t.Fatal("preference update leaked details")
	}
	cancel()
	if got := preferenceRequest(t, s, `{"language":"zh"}`, 200); got != (Preferences{"zh", "full"}) {
		t.Fatal(got)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(s.prefs.path)
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		t.Fatal("preference file missing or not private", err)
	}
	s = start()
	var p Preferences
	if err := call(t, s, "GET", "/preferences", Input{}).Decode(&p); err != nil || p != (Preferences{"zh", "full"}) {
		t.Fatal("restart lost preferences", p, err)
	}
}

func TestInvalidPreferences(t *testing.T) {
	s := testServer(t, t.Context())
	for _, body := range []string{
		`{}`, `null`, `[]`, `{"language":null}`, `{"language":"other"}`, `{"language":"zh"}{}`,
		`{"Language":"zh"}`, `{"preview":"en"}`, `{"unknown":"en"}`, `{"preview":1}`,
		`{"language":"zh","preview":"full"}`, `{"preview":"private","preview":"full"}`,
		`{"preview":"full"}` + strings.Repeat(" ", maxPreferences),
	} {
		preferenceRequest(t, s, body, 400)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("POST", "/init", strings.NewReader(`{"language":"en"}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatal("unexpected field accepted on another endpoint")
	}
	if err := os.Mkdir(s.prefs.path, 0700); err != nil {
		t.Fatal(err)
	}
	preferenceRequest(t, s, `{"preview":"full"}`, 500)
	if s.prefs.get() != (Preferences{"system", "source"}) {
		t.Fatal("bad update changed preferences")
	}
}

func TestDamagedPreferencesStayPrivate(t *testing.T) {
	dir := t.TempDir()
	local := filepath.Join(dir, "local")
	if err := os.Mkdir(local, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(local, "preferences.json")
	var p preferences
	for _, body := range []string{"", `{"preview":"full"}`, `{"preview":"full","language":"bad"}`,
		`{"language":"en","preview":"private","preview":"full"}`, `{"language":"zh","preview":"full"}{}`} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		p.load(dir)
		if got := p.get(); got != (Preferences{"system", "private"}) {
			t.Fatal(got)
		}
	}
}

func TestConcurrentPreferences(t *testing.T) {
	s := testServer(t, t.Context())
	var wg sync.WaitGroup
	for _, change := range []Preferences{{Language: "en"}, {Preview: "private"}} {
		wg.Go(func() {
			if _, err := s.prefs.update(t.Context(), change); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.prefs.update(ctx, Preferences{Preview: "full"}); err == nil {
		t.Fatal("published a canceled preference change")
	}
	var reopened preferences
	reopened.load(filepath.Dir(filepath.Dir(s.prefs.path)))
	if s.prefs.get() != (Preferences{"en", "private"}) || reopened.get() != s.prefs.get() {
		t.Fatal("missing a preference change")
	}
}

func TestNotification(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	u := &interruptReply{make(chan string, 1), cancel}
	peer, err := node.Start(ctx, node.Config{Dir: t.TempDir(), Keys: make(testKeys), Listen: "127.0.0.1:0", NoDiscovery: true, PairUI: u})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Stop()
	if _, err := peer.CreateGroup(ctx, "Desk"); err != nil {
		t.Fatal(err)
	}
	if err := peer.OpenWindow(ctx); err != nil {
		t.Fatal(err)
	}
	s := testServer(t, ctx)
	// Deliberately use the same name on both computers.
	if err := s.n.Join(ctx, peer.Addr(), "Desk", u); err != nil {
		t.Fatal(err)
	}
	events := requestStream(t, ctx, s, "GET", "/events", Input{})
	device := nextEvent(t, events, "ready").ID
	key, err := peer.SendText(ctx, "Hello!\r\n  明天见 🪁")
	if err != nil {
		t.Fatal(err)
	}
	for {
		var e Event
		if err := events.Decode(&e); err != nil {
			t.Fatal(err)
		}
		if e.Type == "message" {
			if e != (Event{Type: "message", ID: id(key)}) {
				t.Fatal("message event should carry only the ID")
			}
			break
		}
	}
	check := func(path string, code int, want string) {
		t.Helper()
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", path, nil))
		if w.Code != code || code < 300 && strings.TrimSpace(w.Body.String()) != want {
			t.Fatalf("notification got %d %s, expected %d %s", w.Code, w.Body, code, want)
		}
	}
	path := "/notification/" + id(key) + "?device=" + device
	check(path, 200, `{"language":"system","preview":"source","source":"Desk"}`)
	preferenceRequest(t, s, `{"preview":"full"}`, 200)
	preferenceRequest(t, s, `{"language":"en"}`, 200)
	check(path, 200, `{"language":"en","preview":"full","source":"Desk","text":"Hello! 明天见 🪁"}`)
	check("/notification/"+id(key)+"?device="+id(peer.ID()), 204, "")
	check("/notification/"+strings.Repeat("0", 64)+"?device="+device, 204, "")
	check("/notification/"+strings.Repeat("A", 64)+"?device="+device, 400, "")
	check(path+"&device="+device, 400, "")
	check("/notification/"+id(key), 400, "")
	own, err := s.n.SendText(ctx, "do not notify")
	if err != nil {
		t.Fatal(err)
	}
	check("/notification/"+id(own)+"?device="+device, 204, "")
	preferenceRequest(t, s, `{"preview":"private"}`, 200)
	check(path, 200, `{"language":"en","preview":"private"}`)
	call(t, s, "DELETE", "/messages/"+id(key), Input{})
	check(path, 204, "")
}

func TestNotificationLine(t *testing.T) {
	msg := &node.Message{Item: &pb.Item{FileName: proto.String("开会\x00计划.pdf")}}
	n := notificationContent(Preferences{"zh", "full"}, "书房\u202e\n  PC", msg)
	if n.Source != "书房 PC" || n.Text != "开会 计划.pdf" {
		t.Fatalf("unexpected contents %+v", n)
	}
	n = notificationContent(Preferences{"en", "full"}, "\u202e\x00 ", msg)
	if n.Preview != "private" || n.Source != "" || n.Text != "" {
		t.Fatal("displayed an unattributed message")
	}
	for _, name := range []string{"\u200d", "\u202e\u200c ", "\u0300", strings.Repeat("\u200d", 125)} {
		if n := notificationContent(Preferences{"en", "full"}, name, msg); n.Preview != "private" || n.Source != "" || n.Text != "" {
			t.Fatal("invisible author exposed a notification")
		}
	}
	msg.Item.Text = proto.String("  \n\u200c")
	if n := notificationContent(Preferences{"en", "full"}, "Desk", msg); n.Text != "开会 计划.pdf" {
		t.Fatal("blank caption hid the file name")
	}
	msg.Item.FileName = nil
	if n := notificationContent(Preferences{"en", "full"}, "Desk", msg); n.Preview != "source" || n.Text != "" {
		t.Fatal("blank text should only show the source")
	}
	line := singleLine("👩‍💻 " + strings.Repeat("🪁", 160))
	if !utf8.ValidString(line) || !strings.HasPrefix(line, "👩‍💻 ") || !strings.HasSuffix(line, "…") || utf8.RuneCountInString(line) != 120 {
		t.Fatal("incorrect preview length or encoding")
	}
}
