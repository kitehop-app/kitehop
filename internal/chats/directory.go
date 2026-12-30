package chats

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/wire"
)

type offerSource struct {
	Peer, Binding, Sender string
}

func deviceString(id node.ID) string { return hex.EncodeToString(id[:]) }
func validDevice(id string) bool     { return len(id) == 64 && strings.Trim(id, "0123456789abcdef") == "" }
func validIcon(s string) bool {
	switch s {
	case "home", "briefcase", "school", "chat", "star", "heart", "folder", "travel", "camera", "game", "music", "coffee", "book", "rocket":
		return true
	}
	return false
}

func (s *Server) Primary() *api.Server { return s.primary }
func (s *Server) PrimaryID() string    { s.mu.Lock(); defer s.mu.Unlock(); return s.catalog.Entries[0].ID }

func (s *Server) labels(c location, app *api.Server) api.Labels {
	primary := deviceString(s.primary.DeviceID())
	l := api.Labels{Aliases: s.catalog.Entries[0].Aliases, Devices: map[string]string{deviceString(app.DeviceID()): primary}}
	if app == s.primary {
		for _, p := range app.Node().Devices() {
			key := deviceString(p.ID)
			l.Devices[key] = key
		}
	} else if c.Owner == primary {
		maps.Copy(l.Devices, c.Peers)
		l.Devices[deviceString(app.DeviceID())] = primary
	}
	return l
}

func (s *Server) Directory(ctx context.Context, withChanges bool) (List, string) {
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		return List{}, "busy"
	}
	var list List
	var apps []*api.Server
	var labels []api.Labels
	for _, c := range s.catalog.Entries {
		app := s.active[c.ID].app
		apps = append(apps, app)
		labels = append(labels, s.labels(c, app))
		list.Chats = append(list.Chats, s.describe(c))
	}
	s.mu.Unlock()
	// No disk reads under the catalog mutex. Never reuse an excerpt after
	// that slot switched to a different local signing identity.
	for i, app := range apps {
		row := &list.Chats[i]
		if withChanges {
			row.Revision = app.Revision()
		}
		if !row.Grouped {
			continue
		}
		row.LastMessage = app.Latest(ctx)
		if row.Device != deviceString(app.DeviceID()) {
			return List{}, "busy"
		}
		if row.LastMessage != nil {
			for _, d := range app.Node().Devices() {
				if deviceString(d.ID) != row.LastMessage.Author {
					continue
				}
				row.AuthorName = d.Name
				if a := labels[i].Aliases[labels[i].Devices[row.LastMessage.Author]]; a != "" {
					row.AuthorName = a
				}
			}
		}
	}
	return list, ""
}

type change struct {
	name, icon, device string
	devices            []string
	join, hidden       bool
}

func readChange(r io.Reader, op string) (change, string) {
	var in change
	d := json.NewDecoder(r)
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return in, "input"
	}
	seen := map[string]bool{}
	for d.More() {
		key, err := d.Token()
		k, _ := key.(string)
		if err != nil || seen[k] {
			return in, "input"
		}
		seen[k] = true
		v, err := d.Token()
		if err != nil {
			return in, "input"
		}
		value, str := v.(string)
		switch {
		case k == "name" && (op == "/chats" || op == "/alias" || op == "/name") && str:
			in.name = strings.TrimSpace(value)
		case k == "icon" && (op == "/chats" || op == "/name") && str && validIcon(value):
			in.icon = value
		case k == "device" && (op == "/alias" || op == "/visibility" || isDeparture(op)) && str && validDevice(value):
			in.device = value
		case k == "hidden" && op == "/visibility", k == "join" && op == "/chats":
			b, ok := v.(bool)
			if !ok {
				return in, "input"
			}
			if k == "hidden" {
				in.hidden = b
			} else {
				in.join = b
			}
		case k == "devices" && (op == "/chats" || op == "/invite") && v == json.Delim('['):
			for d.More() {
				var id string
				if len(in.devices) >= wire.MaxDevices || d.Decode(&id) != nil || !validDevice(id) || slices.Contains(in.devices, id) {
					return in, "input"
				}
				in.devices = append(in.devices, id)
			}
			if end, err := d.Token(); err != nil || end != json.Delim(']') {
				return in, "input"
			}
		default:
			return in, "input"
		}
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return in, "input"
	}
	if isDeparture(op) || op == "/visibility" {
		if in.device == "" || op == "/visibility" && !seen["hidden"] {
			return in, "input"
		}
		return in, ""
	}
	if in.join && seen["devices"] || op == "/alias" && (in.device == "" || !seen["name"]) || op == "/invite" && len(in.devices) == 0 {
		return in, "input"
	}
	if op != "/invite" && !(op == "/alias" && in.name == "") && !validName(in.name) {
		return in, "name"
	}
	return in, ""
}

func (s *Server) validTargets(ids []string) bool {
	if len(ids) == 0 {
		return true
	}
	self := s.primary.DeviceID()
	live := map[string]bool{}
	for _, d := range s.primary.Node().Devices() {
		if d.Current && !d.Removed {
			live[deviceString(d.ID)] = true
		}
	}
	if !live[deviceString(self)] {
		return false
	}
	for _, id := range ids {
		if !live[id] || id == deviceString(self) {
			return false
		}
	}
	return true
}

func (s *Server) modify(ctx context.Context, i int, op string, in change) (any, string) {
	c := s.catalog.Entries[i]
	switch op {
	case "/visibility":
		// Only change the directory entry. The archived service stays read-only.
		if i == 0 || !c.Dissolved {
			return nil, "forbidden"
		}
		if deviceString(s.active[c.ID].app.DeviceID()) != in.device {
			return nil, "expired"
		}
		if c.Hidden == in.hidden {
			return api.Result{}, ""
		}
		c.Hidden = in.hidden
	case "/alias":
		if i != 0 || in.device != deviceString(s.primary.DeviceID()) && !s.validTargets([]string{in.device}) {
			return nil, "input"
		}
		c.Aliases = maps.Clone(c.Aliases)
		if c.Aliases == nil {
			c.Aliases = map[string]string{}
		}
		if in.name == "" {
			delete(c.Aliases, in.device)
		} else {
			c.Aliases[in.device] = in.name
		}
	case "/invite":
		if i == 0 || c.Incoming != nil || !s.validTargets(in.devices) {
			return nil, "input"
		}
		chat := s.describe(c)
		if !chat.Grouped || !current(s.active[c.ID].app.Node(), chat.Device) {
			return nil, "ungrouped"
		}
		primary := deviceString(s.primary.DeviceID())
		if c.Owner != "" && c.Owner != primary {
			return nil, "expired"
		}
		c.Owner = primary
		// describe excludes revoked invitations immediately, even before
		// the next catalog cleanup. Only live invitations are idempotent.
		c.Invites = pendingInvites(c, primary, chat.Device, s.primary.Node().Devices(), s.active[c.ID].app.Node().Devices())
		for _, id := range in.devices {
			if slices.Contains(chat.PendingDevices, id) || slices.Contains(chat.Members, id) {
				continue
			}
			c = s.releaseRestorePin(c, id, false)
			for member, mapped := range c.Peers {
				if mapped == id && !current(s.active[c.ID].app.Node(), member) {
					return nil, "device"
				}
			}
			c.Invites = append(c.Invites, id)
		}
	case "/name":
		c.Name = in.name
		if in.icon != "" {
			c.Icon = in.icon
		}
	default:
		return nil, "not_found"
	}
	out, err := s.update(ctx, i, c)
	if err != nil {
		return nil, "storage"
	}
	if op == "/visibility" {
		return api.Result{}, ""
	}
	if op == "/alias" {
		s.mu.Lock()
		s.notify("devices", nil)
		s.mu.Unlock()
		return api.Result{}, ""
	}
	return out, ""
}
