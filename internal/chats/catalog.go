// Package chats routes local requests to independent conversation services.
package chats

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/keystore"
	"github.com/kitehop-app/kitehop/internal/store"
)

// The first entry always names the original in-place installation. Names
// are local display labels. Only the random ID is used to resolve a path.
type location struct {
	Dissolved bool `json:",omitempty"`
	Hidden    bool `json:",omitempty"`
	ID        string
	Name      string
	Icon      string `json:",omitempty"`
	// Only the primary entry stores local display names. Each other chat
	// maps independently verified signing identities to paired devices.
	Aliases     map[string]string `json:",omitempty"`
	Peers       map[string]string `json:",omitempty"`
	Withdrawals []string          `json:",omitempty"`
	Invites     []string          `json:",omitempty"`
	Owner       string            `json:",omitempty"`
	Incoming    *offerSource      `json:",omitempty"`
}

type catalog struct {
	Restores   map[string]restoration `json:",omitempty"`
	Departures map[string]departure   `json:",omitempty"`
	Entries    []location
	Retire     *discard `json:",omitempty"`
}

type discard struct {
	ID    string
	Names []string // credential references only, never key material
}

func randomID() string {
	var id [16]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

func validID(id string) bool {
	return len(id) == 32 && strings.Trim(id, "0123456789abcdef") == ""
}

func validName(name string) bool {
	return name != "" && len(name) <= 128 && utf8.ValidString(name) && strings.TrimSpace(name) == name &&
		!strings.ContainsFunc(name, func(r rune) bool {
			return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
		})
}

func (c catalog) valid() bool {
	for replacement, plan := range c.Restores {
		if !plan.valid(replacement) {
			return false
		}
	}
	for b, d := range c.Departures {
		if !validDevice(b) || !d.valid() {
			return false
		}
	}
	seen := make(map[string]bool)
	for i, e := range c.Entries {
		if e.Hidden && !e.Dissolved {
			return false
		}
		if e.Dissolved && (i == 0 || e.Incoming != nil || len(e.Invites) != 0) {
			return false
		}
		if !validID(e.ID) || seen[e.ID] || (i != 0 || e.Name != "") && !validName(e.Name) {
			return false
		}
		if e.Icon != "" && !validIcon(e.Icon) || i != 0 && len(e.Aliases) != 0 || i == 0 && (len(e.Invites) > 0 || len(e.Peers) > 0 || e.Incoming != nil) {
			return false
		}
		if e.Owner != "" && !validDevice(e.Owner) || e.Owner == "" && (len(e.Invites) != 0 || len(e.Peers) != 0 || e.Incoming != nil) {
			return false
		}
		if in := e.Incoming; in != nil && (!validDevice(in.Peer) || !validDevice(in.Sender) || !validDevice(in.Binding)) {
			return false
		}
		for id, label := range e.Aliases {
			if !validDevice(id) || !validName(label) {
				return false
			}
		}
		for id, remote := range e.Peers {
			if !validDevice(id) || !validDevice(remote) {
				return false
			}
		}
		for _, id := range e.Withdrawals {
			if i == 0 || e.Owner == "" || !validDevice(id) {
				return false
			}
		}
		for _, id := range e.Invites {
			if !validDevice(id) {
				return false
			}
		}
		seen[e.ID] = true
	}
	return len(seen) != 0 && (c.Retire == nil || validID(c.Retire.ID) && !seen[c.Retire.ID])
}

func (c catalog) put(tx *store.LocalTx) error {
	if !c.valid() {
		return home.ErrState
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return tx.Put("chats", b)
}

func (s *Server) load(ctx context.Context) (catalog, error) {
	var c catalog
	err := s.db.UpdateLocal(ctx, func(tx *store.LocalTx) error {
		b, err := tx.Get("chats")
		if errors.Is(err, sql.ErrNoRows) {
			// Never downgrade a damaged multi-chat installation to an
			// implicitly selected single conversation.
			entries, err := os.ReadDir(s.dir)
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if validID(entry.Name()) {
					return home.ErrState
				}
			}
			c.Entries = []location{{ID: randomID()}}
			return c.put(tx)
		}
		if err != nil {
			return err
		}
		if json.Unmarshal(b, &c) != nil || !c.valid() {
			return home.ErrState
		}
		return nil
	})
	return c, err
}

func (s *Server) save(ctx context.Context, c catalog) error {
	return s.db.UpdateLocal(ctx, c.put)
}

// A secondary namespace prevents a swapped directory from opening with
// another chat's credentials. Track only names to clean up an empty slot.
type keyspace struct {
	keystore.Store
	prefix    string
	mu        sync.Mutex
	names     map[string]bool
	beforeSet func(string) error // only while this new namespace is unpublished
}

func namespace(keys keystore.Store, id string) *keyspace {
	return &keyspace{Store: keys, prefix: "chat/" + id + "/", names: make(map[string]bool)}
}

func (k *keyspace) Get(name string) ([]byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	b, err := k.Store.Get(k.prefix + name)
	if err == nil {
		k.names[name] = true
	}
	return b, err
}

func (k *keyspace) Set(name string, value []byte) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.beforeSet != nil && !k.names[name] {
		if err := k.beforeSet(name); err != nil {
			return err
		}
	}
	if err := k.Store.Set(k.prefix+name, value); err != nil {
		return err
	}
	k.names[name] = true
	return nil
}

func (k *keyspace) Delete(name string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.Store.Delete(k.prefix + name)
}

func (k *keyspace) discard(id string) *discard {
	k.mu.Lock()
	defer k.mu.Unlock()
	d := &discard{ID: id}
	for name := range k.names {
		d.Names = append(d.Names, name)
	}
	return d
}

// The edit lock protects the one pending transaction. Only this new
// namespace records its credential names before writing them to the OS.
func (s *Server) stage(ctx context.Context, d *discard) error {
	next := s.catalog
	next.Retire = d
	if err := s.save(ctx, next); err != nil {
		return err
	}
	s.catalog.Retire = d
	return nil
}

func (s *Server) cleanup(d *discard) error {
	if !validID(d.ID) || s.active[d.ID] != nil {
		return home.ErrState
	}
	keys := namespace(s.cfg.Keys, d.ID)
	for _, name := range d.Names {
		if err := keys.Delete(name); err != nil && !errors.Is(err, keystore.ErrNotFound) {
			return err
		}
	}
	return os.RemoveAll(filepath.Join(s.dir, d.ID))
}

// The encrypted deletion record remains durable until cleanup succeeds.
// Retrying after a crash cannot resurrect the candidate or touch an active ID.
func (s *Server) finishCleanup(ctx context.Context) error {
	if s.catalog.Retire == nil {
		return nil
	}
	if err := s.cleanup(s.catalog.Retire); err != nil {
		return err
	}
	if s.released != nil {
		s.released.ReleaseDownloads()
		s.released = nil
	}
	return s.stage(ctx, nil)
}
