package main

import (
	"context"
	"runtime"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const shortcut = "CmdOrCtrl+Shift+K"

// Wails dispatches each click on its own goroutine. Accept one change at
// a time for each item and restore the confirmed value before re-enabling it.
func (w *shell) toggle(ctx context.Context, item *application.MenuItem, enabled bool, message string, set func(bool) error) {
	var busy atomic.Bool
	item.OnClick(func(*application.Context) {
		if ctx.Err() != nil || !busy.CompareAndSwap(false, true) {
			return
		}
		if onMain(ctx, func() { item.SetEnabled(false) }) != nil {
			return
		}
		err := set(!enabled)
		if err == nil {
			enabled = !enabled
		}
		if onMain(ctx, func() { item.SetChecked(enabled).SetEnabled(true); busy.Store(false) }) == nil && err != nil {
			w.app.Dialog.Error().SetMessage(message).Show()
		}
	})
}

func (w *shell) menu(ctx context.Context, packaged bool) func() {
	stopNotifications := func() {}

	app := w.app
	tray := app.SystemTray.New()
	menu := app.NewMenu()
	menu.Add(tr("Open KiteHop", "打开 KiteHop")).OnClick(func(*application.Context) { w.show() })
	if runtime.GOOS == "darwin" {
		tray.SetTemplateIcon(kiteIcon(trayTemplate))
		bar := app.NewMenu()
		bar.AddRole(application.AppMenu)
		bar.AddRole(application.EditMenu)
		bar.AddRole(application.WindowMenu)
		app.Menu.SetApplicationMenu(bar)
	} else {
		tray.SetIcon(kiteIcon(trayLight)).SetDarkModeIcon(kiteIcon(trayDark))
		if runtime.GOOS == "windows" {
			tray.OnClick(w.show)
		}
	}
	if w.smoke == nil {
		menu.AddSeparator()
		if packaged {
			enabled, err := app.Autostart.IsEnabled()
			login := menu.AddCheckbox(tr("Open at login", "登录时启动"), enabled).SetEnabled(err == nil)
			w.toggle(ctx, login, enabled, tr("Check your login item permissions.", "请检查登录项权限。"), func(on bool) error {
				if on {
					return app.Autostart.Enable()
				}
				return app.Autostart.Disable()
			})
		}
		keys := "Ctrl+Shift+K"
		if runtime.GOOS == "darwin" {
			keys = "⌘⇧K"
		}
		item := menu.AddCheckbox(tr("Open with ", "快捷打开 ")+keys, false)
		w.toggle(ctx, item, false, tr("The system shortcut is not available.", "此系统快捷键不可用。"), func(on bool) error {
			if on {
				return app.GlobalShortcut.Register(shortcut, w.show)
			}
			return app.GlobalShortcut.Unregister(shortcut)
		})
		stopNotifications = w.notifications(ctx, menu)
	}
	menu.AddSeparator()
	menu.Add(tr("Quit window and tray", "退出窗口与托盘")).OnClick(func(*application.Context) { app.Quit() })
	tray.SetMenu(menu)
	tray.SetTooltip("KiteHop")
	return stopNotifications
}
