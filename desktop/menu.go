package main

import (
	"context"
	"runtime"
	"sync/atomic"

	"github.com/kitehop-app/kitehop/desktop/internal/applock"
	"github.com/kitehop-app/kitehop/packaging/icons"
	"github.com/wailsapp/wails/v3/pkg/application"
)

const shortcut = "CmdOrCtrl+Shift+K"

type caption struct{ en, cn string }

func (c caption) text() string { return tr(c.en, c.cn) }

func inChinese(language string, system bool) bool {
	switch language {
	case "en":
		return false
	case "zh":
		return true
	default:
		return system
	}
}

// Wails dispatches each click on its own goroutine. Accept one change at
// a time for each item and restore the confirmed value before re-enabling it.
func (w *shell) toggle(ctx context.Context, item *application.MenuItem, enabled bool, message caption, set func(bool) error) {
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
			w.app.Dialog.Error().SetMessage(message.text()).Show()
		}
	})
}

func (w *shell) menu(ctx context.Context, packaged bool) (func(), func()) {
	stopNotifications := func() {}

	app := w.app
	tray := app.SystemTray.New()
	menu := app.NewMenu()
	// Keep the same native controls and their registered callbacks when
	// the user changes language, including checked and disabled states.
	labels := make(map[*application.MenuItem]caption)
	label := func(item *application.MenuItem, en, cn string) *application.MenuItem {
		c := caption{en, cn}
		labels[item] = c
		return item.SetLabel(c.text())
	}
	system := zh.Load()
	feed := &trayFeed{window: w, system: system}
	feed.language = func(language string) {
		next := inChinese(language, system)
		if next != zh.Load() {
			_ = onMain(ctx, func() {
				zh.Store(next)
				if w.lock != nil {
					if win, ok := w.app.Window.GetByName(mainWindow); ok {
						applock.Language(win.NativeWindow(), next)
					}
				}
				for item, c := range labels {
					item.SetLabel(c.text())
				}
			})
		}
	}

	label(menu.Add(""), "Open KiteHop", "打开 KiteHop").OnClick(func(*application.Context) { w.show() })
	if runtime.GOOS == "darwin" {
		tray.SetTemplateIcon(icons.Template)
		bar := app.NewMenu()
		bar.AddRole(application.AppMenu)
		bar.AddRole(application.EditMenu)
		bar.AddRole(application.WindowMenu)
		app.Menu.SetApplicationMenu(bar)
	} else {
		tray.SetIcon(icons.Tray)
		if runtime.GOOS == "windows" {
			tray.OnClick(w.show)
		}
	}
	if w.smoke == nil {
		menu.AddSeparator()
		if packaged {
			enabled, err := app.Autostart.IsEnabled()
			login := label(menu.AddCheckbox("", enabled), "Open at login", "登录时启动").SetEnabled(err == nil)
			w.toggle(ctx, login, enabled, caption{"Check your login item permissions.", "请检查登录项权限。"}, func(on bool) error {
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
		item := label(menu.AddCheckbox("", false), "Open with "+keys, "快捷打开 "+keys)
		w.toggle(ctx, item, false, caption{"The system shortcut is not available.", "此系统快捷键不可用。"}, func(on bool) error {
			if on {
				return app.GlobalShortcut.Register(shortcut, w.show)
			}
			return app.GlobalShortcut.Unregister(shortcut)
		})
		notify := label(menu.AddCheckbox("", false), "Notify while closed until quit", "关窗后通知（仅本次运行）")
		stopNotifications = w.notifications(ctx, notify, feed)
	}
	menu.AddSeparator()
	label(menu.Add(""), "Quit window and tray", "退出窗口与托盘").OnClick(func(*application.Context) { app.Quit() })
	tray.SetMenu(menu)
	tray.SetTooltip("KiteHop")
	return func() { feed.run(ctx) }, stopNotifications
}
