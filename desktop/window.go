package main

import (
	"context"
	"errors"
	"io/fs"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/kitehop-app/kitehop/desktop/internal/applock"
	"github.com/kitehop-app/kitehop/internal/browser"
	"github.com/kitehop-app/kitehop/internal/clipboard"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const mainWindow = "kitehop"

// The browser session and its API streams belong to a single native window.
// A callback on a closing window must never shut down its replacement.
type view struct {
	lock   *applock.Window
	server *browser.Server
	closed chan struct{}
	once   sync.Once
}

func (v *view) close() {
	v.once.Do(func() {
		v.server.Close()
		close(v.closed)
	})
}

type shell struct {
	lock       *applock.Preference
	clipboard  *clipboard.Controller
	app        *application.App
	dir        string
	assets     fs.FS
	current    atomic.Pointer[view]
	shotWorker sync.Mutex
	opened     atomic.Uint64
	requests   chan struct{}
	smoke      chan opened
}

func (w *shell) show() {
	select {
	case w.requests <- struct{}{}:
	default:
	}
}

func (w *shell) close(v *view) {
	w.current.CompareAndSwap(v, nil)
	v.close()
}

// Register before NewWithOptions runs the native window. Do not cancel the
// default close handler: Wails destroys the webview and removes the window.
func (w *shell) bind(win application.Window) {
	if win.Name() != mainWindow {
		return
	}
	v := w.current.Load()
	if v == nil {
		return // application shutdown already released it
	}
	win.RegisterHook(events.Common.WindowClosing, func(_ *application.WindowEvent) {
		w.close(v)
	})
}

// WebView2 reports the sender and top document URLs, including any login
// fragment still present during navigation. Only accept this view's root page.
func captionSource(page string, from *application.OriginInfo) bool {
	if from == nil {
		return false
	}
	root, _, _ := strings.Cut(page, "#")
	sender, _, _ := strings.Cut(from.Origin, "#")
	top, _, _ := strings.Cut(from.TopOrigin, "#")
	return root != "" && root == sender && root == top
}

func (w *shell) caption(win application.Window, message string, from *application.OriginInfo) {
	v := w.current.Load()
	if v == nil || !captionSource(v.server.URL(), from) {
		return
	}
	application.InvokeAsync(func() {
		active, ok := w.app.Window.GetByName(mainWindow)
		if !ok || active.ID() != win.ID() || w.current.Load() != v || win.IsFullscreen() {
			return
		}
		switch message {
		case "kitehop:minimize":
			win.Minimise()
		case "kitehop:maximize":
			win.ToggleMaximise()
		case "kitehop:close":
			win.Close()
		}
	})
}

func (w *shell) run(ctx context.Context) {
	sweep := time.NewTicker(time.Second)
	defer sweep.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sweep.C:
			if v := w.current.Load(); v != nil {
				if _, ok := w.app.Window.GetByName(mainWindow); !ok {
					w.close(v)
				}
			}
		case <-w.requests:
			if err := w.reveal(ctx); err != nil && ctx.Err() == nil {
				w.app.Dialog.Error().SetMessage(tr("Could not open KiteHop.", "无法打开 KiteHop。")).Show()
			}
		}
	}
}

// Wails may drop callbacks queued for the main thread during application
// shutdown. Do not leave a caller waiting for a callback that can no longer run.
func onMain(ctx context.Context, fn func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan struct{})
	application.InvokeAsync(func() {
		defer close(done)
		if ctx.Err() == nil {
			fn()
		}
	})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return ctx.Err()
	}
}

// Tray clicks, reopen events and global shortcuts are serialized off the
// main thread. A close hook runs before the native registry drops the ID.
func (w *shell) reveal(ctx context.Context) error {
	wait, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	for {
		if err := wait.Err(); err != nil {
			return err
		}
		win, ok := w.app.Window.GetByName(mainWindow)
		if !ok {
			if old := w.current.Load(); old != nil {
				w.close(old)
			}
			break
		}
		if v := w.current.Load(); v != nil {
			if err := onMain(wait, func() {
				if w.current.Load() == v {
					if win.IsMinimised() {
						win.UnMinimise()
					}
					win.Show()
					win.Focus()
				}
			}); err != nil {
				return err
			}
			if w.current.Load() == v {
				return nil
			}
		}
		select {
		case <-wait.Done():
			return wait.Err()
		case <-time.After(15 * time.Millisecond):
		}
	}
	v := &view{closed: make(chan struct{}), lock: w.lock.Window()}
	owner := func() unsafe.Pointer {
		win, ok := w.app.Window.GetByName(mainWindow)
		if !ok || w.current.Load() != v {
			return nil
		}
		return win.NativeWindow()
	}
	lock := v.lock.Bridge(application.InvokeAsync, owner, zh.Load)
	s, err := browser.StartDesktop(ctx, w.dir, w.assets, func(name string) (string, error) {
		if v.lock != nil {
			return v.lock.Choose(v.closed, application.InvokeAsync, owner, name), nil
		}
		win, ok := w.app.Window.GetByName(mainWindow)
		if !ok || w.current.Load() != v {
			return "", nil
		}
		return w.app.Dialog.SaveFile().AttachToWindow(win).SetFilename(name).CanCreateDirectories(true).PromptForSingleSelection()
	}, w.screenBridge(v), w.clipboard, lock)
	if err != nil {
		return err
	}
	v.server = s
	// Creation and OnShutdown both run on the native main thread.
	var win application.Window
	if err := onMain(ctx, func() {
		w.current.Store(v)
		reopened := w.opened.Add(1) > 1
		url := s.URL()
		if runtime.GOOS == "darwin" {
			url += "&mac=1"
		} else if runtime.GOOS == "windows" {
			url += "&win=1"
		}
		win = w.app.Window.NewWithOptions(application.WebviewWindowOptions{
			// The web header starts drags. A native strip also intercepts tabs and screenshot selection.
			Mac:       application.MacWindow{TitleBar: application.MacTitleBarHidden},
			Frameless: runtime.GOOS == "windows",
			Hidden:    v.lock.Locked(),
			Name:      mainWindow, Title: "KiteHop", URL: url, Width: 1120, Height: 760, MinWidth: 480, MinHeight: 460,
			DefaultContextMenuDisabled: true,
		})
		if v.lock != nil {
			if !v.lock.Install(win.NativeWindow(), zh.Load()) {
				win.Close()
				win = nil
				return
			}
			// Wails normally shows the window on navigation. A locked window
			// starts hidden so the native cover always wins the first frame.
			if v.lock.Locked() {
				win.Show()
				// A tray or shortcut request can re-create an inactive window.
				// Do not take focus at startup (including launch at login).
				if reopened {
					win.Focus()
				}
			}
		}
	}); err != nil || win == nil {
		w.close(v)
		return errors.New("window unavailable")
	}
	if w.smoke != nil {
		select {
		case w.smoke <- opened{win, v}:
		case <-ctx.Done():
			w.close(v)
		}
	}
	return nil
}

type opened struct {
	win  application.Window
	view *view
}

func (w *shell) check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	var previous string
	var previousID uint
	for i := 0; i < 2; i++ {
		w.show()
		var o opened
		select {
		case o = <-w.smoke:
		case <-ctx.Done():
			return errors.New("opening window timed out")
		}
		if !until(ctx, o.view.server.Ready) {
			return errors.New("the new window did not read device status")
		}
		if i > 0 && (previousID == o.win.ID() || previous == o.view.server.URL()) {
			return errors.New("window or session reused")
		}
		previousID, previous = o.win.ID(), o.view.server.URL()
		if !until(ctx, o.win.IsVisible) {
			return errors.New("window did not become visible")
		}
		if err := onMain(ctx, o.win.Close); err != nil {
			return err
		}
		select {
		case <-o.view.closed:
		case <-ctx.Done():
			return errors.New("window session not closed")
		}
		if !until(ctx, func() bool { _, ok := w.app.Window.GetByID(o.win.ID()); return !ok }) {
			return errors.New("native window not released")
		}
		if !running(ctx, w.dir) {
			return errors.New("device service unavailable after close")
		}
	}
	return nil
}

func until(ctx context.Context, condition func() bool) bool {
	for ctx.Err() == nil {
		if condition() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(25 * time.Millisecond):
		}
	}
	return false
}
