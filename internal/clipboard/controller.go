// Package clipboard links the system clipboard to a live desktop session.
// Only the opt-in switch survives an application restart.
package clipboard

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kitehop-app/kitehop/internal/relay"
)

// Board must check the generation again before committing a write and
// return its own generation, never that of a subsequent external copy.
type Board interface {
	Version() (uint64, error)
	Read(uint64) (relay.Kind, []byte, error)
	Write(uint64, relay.Kind, []byte) (uint64, error)
}

type Status struct {
	Available bool `json:"available"`
	Enabled   bool `json:"enabled"`
	Problem   bool `json:"problem"`
}

type Controller struct {
	ctx       context.Context
	transport http.RoundTripper
	newBoard  func() Board
	path      string
	mu        sync.Mutex
	stop      context.CancelFunc
	problem   *atomic.Bool
	worker    sync.Mutex
}

func New(ctx context.Context, dir string, transport http.RoundTripper, factory func() Board) *Controller {
	c := &Controller{ctx: ctx, transport: transport, newBoard: factory, path: filepath.Join(dir, "local", "clipboard-enabled")}
	if factory != nil {
		if info, err := os.Lstat(c.path); err == nil && info.Mode().IsRegular() && info.Size() == int64(len(enabled)) {
			if b, err := os.ReadFile(c.path); err == nil && string(b) == enabled {
				c.start()
			}
		}
	}
	return c
}

const enabled = "enabled\n"

func (c *Controller) Status() Status {
	if c == nil {
		return Status{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return Status{Available: c.newBoard != nil, Enabled: c.stop != nil, Problem: c.problem != nil && c.problem.Load()}
}

// Persist the choice, never clipboard data. Stop observing immediately on
// disable even if removing the setting fails and the user needs to retry.
func (c *Controller) Set(on bool) error {
	if c == nil || c.newBoard == nil {
		return relay.ErrUnavailable
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ctx.Err() != nil {
		return c.ctx.Err()
	}
	if !on {
		if c.stop != nil {
			c.stop()
			c.stop = nil
			c.problem = nil
		}
		err := os.Remove(c.path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if c.stop != nil {
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(c.path), ".clipboard-switch-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(enabled)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), c.path); err != nil {
		return err
	}
	c.start()
	return nil
}

func (c *Controller) start() {
	ctx, stop := context.WithCancel(c.ctx)
	problem := new(atomic.Bool)
	c.stop, c.problem = stop, problem
	go func() {
		// Don't let a slow native read from a retired run race the next one.
		c.worker.Lock()
		defer c.worker.Unlock()
		if ctx.Err() != nil {
			return
		}
		board := c.newBoard()
		if canceler, ok := board.(interface{ Cancel() }); ok {
			defer context.AfterFunc(ctx, canceler.Cancel)()
		}
		if closer, ok := board.(interface{ Close() }); ok {
			defer closer.Close()
		}
		for ctx.Err() == nil {
			run(ctx, board, c.transport, problem)
			if ctx.Err() != nil {
				return
			}
			problem.Store(true)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}()
}
