package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/keystore"
	"github.com/kitehop-app/kitehop/internal/node"
)

type memoryVault struct{ sync.Map }

func (m *memoryVault) Get(name string) ([]byte, error) {
	if v, ok := m.Load(name); ok {
		return bytes.Clone(v.([]byte)), nil
	}
	return nil, keystore.ErrNotFound
}
func (m *memoryVault) Set(name string, value []byte) error {
	m.Store(name, bytes.Clone(value))
	return nil
}
func (m *memoryVault) Delete(name string) error { m.Map.Delete(name); return nil }
func (*memoryVault) IsFallback() bool           { return false }

func localConfig(t *testing.T) node.Config {
	dir := t.TempDir()
	f, err := serviceLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	return node.Config{Dir: dir, Keys: &memoryVault{}, NoDiscovery: true, Listen: "127.0.0.1:0"}
}
func bootComputer(t *testing.T, cfg node.Config, machine string) *desktopService {
	t.Helper()
	s, err := openDesktop(t.Context(), cfg, []byte(machine))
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
func localRequest(t *testing.T, s http.Handler, method, path string, body any, want int) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(b)))
	if rec.Code != want {
		t.Fatalf("%s returned %d, want %d", path, rec.Code, want)
	}
	return rec
}
func currentStatus(t *testing.T, s http.Handler) api.Status {
	t.Helper()
	var st api.Status
	if err := json.Unmarshal(localRequest(t, s, "GET", "/status", nil, 200).Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func pairComputers(t *testing.T, host, guest *desktopService, mode string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	a, b := httptest.NewServer(host), httptest.NewServer(guest)
	defer a.Close()
	defer b.Close()
	defer cancel()
	stream := func(h *httptest.Server, path string, in api.Input) *json.Decoder {
		data, _ := json.Marshal(in)
		req, err := http.NewRequestWithContext(ctx, "POST", h.URL+path, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		res, err := h.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		if res.StatusCode != 200 {
			t.Fatal(path, res.StatusCode)
		}
		return json.NewDecoder(res.Body)
	}
	event := func(d *json.Decoder, kind string) api.Event {
		t.Helper()
		var ev api.Event
		if err := d.Decode(&ev); err != nil || ev.Type != kind {
			t.Fatalf("want %s, got %s (%s) %v", kind, ev.Type, ev.Error, err)
		}
		return ev
	}
	answer := func(s *desktopService, p api.Event, reply string) {
		localRequest(t, s, "POST", "/answer", api.Input{Prompt: p.Prompt, Answer: reply}, 200)
	}
	add := stream(a, "/pair-device", api.Input{History: "new"})
	event(add, "waiting")
	join := stream(b, "/join", api.Input{Address: host.Addr()})
	event(join, "waiting")
	if mode == "foreign" {
		event(join, "error")
		return
	}
	answer(host, event(add, "digits"), event(join, "code").Code)
	answer(host, event(add, "matched"), "displayed")
	if mode == "cancel" {
		answer(guest, event(join, "confirm"), "n")
		event(join, "error")
		return
	}
	answer(guest, event(join, "confirm"), "y")
	added := event(add, "added")
	if added.Restore != (mode == "moved" || mode == "storage") || added.Error != "" {
		t.Fatal("unexpected restore request")
	}
	if mode == "storage" {
		if event(join, "error").Error != "storage" {
			t.Fatal("missing activation error")
		}
		return
	}
	event(join, "joined")
	for _, d := range []*json.Decoder{add, join} {
		if err := d.Decode(new(api.Event)); err != io.EOF {
			t.Fatal(err)
		}
	}
}

const originalHost = "test-host-original"
const movedHost = "test-host-replaced"

func TestTransferredComputer(t *testing.T) {
	host := bootComputer(t, localConfig(t), originalHost)
	localRequest(t, host, "POST", "/init", api.Input{}, 200)
	cfg := localConfig(t)
	old := bootComputer(t, cfg, originalHost)
	pairComputers(t, host, old, "ordinary")
	original := currentStatus(t, old)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	same := bootComputer(t, cfg, originalHost)
	if st := currentStatus(t, same); st.Verifying || st.ID != original.ID {
		t.Fatal("normal restart changed device")
	}
	if err := same.Close(); err != nil {
		t.Fatal(err)
	}
	moved := bootComputer(t, cfg, movedHost)
	first := currentStatus(t, moved)
	if !first.Verifying || first.ID == original.ID || first.Grouped || first.Relay || len(first.Devices) > 0 {
		t.Fatal("transferred profile was active")
	}
	for _, p := range []string{"/chats", "/history", "/messages", "/clipboard-stream", "/chats/" + moved.PrimaryID() + "/status"} {
		localRequest(t, moved, "GET", p, nil, 423)
	}
	for _, p := range []string{"/init", "/connect", "/messages", "/clipboard-copy", "/pair-device", "/verify-device"} {
		localRequest(t, moved, "POST", p, api.Input{}, 423)
	}
	other := bootComputer(t, localConfig(t), originalHost)
	localRequest(t, other, "POST", "/init", api.Input{}, 200)
	pairComputers(t, other, moved, "foreign")
	if !currentStatus(t, moved).Verifying {
		t.Fatal("a different group unlocked this computer")
	}
	pairComputers(t, host, moved, "cancel")
	if err := moved.Close(); err != nil {
		t.Fatal(err)
	}
	moved = bootComputer(t, cfg, movedHost)
	if st := currentStatus(t, moved); !st.Verifying || st.ID != first.ID {
		t.Fatal("cancellation did not preserve verification")
	}
	pairComputers(t, host, moved, "moved")
	if st := currentStatus(t, moved); st.Verifying || !st.Grouped || st.ID != first.ID {
		t.Fatal("fresh identity was not activated")
	}
	if err := moved.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := bootComputer(t, cfg, movedHost)
	if st := currentStatus(t, reopened); st.Verifying || st.ID != first.ID {
		t.Fatal("forgot verified profile after restart")
	}
	localRequest(t, reopened, "GET", "/chats", nil, 200)
}

func TestInstallationMarker(t *testing.T) {
	cfg := localConfig(t)
	path := filepath.Join(cfg.Dir, "local", "installation.json")
	if err := bootComputer(t, cfg, originalHost).Close(); err != nil {
		t.Fatal(err)
	}
	m, err := readInstallation(path, []byte(originalHost))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte(originalHost)) {
		t.Fatal("unexpected marker")
	}
	if _, err = readInstallation(path, nil); err == nil {
		t.Fatal("missing machine data accepted")
	}
	m.Active = "../invalid"
	if err = m.save(path); err != nil {
		t.Fatal(err)
	}
	if _, err = readInstallation(path, []byte(originalHost)); err == nil {
		t.Fatal("invalid profile accepted")
	}
}

func TestTransferWithoutVerifier(t *testing.T) {
	for _, grouped := range []bool{false, true} {
		cfg := localConfig(t)
		old := bootComputer(t, cfg, originalHost)
		if grouped {
			localRequest(t, old, "POST", "/init", api.Input{}, 200)
		}
		id := currentStatus(t, old).ID
		if err := old.Close(); err != nil {
			t.Fatal(err)
		}
		d := bootComputer(t, cfg, movedHost)
		got := currentStatus(t, d)
		if got.ID == id || got.Verifying != grouped || got.NoVerifier != grouped {
			t.Fatal("an unpaired copy needs a fresh identity, a lone group stays locked")
		}
		if grouped {
			localRequest(t, d, "POST", "/join", api.Input{}, 423)
			localRequest(t, d, "GET", "/history", nil, 423)
		}
	}
}

func TestUpgradeRequiresVerificationOnce(t *testing.T) {
	host := bootComputer(t, localConfig(t), originalHost)
	localRequest(t, host, "POST", "/init", api.Input{}, 200)
	cfg := localConfig(t)
	old := bootComputer(t, cfg, originalHost)
	pairComputers(t, host, old, "ordinary")
	original := currentStatus(t, old).ID
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	// Simulate a pre-marker version on the very same computer.
	path := filepath.Join(cfg.Dir, "local", "installation.json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	blocked := bootComputer(t, cfg, originalHost)
	st := currentStatus(t, blocked)
	if !st.Verifying || st.ID == original || st.NoVerifier {
		t.Fatal("upgrade reused a paired profile")
	}
	localRequest(t, blocked, "GET", "/chats", nil, 423)
	localRequest(t, blocked, "GET", "/clipboard-stream", nil, 423)
	if err := blocked.Close(); err != nil {
		t.Fatal(err)
	}
	again := bootComputer(t, cfg, originalHost)
	if next := currentStatus(t, again); !next.Verifying || next.ID != st.ID {
		t.Fatal("restart bypassed verification")
	}
	pairComputers(t, host, again, "moved")
	if err := again.Close(); err != nil {
		t.Fatal(err)
	}
	if next := currentStatus(t, bootComputer(t, cfg, originalHost)); next.Verifying || next.ID != st.ID {
		t.Fatal("repeated upgrade prompt")
	}
}

func TestNeverPairedUpgradeKeepsLocalLibrary(t *testing.T) {
	cfg := localConfig(t)
	sole := bootComputer(t, cfg, originalHost)
	localRequest(t, sole, "POST", "/init", api.Input{}, 200)
	id := currentStatus(t, sole).ID
	if err := sole.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(cfg.Dir, "local", "installation.json")); err != nil {
		t.Fatal(err)
	}
	if state := currentStatus(t, bootComputer(t, cfg, originalHost)); state.Verifying || state.ID != id {
		t.Fatal("unexpected verification")
	}
}

func TestUpgradeAfterLastPeerRemoved(t *testing.T) {
	cfg := localConfig(t)
	host := bootComputer(t, cfg, originalHost)
	localRequest(t, host, "POST", "/init", api.Input{}, 200)
	peer := bootComputer(t, localConfig(t), originalHost)
	pairComputers(t, host, peer, "ordinary")
	id := currentStatus(t, host).ID
	if _, err := host.Primary().Node().RemoveDevice(t.Context(), peer.Primary().Node().ID()); err != nil {
		t.Fatal(err)
	}
	if err := host.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(cfg.Dir, "local", "installation.json")); err != nil {
		t.Fatal(err)
	}
	if st := currentStatus(t, bootComputer(t, cfg, originalHost)); st.Verifying || st.ID != id {
		t.Fatal("unpaired owner was locked")
	}
}

func TestActivationFailureStopsUntilRestart(t *testing.T) {
	cfg := localConfig(t)
	host := bootComputer(t, localConfig(t), originalHost)
	localRequest(t, host, "POST", "/init", api.Input{}, 200)
	old := bootComputer(t, cfg, originalHost)
	pairComputers(t, host, old, "ordinary")
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	moved := bootComputer(t, cfg, movedHost)
	id := currentStatus(t, moved).ID
	moved.path = filepath.Join(t.TempDir(), "not-created", "marker")
	pairComputers(t, host, moved, "storage")
	select {
	case <-moved.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("incomplete profile kept running")
	}
	if err := moved.Close(); err != nil {
		t.Fatal(err)
	}
	if st := currentStatus(t, bootComputer(t, cfg, movedHost)); st.Verifying || st.ID != id || !st.Grouped {
		t.Fatal("durable admission did not recover")
	}
}
