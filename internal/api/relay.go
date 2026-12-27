package api

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/relay"
)

// Padded base64 for the largest PNG plus a bounded JSON envelope. The
// window proxy and the local endpoint apply the same total request limits.
const (
	MaxRelayBody   = 4*((relay.MaxPNG+2)/3) + 512
	MaxRelayAction = 256
)

type RelayPeer struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type RelayOffer struct {
	ID      string     `json:"id"`
	Peer    string     `json:"peer"`
	Name    string     `json:"name"`
	Kind    relay.Kind `json:"kind"`
	Size    int        `json:"size"`
	Expires int64      `json:"expires"`
}

type RelayList struct {
	Device  string       `json:"device"`
	Peers   []RelayPeer  `json:"peers"`
	Pending []RelayOffer `json:"pending"`
}

type RelayData struct {
	Kind relay.Kind `json:"kind"`
	Data []byte     `json:"data"`
}

func relayError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, relay.ErrInvalid):
		fail(w, "relay_invalid")
	case errors.Is(err, relay.ErrTooLarge):
		fail(w, "relay_large")
	case errors.Is(err, relay.ErrBusy):
		fail(w, "relay_busy")
	case errors.Is(err, relay.ErrUnconfirmed):
		fail(w, "relay_unconfirmed")
	case errors.Is(err, relay.ErrExpired), errors.Is(err, net.ErrClosed):
		fail(w, "relay_expired")
	default:
		fail(w, "relay_unavailable")
	}
}

// Drop replies if identity changed while collecting metadata or consuming
// an offer. All node operations are also bound before reading the body.
func (s *Server) relayCurrent(r *http.Request, device string) bool {
	if device != id(s.n.ID()) {
		return false
	}
	select {
	case <-s.n.Changed(r.Context()):
		return false
	default:
		return true
	}
}

func (s *Server) relayList(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		fail(w, "relay_invalid")
		return
	}
	list := RelayList{Device: id(s.n.ID()), Peers: []RelayPeer{}, Pending: []RelayOffer{}}
	peers, pending, err := s.n.Relay(r.Context())
	if err != nil && !errors.Is(err, home.ErrState) {
		relayError(w, err)
		return
	}
	names := make(map[node.ID]string)
	for _, d := range s.n.Devices() {
		if d.Current && d.Online && !d.Removed {
			names[d.ID] = d.Name
		}
	}
	for _, peer := range peers {
		if name, ok := names[peer]; ok {
			list.Peers = append(list.Peers, RelayPeer{id(peer), name})
		}
	}
	for _, o := range pending {
		if name, ok := names[o.Peer]; ok {
			list.Pending = append(list.Pending, RelayOffer{hex.EncodeToString(o.ID[:]), id(o.Peer), name, o.Kind, o.Size, o.Expires.UnixMilli()})
		}
	}
	if !s.relayCurrent(r, list.Device) {
		fail(w, "relay_expired")
		return
	}
	write(w, list)
}

// Require exactly one nonempty string for each named key. In particular,
// never let another peer field replace the destination a user selected.
func relayFields(src io.Reader, keys ...string) (map[string]string, bool) {
	d := json.NewDecoder(src)
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	in := make(map[string]string)
	for range keys {
		t, err := d.Token()
		key, ok := t.(string)
		if err != nil || !ok || !slices.Contains(keys, key) || in[key] != "" {
			return nil, false
		}
		var v string
		if d.Decode(&v) != nil || v == "" {
			return nil, false
		}
		in[key] = v
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') {
		return nil, false
	}
	_, err = d.Token()
	return in, err == io.EOF
}

func relayID(s string, size int) ([]byte, bool) {
	if len(s) != 2*size || strings.ToLower(s) != s {
		return nil, false
	}
	b, err := hex.DecodeString(s)
	return b, err == nil
}

func (s *Server) relayAction(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		fail(w, "relay_invalid")
		return
	}
	send := r.URL.Path == "/relay/send"
	keys := []string{"device", "id"}
	limit := int64(MaxRelayAction)
	if send {
		keys = []string{"device", "peer", "kind", "data"}
		limit = MaxRelayBody
	}
	if r.ContentLength > limit {
		fail(w, "relay_large")
		return
	}
	body := &io.LimitedReader{R: r.Body, N: limit + 1}
	in, valid := relayFields(body, keys...)
	if body.N == 0 {
		fail(w, "relay_large")
		return
	}
	device, ok := relayID(in["device"], 32)
	if !ok || !valid {
		fail(w, "relay_invalid")
		return
	}
	if !s.relayCurrent(r, in["device"]) {
		fail(w, "relay_expired")
		return
	}
	if !slices.ContainsFunc(s.n.Devices(), func(d link.Device) bool {
		return d.ID == node.ID(device) && d.Current && !d.Removed
	}) {
		fail(w, "relay_unavailable")
		return
	}
	if send {
		if err := s.sendRelay(r, in); err != nil {
			relayError(w, err)
			return
		}
		write(w, Result{})
		return
	}
	b, ok := relayID(in["id"], 16)
	if !ok {
		fail(w, "relay_invalid")
		return
	}
	if r.URL.Path == "/relay/dismiss" {
		if err := s.n.DismissRelay(r.Context(), [16]byte(b)); err != nil {
			relayError(w, err)
			return
		}
		write(w, Result{})
		return
	}
	p, err := s.n.TakeRelay(r.Context(), [16]byte(b))
	if err != nil {
		relayError(w, err)
		return
	}
	if !s.relayCurrent(r, in["device"]) {
		fail(w, "relay_expired")
		return
	}
	write(w, RelayData{p.Kind, p.Data})
}

func (s *Server) sendRelay(r *http.Request, in map[string]string) error {
	peer, ok := relayID(in["peer"], 32)
	kind := relay.Kind(in["kind"])
	if !ok || kind != relay.Text && kind != relay.PNG {
		return relay.ErrInvalid
	}
	limit := relay.MaxPNG
	if kind == relay.Text {
		limit = relay.MaxText
	}
	raw := in["data"]
	if len(raw) > base64.StdEncoding.EncodedLen(limit) {
		return relay.ErrTooLarge
	}
	data, err := base64.StdEncoding.Strict().DecodeString(raw)
	if err != nil || strings.ContainsAny(raw, "\r\n") {
		return relay.ErrInvalid
	}
	return s.n.SendRelay(r.Context(), node.ID(peer), kind, data)
}
