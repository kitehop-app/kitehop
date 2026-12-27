package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/kitehop-app/kitehop/internal/browser"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

// Serialize calls to the native service. A permission prompt or delivery
// callback may itself need the main thread that is trying to quit.
type notificationCalls struct {
	mu sync.Mutex
}

func (n *notificationCalls) call(ctx context.Context, fn func() error) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn()
}

// The caller has already canceled every operation's context. Close an idle
// service synchronously. If a native call is still in flight, let it finish
// first without blocking the main thread during process exit.
func (n *notificationCalls) close(shutdown func()) {
	if n.mu.TryLock() {
		defer n.mu.Unlock()
		shutdown()
		return
	}
	go func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		shutdown()
	}()
}

// Keep permission prompts and platform registration out of startup. No
// notification methods are exposed to scripts in the webview.
func (w *shell) notifications(ctx context.Context, menu *application.Menu) func() {
	item := menu.AddCheckbox(tr("Notify while closed until quit", "关窗后通知（仅本次运行）"), false)
	var service *notifications.NotificationService
	var calls notificationCalls
	var stop context.CancelFunc
	set := func(on bool) error {
		if !on {
			if stop != nil {
				stop()
				stop = nil
			}
			return nil
		}
		if service == nil {
			ns := notifications.New()
			if err := ns.ServiceStartup(ctx, application.ServiceOptions{}); err != nil {
				return err
			}
			service = ns
			ns.OnNotificationResponse(func(_ notifications.NotificationResult) { w.show() })
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if allowed, err := service.RequestNotificationAuthorization(); err != nil || !allowed {
			return errors.New("notifications unavailable")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var listen context.Context
		listen, stop = context.WithCancel(ctx)
		go w.watch(listen, func(options notifications.NotificationOptions) {
			_ = calls.call(listen, func() error { return service.SendNotification(options) })
		})
		return nil
	}
	w.toggle(ctx, item, false, tr("Notifications are unavailable. Check system permissions.", "通知不可用，请检查系统权限。"), func(on bool) error {
		return calls.call(ctx, func() error { return set(on) })
	})
	return func() {
		calls.close(func() {
			if service != nil {
				_ = service.ServiceShutdown()
			}
		})
	}
}

// This independent, opt-in stream consumes only event types. Never fetch
// message text, device names, or file metadata for a system notification.
func (w *shell) watch(ctx context.Context, send func(notifications.NotificationOptions)) {
	t := browser.LocalTransport(w.dir)
	defer t.CloseIdleConnections()
	var last time.Time
	for ctx.Err() == nil {
		listen(ctx, t, func() {
			if ctx.Err() != nil || w.current.Load() != nil || time.Since(last) < 3*time.Second {
				return
			}
			last = time.Now()
			send(notifications.NotificationOptions{
				ID: rand.Text(), Title: "KiteHop", Body: tr("New activity", "有新消息"),
			})
		})
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func listen(ctx context.Context, t *http.Transport, signal func()) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/events", nil)
	if err != nil {
		return
	}
	res, err := t.RoundTrip(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return
	}
	dec := json.NewDecoder(res.Body)
	for ctx.Err() == nil {
		var e struct{ Type string }
		if err := dec.Decode(&e); err != nil {
			return
		}
		if e.Type == "message" {
			signal()
		}
	}
}
