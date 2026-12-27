package chats

import (
	"context"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/keystore"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/transfer"
)

type Chat struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Primary bool   `json:"primary"`
	Device  string `json:"device"`
	Grouped bool   `json:"grouped"`
	Pending bool   `json:"pending"`
}

type List struct {
	Chats []Chat `json:"chats"`
}

type service struct {
	app      *api.Server
	keys     *keyspace
	writes   int
	retiring bool
}

type Server struct {
	ctx     context.Context
	cancel  context.CancelFunc
	cfg     node.Config
	version string
	dir     string
	db      *store.Store
	primary *api.Server

	closeOnce sync.Once
	closeErr  error
	adding    sync.Mutex
	joining   sync.Mutex
	edit      sync.Mutex // serializes catalog writes and retirement, never ordinary requests

	// Never hold mu across a delegated HTTP handler. Pairing streams and
	// their answers must run concurrently, including on the same device.
	mu      sync.Mutex
	catalog catalog
	active  map[string]*service
}

func Start(ctx context.Context, cfg node.Config, version string) (*Server, error) {
	dir, err := home.DataDir(cfg.Dir)
	if err != nil {
		return nil, err
	}
	cfg.Dir = dir
	cfg.Downloads = transfer.NewBudget()
	if cfg.Keys == nil {
		cfg.Keys, err = keystore.Open()
		if err != nil {
			return nil, err
		}
		if cfg.Keys.IsFallback() {
			return nil, errors.New("chats: confirm unencrypted file key storage before use")
		}
	}
	index := filepath.Join(dir, "local", "chats")
	if _, err := os.Lstat(filepath.Join(index, "store.db")); err == nil {
		if _, err := os.Lstat(filepath.Join(dir, "local", "store.db")); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &Server{ctx: ctx, cancel: cancel, cfg: cfg, version: version, dir: index, active: make(map[string]*service)}
	if err := s.start(); err != nil {
		s.Close()
		return nil, err
	}
	cfg.Downloads.Ready()
	for _, c := range s.catalog.Entries {
		s.monitor(c.ID, s.active[c.ID])
	}
	return s, nil
}

func (s *Server) start() error {
	var err error
	s.primary, err = api.Start(s.ctx, s.cfg, s.version)
	if err != nil {
		return err
	}
	s.db, err = store.Open(s.ctx, s.dir, s.cfg.Keys)
	if err != nil {
		return err
	}
	s.catalog, err = s.load(s.ctx)
	if err != nil {
		return err
	}
	_ = s.finishCleanup(s.ctx)
	seen := make(map[[32]byte]bool)
	for i, c := range s.catalog.Entries {
		service := &service{app: s.primary}
		if i != 0 {
			service, err = s.open(c.ID, namespace(s.cfg.Keys, c.ID), false)
			if err != nil {
				return err
			}
		}
		s.active[c.ID] = service
		if binding, grouped, pending := service.app.PairContext(); grouped || pending {
			if seen[binding] {
				return home.ErrState
			}
			seen[binding] = true
		}
	}
	return nil
}

// All registered services must remain live. A fatal node error must not
// silently remove an entry and make previously ambiguous writes succeed.
func (s *Server) monitor(id string, chat *service) {
	go func() {
		<-chat.app.Done()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.active[id] == chat {
			s.cancel()
		}
	}()
}

func (s *Server) Done() <-chan struct{} { return s.ctx.Done() }
func (s *Server) Addr() string          { return s.primary.Addr() }

func (s *Server) Close() error {
	s.cancel()
	s.closeOnce.Do(func() {
		s.edit.Lock()
		defer s.edit.Unlock()
		s.mu.Lock()
		active := s.active
		s.active = nil
		s.mu.Unlock()
		for _, chat := range active {
			if chat.app != s.primary {
				s.closeErr = errors.Join(s.closeErr, chat.app.Close())
			}
		}
		if s.db != nil {
			s.closeErr = errors.Join(s.closeErr, s.db.Close())
		}
		if s.primary != nil {
			s.closeErr = errors.Join(s.closeErr, s.primary.Close())
		}
	})
	return s.closeErr
}

func (s *Server) open(id string, keys *keyspace, create bool) (*service, error) {
	cfg := s.cfg
	cfg.Dir = filepath.Join(s.dir, id)
	cfg.Manual = nil
	host := ""
	if cfg.Listen != "" {
		var err error
		host, _, err = net.SplitHostPort(cfg.Listen)
		if err != nil {
			return nil, err
		}
	}
	cfg.Listen = net.JoinHostPort(host, "0")
	if create {
		if err := os.Mkdir(cfg.Dir, 0700); err != nil {
			return nil, err
		}
	} else {
		// Never let a missing registered device initialize a fresh identity.
		for _, dir := range []string{cfg.Dir, filepath.Join(cfg.Dir, "local")} {
			if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
				return nil, home.ErrState
			}
		}
		if _, err := os.Lstat(filepath.Join(cfg.Dir, "local", "store.db")); err != nil {
			return nil, err
		}
	}
	cfg.Keys = keys
	app, err := api.StartShared(s.ctx, cfg, s.version, s.primary)
	if err != nil {
		return nil, err
	}
	return &service{app: app, keys: keys}, nil
}

func (s *Server) describe(c location) Chat {
	app := s.active[c.ID].app
	device := app.DeviceID()
	_, grouped, pending := app.PairContext()
	return Chat{ID: c.ID, Name: c.Name, Primary: app == s.primary, Device: hex.EncodeToString(device[:]), Grouped: grouped, Pending: pending}
}

func (s *Server) notify(kind string, exclude *api.Server) {
	for _, chat := range s.active {
		if chat.app != exclude {
			chat.app.Notify(kind)
		}
	}
}

func (s *Server) create(ctx context.Context, name string, join bool) (Chat, error) {
	c := location{ID: randomID(), Name: name}
	if s.active[c.ID] != nil || s.catalog.Retire != nil && s.catalog.Retire.ID == c.ID {
		return Chat{}, home.ErrState
	}
	if err := s.finishCleanup(ctx); err != nil {
		return Chat{}, err
	}
	if _, err := os.Lstat(filepath.Join(s.dir, c.ID)); !errors.Is(err, os.ErrNotExist) {
		return Chat{}, home.ErrState
	}
	if err := s.stage(ctx, &discard{ID: c.ID}); err != nil {
		return Chat{}, err
	}
	keys := namespace(s.cfg.Keys, c.ID)
	keys.beforeSet = func(name string) error {
		names := append(slices.Clone(s.catalog.Retire.Names), name)
		return s.stage(ctx, &discard{ID: c.ID, Names: names})
	}
	chat, err := s.open(c.ID, keys, true)
	if err == nil && !join {
		err = chat.app.Initialize(ctx)
	}
	keys.mu.Lock()
	keys.beforeSet = nil
	keys.mu.Unlock()
	// Publish the new ID and clear the rollback record in one commit.
	next := catalog{Entries: append(slices.Clone(s.catalog.Entries), c)}
	if err == nil {
		err = s.save(ctx, next)
	}
	if err != nil {
		if chat != nil {
			if closeErr := chat.app.Close(); closeErr != nil {
				return Chat{}, errors.Join(err, closeErr)
			}
		}
		return Chat{}, errors.Join(err, s.finishCleanup(s.ctx))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.catalog = next
	s.active[c.ID] = chat
	s.monitor(c.ID, chat)
	s.notify("chats", nil)
	return s.describe(c), nil
}

func (s *Server) rename(ctx context.Context, i int, name string) (Chat, error) {
	next := s.catalog
	next.Entries = slices.Clone(next.Entries)
	next.Entries[i].Name = name
	if err := s.save(ctx, next); err != nil {
		return Chat{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.catalog = next
	s.notify("chats", nil)
	return s.describe(next.Entries[i]), nil
}

func (s *Server) drop(ctx context.Context, i int) (api.Result, string) {
	id := s.catalog.Entries[i].ID
	s.mu.Lock()
	chat := s.active[id]
	if chat.writes != 0 {
		s.mu.Unlock()
		return api.Result{}, "busy"
	}
	chat.retiring = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		chat.retiring = false
		s.mu.Unlock()
	}()
	if _, grouped, pending := chat.app.PairContext(); i == 0 || grouped || pending {
		return api.Result{}, "grouped"
	}
	if err := s.finishCleanup(ctx); err != nil {
		return api.Result{}, "storage"
	}
	next := catalog{
		Entries: slices.Delete(slices.Clone(s.catalog.Entries), i, i+1),
		Retire:  chat.keys.discard(id),
	}
	if err := s.save(ctx, next); err != nil {
		return api.Result{}, "storage"
	}
	s.mu.Lock()
	s.catalog = next
	delete(s.active, id)
	s.notify("chats", nil)
	s.mu.Unlock()
	err := chat.app.Close()
	if err == nil {
		err = s.finishCleanup(s.ctx)
	}
	return api.Result{Cleanup: err != nil}, ""
}
