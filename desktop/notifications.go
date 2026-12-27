package main

import (
	"context"
	"errors"
	"sync"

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
func (w *shell) notifications(ctx context.Context, item *application.MenuItem, feed *trayFeed) func() {
	var service *notifications.NotificationService
	var calls notificationCalls
	set := func(on bool) error {
		if !on {
			feed.sender.Store(nil)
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
		feed.sender.Store(&delivery{calls: &calls, send: service.SendNotification})
		return nil
	}
	w.toggle(ctx, item, false, caption{"Notifications are unavailable. Check system permissions.", "通知不可用，请检查系统权限。"}, func(on bool) error {
		return calls.call(ctx, func() error { return set(on) })
	})
	return func() {
		feed.sender.Store(nil)
		calls.close(func() {
			if service != nil {
				_ = service.ServiceShutdown()
			}
		})
	}
}
