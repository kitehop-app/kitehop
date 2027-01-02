package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/chats"
	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/members"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/pair"
	"github.com/kitehop-app/kitehop/internal/record"
)

var errInstallation = errors.New("cannot verify the local installation")

// The marker travels with the data. Its host comparison is local only. A
// computer name, network change or new OS version does not constitute a move.
type installation struct {
	Salt    string
	Host    string
	Active  string
	Target  string
	Staging string
	Verify  bool
}

func fingerprint(salt string, machine []byte) string {
	sum := sha256.Sum256(append([]byte("KiteHop/"+salt+"/"), bytes.TrimSpace(machine)...))
	return hex.EncodeToString(sum[:])
}

func validPart(value string) bool {
	b, err := hex.DecodeString(value)
	return err == nil && len(b) == 32 && hex.EncodeToString(b) == value
}

func (m installation) save(path string) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".installation-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err = json.NewEncoder(tmp).Encode(m); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

func readInstallation(path string, machine []byte) (installation, error) {
	var m installation
	if len(bytes.TrimSpace(machine)) < 16 {
		return m, errInstallation
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if _, e := os.Lstat(filepath.Join(filepath.Dir(path), "installations")); !errors.Is(e, os.ErrNotExist) {
			return m, errInstallation
		}
		m.Salt = rand.Text()
		// Leave the marker absent until the old membership has been checked.
		// A crash opening the store must not authorize the next launch.
		return m, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 2048 {
		return m, errInstallation
	}
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &m) != nil || len(m.Salt) < 20 || !validPart(m.Host) ||
		m.Active != "" && !validPart(m.Active) || m.Staging != "" && (!validPart(m.Staging) || m.Staging == m.Active) ||
		(m.Staging == "") != (m.Target == "") || m.Target != "" && !validPart(m.Target) {
		return m, errInstallation
	}
	return m, nil
}

func freshProfile() string {
	var next [32]byte
	rand.Read(next[:])
	return hex.EncodeToString(next[:])
}

func profile(dir, id string) string {
	if id == "" {
		return dir
	}
	return filepath.Join(dir, "local", "installations", id)
}

type verification struct {
	group  home.Group
	peers  members.Set
	paired bool
}

// Read the original membership without starting a listener, sync, automatic
// downloads, secondary groups or clipboard on the copied identity.
func previousGroup(ctx context.Context, cfg node.Config) (*verification, error) {
	slot, h, err := home.OpenExistingSlot(ctx, cfg.Dir, cfg.Keys)
	if err != nil {
		return nil, err
	}
	defer slot.Close()
	defer h.Close()
	group, ok := h.Group()
	if !ok {
		if _, pending := h.Pending(); pending {
			return nil, errInstallation
		}
		return nil, nil
	}
	rows, err := h.Config().Store.Devices(ctx)
	if err != nil {
		return nil, err
	}
	set, err := link.StoredDevices(group.ID, group.RootID, rows)
	if err != nil {
		return nil, err
	}
	// Offline devices remain members. Only a sole, still-current owner
	// has an unpaired library, even if past devices have been removed.
	selfCurrent := set.Members.Current[h.Key().ID()]
	delete(set.Members.Current, h.Key().ID())
	return &verification{group, set.Members.Current, !selfCurrent || len(set.Members.Current) > 0}, nil
}

type desktopService struct {
	*chats.Server
	path      string
	mu        sync.Mutex
	state     installation
	verifying *verification
}

func openDesktop(ctx context.Context, cfg node.Config, machine []byte) (*desktopService, error) {
	path := filepath.Join(cfg.Dir, "local", "installation.json")
	m, err := readInstallation(path, machine)
	if err != nil {
		return nil, err
	}
	host := fingerprint(m.Salt, machine)
	root := cfg.Dir
	cfg.Dir = profile(root, m.Active)
	var gate *verification
	if m.Host == "" {
		// Upgrades have no reliable record of the original computer. Only
		// a new installation or an unpaired library may bind directly.
		for _, db := range []string{"store.db", filepath.Join("recovery", "store.db")} {
			_, statErr := os.Lstat(filepath.Join(root, "local", db))
			if errors.Is(statErr, os.ErrNotExist) {
				continue
			}
			if statErr != nil {
				return nil, statErr
			}
			gate, err = previousGroup(ctx, cfg)
			if err != nil {
				return nil, err
			}
			m.Verify = gate != nil && gate.paired
			if !m.Verify {
				gate = nil
			}
			break
		}
		m.Host = host
		if err = m.save(path); err != nil {
			return nil, err
		}
	}
	if m.Host != host || m.Verify || m.Staging != "" {
		if gate == nil {
			gate, err = previousGroup(ctx, cfg)
			if err != nil {
				return nil, err
			}
		}
		if gate == nil {
			// No previous membership exists to authenticate a move.
			if m.Verify || m.Staging != "" {
				return nil, errInstallation
			}
			// Even an unpaired profile already owns a device identity.
			m.Host, m.Active = host, freshProfile()
			cfg.Dir = profile(root, m.Active)
			if err = m.save(path); err != nil {
				return nil, err
			}
		} else {
			if m.Target != host {
				m.Staging = freshProfile()
				m.Target = host
				if err = m.save(path); err != nil {
					return nil, err
				}
			}
			cfg.Dir = profile(root, m.Staging)
		}
	}
	s, err := chats.Start(ctx, cfg, version)
	if err != nil {
		return nil, err
	}
	d := &desktopService{Server: s, path: path, state: m, verifying: gate}
	if gate != nil {
		n := s.Primary().Node()
		if p, ok := n.Pending(); ok && (!gate.peers[p.OldID] || !p.Restore ||
			p.Context != record.PairContext(gate.group.ID, gate.group.RootID)) {
			s.Close()
			return nil, errInstallation
		}
		if err = d.promote(); err != nil {
			s.Close()
			return nil, err
		}
	}
	return d, nil
}

// Commit only after the existing pairing protocol has durably accepted a
// fresh identity. A restart can finish this step after a lost reply.
func (d *desktopService) promote() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.verifying == nil {
		return nil
	}
	n := d.Primary().Node()
	group, ok := n.Group()
	if !ok {
		return nil
	}
	if group != d.verifying.group || !d.verifying.peers[n.AdmittedBy()] {
		return errInstallation
	}
	m := d.state
	m.Host, m.Active = m.Target, m.Staging
	m.Target, m.Staging, m.Verify = "", "", false
	if err := m.save(d.path); err != nil {
		return err
	}
	d.state = m
	d.verifying = nil
	return nil
}

func installationError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(api.Result{Error: message})
}

func (d *desktopService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	gate := d.verifying
	d.mu.Unlock()
	if gate == nil || (r.URL.Path == "/stop" && r.Method == "POST") {
		d.Server.ServeHTTP(w, r)
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /status":
		n := d.Primary().Node()
		_, pending := n.Pending()
		id := n.ID()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(api.Status{Version: version, ID: hex.EncodeToString(id[:]), Verifying: true, NoVerifier: len(gate.peers) == 0, Pending: pending, Address: d.Addr()})
	case "POST /join":
		if len(gate.peers) == 0 {
			installationError(w, http.StatusLocked, "verification_required")
			return
		}
		ctx := pair.FromGroup(pair.RequestRestore(r.Context()), gate.group, gate.peers)
		var activationErr error
		ctx = api.BeforeJoined(ctx, func() error {
			activationErr = d.promote()
			return activationErr
		})
		// Enrollment waits for the activation callback and the last event.
		// Stop a joined but uncommitted profile until it can be reopened.
		d.Server.ServeHTTP(w, r.WithContext(ctx))
		if activationErr != nil {
			d.Close()
		}
	case "POST /answer":
		d.Server.ServeHTTP(w, r)
	default:
		installationError(w, http.StatusLocked, "verification_required")
	}
}
