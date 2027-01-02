// Package api exposes one device over local HTTP. Requests and replies use JSON;
// message, event and pairing streams use one JSON object per line.
package api

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"unicode"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/relay"
	"github.com/kitehop-app/kitehop/internal/wire"
)

type Server struct {
	scopedHistory     bool
	mux               http.ServeMux
	n                 *node.Node
	version, hostname string
	fallback          bool
	done              <-chan struct{}
	stop              func()
	events            events
	clipboard         *relay.Exchange
	prefs             *preferences
	old               oldUI
	answers           sync.Map // one-use prompt ID -> chan string
	joining           sync.Mutex
}

func Start(ctx context.Context, cfg node.Config, version string) (*Server, error) {
	return StartShared(ctx, cfg, version, nil)
}

// StartShared starts an independent device sharing only installation settings.
func StartShared(ctx context.Context, cfg node.Config, version string, primary *Server) (*Server, error) {
	dir, err := home.DataDir(cfg.Dir)
	if err != nil {
		return nil, err
	}
	cfg.Dir = dir
	// Pairing callbacks can outlive an HTTP request. Signal shutdown before
	// waiting for the node, which itself waits for those callbacks.
	ctx, stop := context.WithCancel(ctx)
	s := &Server{scopedHistory: cfg.Chats != nil, version: version, done: ctx.Done(), stop: stop}
	s.hostname, _ = os.Hostname()
	if record.CheckDeviceName(s.hostname) != nil {
		s.hostname = "KiteHop"
	}
	s.fallback = cfg.Keys != nil && cfg.Keys.IsFallback()
	cfg.PairUI = &s.old
	if primary == nil {
		s.clipboard = new(relay.Exchange)
		s.mux.HandleFunc("GET /clipboard-stream", s.streamClipboard)
		s.mux.HandleFunc("POST /clipboard-copy", s.copyClipboard)
	} else {
		s.clipboard = primary.clipboard
	}
	cfg.Clipboard = s.clipboard
	n, err := node.Start(ctx, cfg)
	if err != nil {
		stop()
		return nil, err
	}
	s.n = n
	if primary == nil {
		s.prefs = &preferences{}
		s.prefs.load(dir)
	} else {
		s.prefs = primary.prefs
	}
	s.events.start(n, s.stop)
	s.mux.HandleFunc("GET /status", s.status)
	s.mux.HandleFunc("GET /preferences", s.getPreferences)
	s.mux.HandleFunc("POST /preferences", s.setPreferences)
	s.mux.HandleFunc("GET /notification/{id}", s.notification)
	s.mux.HandleFunc("POST /init", s.initGroup)
	s.mux.HandleFunc("POST /connect", s.connect)
	s.mux.HandleFunc("POST /add", s.add)
	if s.scopedHistory {
		s.mux.HandleFunc("POST /pair-device", s.add)
	}
	s.mux.HandleFunc("POST /join", s.join)
	s.mux.HandleFunc("POST /rejoin", s.rejoin)
	s.mux.HandleFunc("POST /rejoin/abandon", s.abandonRejoin)
	s.mux.HandleFunc("POST /answer", s.answer)
	s.mux.HandleFunc("GET /archives", s.archives)
	s.mux.HandleFunc("GET /relay", s.relayList)
	s.mux.HandleFunc("POST /relay/send", s.relayAction)
	s.mux.HandleFunc("POST /relay/take", s.relayAction)
	s.mux.HandleFunc("POST /relay/dismiss", s.relayAction)
	s.mux.HandleFunc("GET /files", s.files)
	s.mux.HandleFunc("POST /files", s.upload)
	s.mux.HandleFunc("GET /files/{id}/content", s.content)
	s.mux.HandleFunc("POST /files/{id}/fetch", s.fileAction)
	s.mux.HandleFunc("POST /files/{id}/clear", s.fileAction)
	s.mux.HandleFunc("GET /history", s.page)
	s.mux.HandleFunc("GET /messages", s.messages)
	s.mux.HandleFunc("POST /messages", s.send)
	s.mux.HandleFunc("DELETE /messages/{id}", s.delete)
	s.mux.HandleFunc("DELETE /devices/{id}", s.remove)
	s.mux.HandleFunc("GET /events", s.watch)
	s.mux.HandleFunc("POST /stop", func(w http.ResponseWriter, r *http.Request) {
		write(w, Result{})
		s.stop()
	})
	return s, nil
}

func (s *Server) Done() <-chan struct{} { return s.done }
func (s *Server) Addr() string          { return s.n.Addr() }
func (s *Server) Close() error {
	s.stop()
	return s.n.Stop()
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	// Bind before reading a potentially slow request body. A request that
	// started under a retired identity cannot use its replacement.
	s.mux.ServeHTTP(w, r.WithContext(s.n.Bind(r.Context())))
}

type Device struct {
	OriginalName string `json:"original_name,omitempty"`
	PrimaryID    string `json:"primary_id,omitempty"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	Online       bool   `json:"online"`
	Current      bool   `json:"current"`
	Removed      bool   `json:"removed"`
}

type Status struct {
	Verifying     bool        `json:"verifying,omitempty"`
	NoVerifier    bool        `json:"noVerifier,omitempty"`
	Relay         bool        `json:"relay"`
	Previews      bool        `json:"previews"`
	Attachments   bool        `json:"attachments"`
	Preferences   Preferences `json:"preferences"`
	Version       string      `json:"version"`
	ID            string      `json:"id"`
	Name          string      `json:"name"`
	Address       string      `json:"address"`
	Grouped       bool        `json:"grouped"`
	Pending       bool        `json:"pending"`
	Removed       bool        `json:"removed"`
	RejoinPending bool        `json:"rejoin_pending"`
	RejoinToken   string      `json:"rejoin_token,omitempty"`
	Fallback      bool        `json:"fallback"`
	Devices       []Device    `json:"devices"`
	Saved         []string    `json:"saved"`
	Offline       bool        `json:"offline"`
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	_, grouped := s.n.Group()
	_, pending := s.n.Pending()
	st := Status{Relay: true, Previews: true, Attachments: true, Preferences: s.prefs.get(), Version: s.version, ID: id(s.n.ID()), Name: s.hostname, Address: s.n.Addr(), Grouped: grouped,
		Pending: pending, Fallback: s.fallback, Saved: s.n.SavedAddresses(), Devices: []Device{}}
	if st.Saved == nil {
		st.Saved = []string{}
	}
	labels, labeled := r.Context().Value(labelsKey{}).(Labels)
	if labeled && !grouped {
		dev := Device{ID: st.ID, Name: st.Name, Online: true, Current: true}
		labels.apply(&dev)
		st.Name = dev.Name
		st.Devices = append(st.Devices, dev)
	}
	for _, d := range s.n.Devices() {
		dev := Device{ID: id(d.ID), Name: d.Name, Online: d.Online, Current: d.Current, Removed: d.Removed}
		labels.apply(&dev)
		if dev.ID == st.ID {
			st.Name = dev.Name
			st.Removed = d.Removed
			dev.Online = true
		}
		st.Devices = append(st.Devices, dev)
	}
	st.Offline = s.events.offline()
	// While the old runtime drains, Devices has no snapshot. Never report
	// this transient state as an empty device list or fresh authorization.
	if grouped && len(st.Devices) == 0 {
		fail(w, "busy")
		return
	}
	if st.Removed {
		st.RejoinToken = s.n.RejoinToken()
		st.RejoinPending = s.n.RejoinPending()
		if st.RejoinToken == "" || st.RejoinToken != s.n.RejoinToken() {
			fail(w, "busy")
			return
		}
	}
	select {
	case <-s.n.Changed(r.Context()):
		fail(w, "busy")
		return
	default:
	}
	write(w, st)
}

func id(v node.ID) string { return hex.EncodeToString(v[:]) }

type Input struct {
	History string `json:"history,omitempty"`
	Name    string `json:"name,omitempty"`
	Address string `json:"address,omitempty"`
	Text    string `json:"text,omitempty"`
	Prompt  string `json:"prompt,omitempty"`
	Answer  string `json:"answer,omitempty"`
}

type Result struct {
	ID      string `json:"id,omitempty"`
	Error   string `json:"error,omitempty"`
	Cleanup bool   `json:"cleanup,omitempty"`
}

func read(w http.ResponseWriter, r *http.Request, in *Input) bool {
	// Each byte of text can expand to a six-byte JSON escape.
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 6*record.MaxTextSize+4096))
	dec.DisallowUnknownFields()
	if dec.Decode(in) != nil || dec.Decode(new(any)) != io.EOF {
		fail(w, "input")
		return false
	}
	return true
}

func write(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
func fail(w http.ResponseWriter, code string) {
	status := http.StatusBadRequest
	switch code {
	case "storage":
		status = http.StatusInternalServerError
	case "relay_large":
		status = http.StatusRequestEntityTooLarge
	case "relay_unconfirmed":
		status = http.StatusGatewayTimeout
	case "relay_busy", "relay_expired", "relay_unavailable":
		status = http.StatusConflict
	case "not_found":
		status = http.StatusNotFound
	case "busy", "ambiguous", "grouped", "ungrouped", "pending", "expired", "rejoin_state", "rejoin_pending":
		status = http.StatusConflict
	}
	w.WriteHeader(status)
	write(w, Result{Error: code})
}

func problem(err error) string {
	switch {
	case errors.Is(err, home.ErrBusy), errors.Is(err, wire.Busy):
		return "busy"
	case errors.Is(err, home.ErrState):
		return "ungrouped"
	case errors.Is(err, wire.Membership):
		return "membership"
	case errors.Is(err, wire.Limit):
		return "limit"
	default:
		return "storage"
	}
}

func (s *Server) initGroup(w http.ResponseWriter, r *http.Request) {
	if !s.joining.TryLock() {
		fail(w, "busy")
		return
	}
	defer s.joining.Unlock()
	var in Input
	if !read(w, r, &in) {
		return
	}
	if in.Name == "" {
		in.Name = s.hostname
	}
	if record.CheckDeviceName(in.Name) != nil || strings.TrimSpace(in.Name) == "" {
		fail(w, "name")
		return
	}
	if _, pending := s.n.Pending(); pending {
		fail(w, "pending")
		return
	}
	if _, err := s.n.CreateGroup(r.Context(), in.Name); err != nil {
		if errors.Is(err, home.ErrState) {
			fail(w, "grouped")
		} else {
			fail(w, problem(err))
		}
		return
	}
	write(w, Result{ID: id(s.n.ID())})
}

func validAddress(addr string) bool {
	_, err := link.Address(addr)
	return err == nil && len(addr) <= 512 && !strings.ContainsAny(addr, "/\\?#@") &&
		strings.IndexFunc(addr, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

func (s *Server) connect(w http.ResponseWriter, r *http.Request) {
	var in Input
	if !read(w, r, &in) {
		return
	}
	if !validAddress(in.Address) {
		fail(w, "address")
		return
	}
	if err := s.n.Connect(r.Context(), in.Address); err != nil {
		fail(w, problem(err))
		return
	}
	s.events.notify(Event{Type: "addresses"})
	write(w, Result{})
}

func (s *Server) remove(w http.ResponseWriter, r *http.Request) {
	// Require the full ID that the client showed for confirmation, never
	// resolve a possibly changed device name after the user confirmed.
	b, err := hex.DecodeString(r.PathValue("id"))
	if err != nil || len(b) != 32 {
		fail(w, "input")
		return
	}
	v, err := s.n.RemoveDevice(r.Context(), node.ID(b))
	if err != nil {
		fail(w, problem(err))
		return
	}
	write(w, Result{ID: id(v)})
}
