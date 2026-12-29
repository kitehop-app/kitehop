package chats

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"slices"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/link"
)

type restoreChoice struct {
	Device, Replacement, Previous string
	Chats                         []string
	Dismiss, Stop                 bool
}

// Require an explicit (possibly empty) chat list. Reject duplicate or unknown
// keys rather than allowing a second device or selection to override the first.
func readChoice(r io.Reader) (restoreChoice, bool) {
	var in restoreChoice
	d := json.NewDecoder(r)
	if v, err := d.Token(); err != nil || v != json.Delim('{') {
		return in, false
	}
	seen := map[string]bool{}
	for d.More() {
		t, err := d.Token()
		k, ok := t.(string)
		if err != nil || !ok || seen[k] {
			return in, false
		}
		seen[k] = true
		switch k {
		case "device", "replacement", "previous":
			var id string
			if d.Decode(&id) != nil || !validDevice(id) {
				return in, false
			}
			switch k {
			case "device":
				in.Device = id
			case "replacement":
				in.Replacement = id
			case "previous":
				in.Previous = id
			}
		case "dismiss", "stop":
			var yes bool
			if d.Decode(&yes) != nil || !yes {
				return in, false
			}
			if k == "dismiss" {
				in.Dismiss = true
			} else {
				in.Stop = true
			}
		case "chats":
			if d.Decode(&in.Chats) != nil || in.Chats == nil || len(in.Chats) > 63 {
				return in, false
			}
			slices.Sort(in.Chats)
			for i, id := range in.Chats {
				if !validID(id) || i > 0 && id == in.Chats[i-1] {
					return in, false
				}
			}
		default:
			return in, false
		}
	}
	if v, err := d.Token(); err != nil || v != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return in, false
	}
	if !seen["device"] || !seen["replacement"] {
		return in, false
	}
	switch {
	case in.Dismiss:
		return in, !in.Stop && !seen["previous"] && !seen["chats"]
	case in.Stop:
		return in, seen["previous"] && !seen["chats"]
	default:
		return in, seen["previous"] && seen["chats"]
	}
}

type restoreChat struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	State  string `json:"state,omitempty"`
	Reason string `json:"reason,omitempty"`
}
type restoreOption struct {
	Device string        `json:"device"`
	Chats  []restoreChat `json:"chats"`
}
type restoreRequest struct {
	Replacement string          `json:"replacement"`
	Previous    string          `json:"previous,omitempty"`
	State       string          `json:"state"`
	Reason      string          `json:"reason,omitempty"`
	Options     []restoreOption `json:"options"`
	Chats       []restoreChat   `json:"chats"`
}
type restoreResponse struct {
	Requests []restoreRequest `json:"requests"`
}

func (s *Server) canReplace(previous, peer string, devices []link.Device) bool {
	if previous == peer || previous == deviceString(s.primary.DeviceID()) {
		return false
	}
	d := deviceByID(devices, previous)
	if !d.Current || d.Removed || d.Online {
		return false
	}
	for other, p := range s.catalog.Restores {
		if !p.Complete && p.Previous != "" && s.ownsRestore(p) && (other == previous || p.Previous == previous || p.Previous == peer) {
			return false
		}
	}
	return true
}

func (s *Server) restoreList() restoreResponse {
	result := restoreResponse{Requests: []restoreRequest{}}
	if len(s.catalog.Restores) == 0 {
		return result
	}
	primary := s.primary.Node().Devices()
	for _, peer := range slices.Sorted(maps.Keys(s.catalog.Restores)) {
		p := s.catalog.Restores[peer]
		if !s.ownsRestore(p) {
			continue
		}
		r := restoreRequest{Replacement: peer, Previous: p.Previous, Options: []restoreOption{}, Chats: []restoreChat{}}
		r.Reason = primaryCheck(p, peer, primary)
		switch {
		case p.Complete:
			r.State, r.Reason = "complete", ""
		case p.Previous == "":
			r.State = "choose"
			if r.Reason == "" {
				for _, d := range primary {
					id := deviceString(d.ID)
					if !s.canReplace(id, peer, primary) {
						continue
					}
					choice := restoreOption{Device: id, Chats: []restoreChat{}}
					for _, c := range s.catalog.Entries[1:] {
						if slot, ok := s.eligibleRestore(c, p.Owner, id, peer); ok {
							choice.Chats = append(choice.Chats, restoreChat{ID: c.ID, Name: slot.Name})
						}
					}
					r.Options = append(r.Options, choice)
				}
			}
		default:
			r.State = "waiting"
			if r.Reason != "" && r.Reason != newOffline {
				r.State = "attention"
			}
			if s.restoreFailed[peer] {
				r.State, r.Reason = "attention", "storage"
			}
		}
		for _, id := range slices.Sorted(maps.Keys(p.Chats)) {
			slot := p.Chats[id]
			row := restoreChat{ID: id, Name: slot.Name}
			if p.Complete {
				row.State = "complete"
			} else if i := s.restoreIndex(id); i > 0 {
				row.State, row.Reason = slotState(s.catalog.Entries[i], s.active[id].app, p, peer, slot)
			} else {
				row.State, row.Reason = "attention", unavailableChat
			}
			if row.State == "attention" && r.State != "attention" {
				r.State, r.Reason = "attention", row.Reason
			}
			r.Chats = append(r.Chats, row)
		}
		result.Requests = append(result.Requests, r)
	}
	return result
}

func (s *Server) restore(w http.ResponseWriter, r *http.Request, id string) (any, string) {
	var in restoreChoice
	switch r.Method {
	case "POST":
		var ok bool
		if in, ok = readChoice(http.MaxBytesReader(w, r.Body, 32<<10)); !ok {
			return nil, "input"
		}
	case "GET":
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.ctx.Err() != nil {
			return nil, "busy"
		}
		if id != s.catalog.Entries[0].ID {
			return nil, "not_found"
		}
		return s.restoreList(), ""
	default:
		return nil, "not_found"
	}
	if !s.beginEdit(r.Context(), true) {
		return nil, "busy"
	}
	defer s.endEdit(true)
	if s.ctx.Err() != nil || r.Context().Err() != nil {
		return nil, "busy"
	}
	if id != s.catalog.Entries[0].ID {
		return nil, "not_found"
	}
	p, ok := s.catalog.Restores[in.Replacement]
	if !ok || !s.ownsRestore(p) || in.Device != p.Owner {
		return nil, "expired"
	}
	if in.Stop {
		if p.Previous != in.Previous || p.Complete {
			return nil, "expired"
		}
		p = restoration{}
	} else if in.Dismiss {
		if p.Previous != "" && !p.Complete {
			return nil, "busy"
		}
		p = restoration{}
	} else if p.Previous != "" {
		if p.Previous != in.Previous || !slices.Equal(in.Chats, slices.Sorted(maps.Keys(p.Chats))) {
			return nil, "expired"
		}
		return api.Result{}, ""
	} else {
		devices := s.primary.Node().Devices()
		if !s.canReplace(in.Previous, in.Replacement, devices) || primaryCheck(p, in.Replacement, devices) != "" {
			return nil, "device"
		}
		p.Previous, p.Chats = in.Previous, map[string]restoreSlot{}
		for _, chat := range in.Chats {
			i := s.restoreIndex(chat)
			if i < 1 {
				return nil, "expired"
			}
			slot, ok := s.eligibleRestore(s.catalog.Entries[i], p.Owner, p.Previous, in.Replacement)
			if !ok {
				return nil, "expired"
			}
			p.Chats[chat] = slot
		}
	}
	if err := s.saveRestore(r.Context(), in.Replacement, p); err != nil {
		return nil, "storage"
	}
	return api.Result{}, ""
}
