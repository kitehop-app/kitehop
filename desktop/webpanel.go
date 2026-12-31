package main

import (
	"context"
	"runtime"
	"time"
	"unsafe"

	"github.com/kitehop-app/kitehop/internal/browser"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// Only the UI thread may use a native handle. Recheck ownership and the
// lock epoch there, as either can change after the HTTP request arrives.
func (w *shell) webActions(v *view, owner func() unsafe.Pointer) *browser.WebActions {
	live := func(epoch uint64) bool {
		return w.current.Load() == v && !v.lock.Locked() && v.lock.Epoch() == epoch
	}
	actions := &browser.WebActions{}
	actions.Open = func(ctx context.Context, address string, epoch uint64) bool {
		if runtime.GOOS == "linux" {
			// Wait for xdg-open outside the GTK event loop.
			return ctx.Err() == nil && live(epoch) && openExternal(nil, address, zh.Load())
		}
		wait, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		var opened bool
		err := onMain(wait, func() {
			if win := owner(); win != nil && live(epoch) {
				opened = openExternal(win, address, zh.Load())
			}
		})
		return err == nil && opened
	}
	if runtime.GOOS == "linux" {
		return actions
	}
	actions.Panel = func(ctx context.Context, p browser.WebPanel, epoch uint64) browser.WebStatus {
		wait, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		unavailable := browser.WebStatus{Error: "unavailable"}
		status := unavailable
		err := onMain(wait, func() {
			if win := owner(); win != nil && live(epoch) {
				// A dismissed dialog or stale resize must not cover a later tab.
				if p.Seq <= v.panelSeq {
					status = browser.WebStatus{Error: "stale"}
					return
				}
				v.panelSeq = p.Seq
				status = syncWebPanel(win, p)
				v.watchPanel(p, status, func() {
					if live(epoch) {
						if handle := owner(); handle != nil {
							syncWebPanel(handle, browser.WebPanel{Pages: p.Pages})
						}
					}
				}, application.InvokeAsync)
			}
		})
		if err != nil {
			return unavailable
		}
		return status
	}
	return actions
}

// A native page sits above the web UI. Hide it if the renderer stops sending
// layout updates (reload, crash or lost loopback). Only the latest visible
// snapshot can expire. Keep each tab alive for the next valid update.
func (v *view) watchPanel(p browser.WebPanel, status browser.WebStatus, hide func(), dispatch func(func())) {
	if v.panelTimer != nil {
		v.panelTimer.Stop()
		v.panelTimer = nil
	}
	if p.Active == "" || status.Close || status.Error != "" {
		return
	}
	seq := p.Seq
	v.panelTimer = time.AfterFunc(6*time.Second, func() {
		select {
		case <-v.closed:
			return
		default:
		}
		dispatch(func() {
			if v.panelSeq == seq {
				hide()
			}
		})
	})
}
