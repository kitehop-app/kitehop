package applock

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"github.com/kitehop-app/kitehop/internal/browser"
)

func TestSavePanelRechecksLifetime(t *testing.T) {
	for _, scenario := range []string{"closed", "queued", "locked", "relocked", "replaced", "stale", "saved"} {
		t.Run(scenario, func(t *testing.T) {
			w := new(Window)
			closed := make(chan struct{})
			if scenario == "closed" {
				close(closed)
			}
			win := unsafe.Pointer(new(int))
			dispatched, shown := false, false
			path := w.choose(closed, func(fn func()) {
				dispatched = true
				switch scenario {
				case "queued":
					close(closed)
				case "locked":
					w.locked.Store(true)
				case "relocked":
					w.epoch.Add(1)
				}
				fn()
			}, func() unsafe.Pointer { return win }, "fixture", func(pointer unsafe.Pointer, name string, reply func(string)) {
				shown = true
				if pointer != win || name != "fixture" {
					t.Fatal("wrong target")
				}
				switch scenario {
				case "replaced":
					win = unsafe.Pointer(new(int))
				case "stale":
					w.epoch.Add(1)
				}
				reply("selection")
			})
			wantPanel := scenario == "replaced" || scenario == "stale" || scenario == "saved"
			if dispatched != (scenario != "closed") || shown != wantPanel || (path == "selection") != (scenario == "saved") {
				t.Fatal("stale save escaped window lifetime")
			}
		})
	}
}

func TestPreferenceRequiresCurrentApproval(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "lock")
		p := load(path)
		if p.Enabled() {
			t.Fatal("default on")
		}
		if enabled {
			if err := p.save(true); err != nil {
				t.Fatal(err)
			}
		}
		g := p.Window()
		if g.Locked() != enabled {
			t.Fatal("cold start did not match preference")
		}
		g.locked.Store(false)
		active := true
		request := func(authentication error, before func()) error {
			return g.set(t.Context(), !enabled, func(fn func()) { fn() }, func() bool { return active }, func(on bool, complete func(error) bool) func() {
				if on == enabled {
					t.Fatal("wrong authentication intent")
				}
				if before != nil {
					before()
				}
				complete(authentication)
				return nil
			})
		}
		if !errors.Is(request(context.Canceled, nil), context.Canceled) {
			t.Fatal("accepted cancellation")
		}
		if !errors.Is(request(nil, func() { active = false }), context.Canceled) {
			t.Fatal("accepted result after window changed")
		}
		active = true
		if !errors.Is(request(nil, func() { g.locked.Store(true) }), context.Canceled) {
			t.Fatal("accepted result after locking")
		}
		g.locked.Store(false)
		if load(path).Enabled() != enabled || p.Enabled() != enabled {
			t.Fatal("modified preference before success")
		}
		if err := request(nil, nil); err != nil {
			t.Fatal(err)
		}
		if load(path).Enabled() == enabled || p.Window().Locked() == enabled {
			t.Fatal("new or reopened window ignored approval")
		}
	}
}

func TestRequestCancellationRetiresPrompt(t *testing.T) {
	for _, when := range []string{"queued", "pending", "late"} {
		t.Run(when, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second*3)
			defer cancel()
			p := load(filepath.Join(t.TempDir(), "lock"))
			g := p.Window()
			tasks := make(chan func(), 2)
			result := make(chan error, 1)
			var finish func(error) bool
			retired := false
			go func() {
				result <- g.set(ctx, true, func(fn func()) { tasks <- fn }, func() bool { return true }, func(on bool, complete func(error) bool) func() {
					finish = complete
					return func() { retired = true }
				})
			}()
			first := <-tasks
			if when == "queued" {
				cancel()
			}
			first()
			cancel()
			if when == "late" && finish(nil) {
				t.Fatal("late approval applied")
			}
			if err := <-result; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if when == "queued" {
				if finish != nil {
					t.Fatal("started after cancellation")
				}
			} else {
				(<-tasks)()
				if !retired {
					t.Fatal("pending prompt not cancelled")
				}
			}
			if p.Enabled() || load(p.path).Enabled() {
				t.Fatal("unexpected write")
			}
		})
	}
}

func TestMalformedPreferenceFailsClosed(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "lock")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	p := load(path)
	if !p.Enabled() || !p.Window().Locked() {
		t.Fatal("malformed marker disabled lock")
	}
	if err := p.save(false); !errors.Is(err, browser.ErrLockStorage) || !p.Enabled() {
		t.Fatal("failed removal changed state")
	}
	missing := load(filepath.Join(root, "missing", "lock"))
	if err := missing.save(true); !errors.Is(err, browser.ErrLockStorage) || missing.Enabled() {
		t.Fatal("reported uncommitted preference")
	}
}
