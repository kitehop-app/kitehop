// Package home owns the local identity and the transition into a device group.
package home

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/kitehop-app/kitehop/internal/keystore"
	"github.com/kitehop-app/kitehop/internal/link"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/store"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

var (
	ErrBusy  = errors.New("home: device in use")
	ErrState = errors.New("home: incompatible device state")
	ErrKey   = errors.New("home: device credential unavailable or invalid")
)

func DataDir(override string) (string, error) {
	if override != "" {
		return filepath.Abs(override)
	}
	var base string
	var err error
	switch runtime.GOOS {
	case "windows":
		base = os.Getenv("LOCALAPPDATA")
	case "darwin":
		base, err = os.UserConfigDir()
	default:
		base = os.Getenv("XDG_DATA_HOME")
		if !filepath.IsAbs(base) {
			base, err = os.UserHomeDir()
			base = filepath.Join(base, ".local", "share")
		}
	}
	if err != nil || !filepath.IsAbs(base) {
		return "", errors.New("home: no local data directory")
	}
	return filepath.Join(base, "KiteHop"), nil
}

type Group struct {
	ID     [16]byte
	RootID [32]byte
}

type state struct {
	Ref             [16]byte
	DeviceID        [32]byte
	Retire          *[16]byte
	Group           *Group
	Pending         *Pending
	AdmittedBy      *[32]byte `json:",omitempty"`
	AdmittedAddress string    `json:",omitempty"`
}

type Home struct {
	mu        sync.Mutex
	db        *store.Store
	lock      *os.File
	keys      keystore.Store
	key       *record.Key
	state     state
	enrolling bool
	recovery  *Slot // set before exposing a candidate, immutable thereafter
}

// Open holds an exclusive process lock. Thus an unfinished admission on disk
// cannot still commit in another process. Stop all connections before Close.
func Open(ctx context.Context, dir string, keys keystore.Store) (*Home, error) {
	return open(ctx, dir, keys, false)
}

func open(ctx context.Context, dir string, keys keystore.Store, existing bool) (*Home, error) {
	dir, err := DataDir(dir)
	if err != nil {
		return nil, err
	}
	local := filepath.Join(dir, "local")
	lock, err := store.OpenLockFile(filepath.Join(local, "home.lock"))
	if err != nil {
		return nil, err
	}
	if tryLock(lock) != nil {
		lock.Close()
		return nil, ErrBusy
	}
	openDB := store.Open
	if existing {
		openDB = store.OpenExisting
	}
	db, err := openDB(ctx, local, keys)
	if err != nil {
		lock.Close()
		return nil, err
	}
	h := &Home{db: db, lock: lock, keys: keys}
	err = db.UpdateLocal(ctx, func(tx *store.LocalTx) error {
		st, err := readState(tx)
		if !existing && errors.Is(err, sql.ErrNoRows) {
			rows, readErr := tx.Devices()
			if readErr != nil {
				return readErr
			}
			if len(rows) != 0 {
				return ErrState
			}
			rand.Read(st.Ref[:])
			err = put(tx, "home", st)
		}
		h.state = st
		return err
	})
	if err == nil {
		err = h.loadKey(ctx)
	}
	if err != nil {
		h.Close()
		return nil, err
	}
	return h, nil
}

func (h *Home) Close() error {
	return errors.Join(h.db.Close(), h.lock.Close())
}

func put(tx *store.LocalTx, name string, value any) error {
	b, err := json.Marshal(value)
	if err != nil {
		return ErrState
	}
	return tx.Put(name, b)
}

func readState(tx *store.LocalTx) (state, error) {
	var st state
	b, err := tx.Get("home")
	if err != nil {
		return st, err
	}
	if json.Unmarshal(b, &st) != nil || st.Group != nil && st.Pending != nil ||
		(st.DeviceID == [32]byte{}) && (st.Group != nil || st.Pending != nil) ||
		st.Pending != nil && st.Pending.NewID != st.DeviceID {
		return state{}, ErrState
	}
	return st, nil
}

func credential(ref [16]byte) string { return "device/" + hex.EncodeToString(ref[:]) }

// Reserve the new credential name in SQLite first. After a crash, repeat the
// deletion and reuse any newly installed credential; never recreate a lost key.
func (h *Home) loadKey(ctx context.Context) error {
	st := h.state
	if st.Retire != nil {
		if err := h.keys.Delete(credential(*st.Retire)); err != nil && !errors.Is(err, keystore.ErrNotFound) {
			return ErrKey
		}
	}
	name := credential(st.Ref)
	initializing := st.DeviceID == [32]byte{}
	raw, err := h.keys.Get(name)
	var key *record.Key
	switch {
	case err == nil:
		key, err = record.ParsePrivateKey(raw)
	case initializing && errors.Is(err, keystore.ErrNotFound):
		key, err = record.GenerateKey()
		if err == nil {
			raw, err = key.Bytes()
		}
		if err == nil {
			err = h.keys.Set(name, raw)
		}
	}
	if err != nil {
		return ErrKey
	}
	id := key.ID()
	if initializing {
		st.DeviceID, st.Retire = id, nil
		if err := h.save(ctx, st, nil); err != nil {
			return err
		}
	} else if subtle.ConstantTimeCompare(id[:], st.DeviceID[:]) != 1 {
		return ErrKey
	}
	h.key = key
	return nil
}

// The in-memory view changes only after the transaction commits.
func (h *Home) save(ctx context.Context, st state, rows []store.Record) error {
	err := h.db.UpdateLocal(ctx, func(tx *store.LocalTx) error {
		if err := tx.SaveDevices(rows); err != nil {
			return err
		}
		return put(tx, "home", st)
	})
	if err == nil {
		h.state = st
	}
	return err
}

func (h *Home) Key() *record.Key {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.key
}

func (h *Home) Group() (Group, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state.Group == nil {
		return Group{}, false
	}
	return *h.state.Group, true
}

// Config is a snapshot. Build a new manager after joining or resetting.
// Unjoined devices never supply a group store to the connection layer.
func (h *Home) Config() link.Config {
	h.mu.Lock()
	defer h.mu.Unlock()
	cfg := link.Config{Key: h.key}
	if g := h.state.Group; g != nil {
		cfg.Store, cfg.GroupID, cfg.RootID = h.db, g.ID, g.RootID
	}
	return cfg
}

func (h *Home) CreateGroup(ctx context.Context, name string) (Group, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.enrolling || h.state.Pending != nil || h.state.Group != nil || h.key == nil {
		return Group{}, ErrState
	}
	g := Group{RootID: h.key.ID()}
	rand.Read(g.ID[:])
	st := h.state
	st.Group = &g
	err := h.db.UpdateLocal(ctx, func(tx *store.LocalTx) error {
		ms, err := tx.NextTime()
		if err != nil {
			return err
		}
		add, err := h.key.NewDeviceAdd(g.ID, ms, h.key.SPKI(), name)
		if err != nil {
			return err
		}
		set, err := link.VerifyDevices(g.ID, g.RootID, []*pb.Record{add.Proto()})
		if err != nil {
			return err
		}
		if err := tx.SaveDevices(set.Rows); err != nil {
			return err
		}
		return put(tx, "home", st)
	})
	if err != nil {
		return Group{}, err
	}
	h.state = st
	return g, nil
}
