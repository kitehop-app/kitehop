package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/kitehop-app/kitehop/internal/clipboard"
	"github.com/kitehop-app/kitehop/internal/relay"
)

type untouchedBoard struct{}

func (untouchedBoard) Version() (uint64, error)                         { return 0, relay.ErrUnavailable }
func (untouchedBoard) Read(uint64) (relay.Kind, []byte, error)          { panic("unexpected read") }
func (untouchedBoard) Write(uint64, relay.Kind, []byte) (uint64, error) { panic("unexpected write") }

func TestClipboardSwitch(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "local"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	factory := func() clipboard.Board { return untouchedBoard{} }
	ctrl := clipboard.New(ctx, dir, LocalTransport(dir), factory)
	start := func(c *clipboard.Controller) *Server {
		s, err := StartDesktop(ctx, dir, fstest.MapFS{"index.html": {}}, nil, nil, c, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	s := start(ctrl)
	auth := login(t, s)
	path := "/api/clipboard"
	check := func(s *Server, a *credentials, available, on bool) {
		resp := perform(t, request(t, s, "GET", path, "", a), 200)
		var st map[string]bool
		if json.NewDecoder(resp.Body).Decode(&st) != nil || len(st) != 3 || st["available"] != available || st["enabled"] != on {
			t.Fatal(st)
		}
	}
	check(s, auth, true, false)
	perform(t, request(t, s, "POST", path, `{"enabled":true}`, nil), 403)
	for _, in := range []string{"{}", `{"enabled":null}`, `{"enabled":1}`, `{"Enabled":true}`, `{"enabled":false,"enabled":true}`, `{"enabled":true}{}`} {
		perform(t, request(t, s, "POST", path, in, auth), 400)
	}
	for _, p := range []string{"clipboard-stream", "clipboard-copy", "chats/" + strings.Repeat("f", 32) + "/clipboard", "clipboard?enabled=true"} {
		for _, m := range []string{"GET", "POST"} {
			perform(t, request(t, s, m, "/api/"+p, "", auth), 404)
		}
	}
	check(s, auth, true, false)
	perform(t, request(t, s, "POST", path, `{"enabled":true}`, auth), 200)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = start(ctrl)
	auth = login(t, s)
	check(s, auth, true, true)
	other := start(nil)
	a := login(t, other)
	check(other, a, false, false)
	perform(t, request(t, other, "POST", path, `{"enabled":false}`, a), http.StatusServiceUnavailable)
	check(s, auth, true, true)
	perform(t, request(t, s, "POST", path, `{"enabled":false}`, auth), 200)
	check(s, auth, true, false)
	if _, err := os.Stat(filepath.Join(dir, "local", "clipboard-enabled")); !os.IsNotExist(err) {
		t.Fatal("retained opt-in")
	}
}
