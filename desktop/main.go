// Command kitehop-desktop hosts a local window without owning the sync service.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/kitehop-app/kitehop/desktop/internal/applock"
	"github.com/kitehop-app/kitehop/internal/browser"
	"github.com/kitehop-app/kitehop/internal/clipboard"
	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/packaging/icons"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

var zh atomic.Bool

func tr(en, cn string) string {
	if zh.Load() {
		return cn
	}
	return en
}

func chinese(locale string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "zh")
}

func useChinese() bool {
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if locale := os.Getenv(key); locale != "" {
			return chinese(locale)
		}
	}
	return systemChinese()
}

func main() {
	zh.Store(useChinese())
	assets := flag.String("assets", "", tr("built web assets (default: web/dist beside this executable)", "网页资源目录（默认使用程序旁的 web/dist）"))
	smoke := flag.Bool("smoketest", false, tr("check close/reopen using an isolated running device", "在隔离的设备服务上检查窗口关闭和重开"))
	flag.Parse()
	if err := run(*assets, *smoke); err != nil {
		fmt.Fprintln(os.Stderr, "KiteHop:", err)
		os.Exit(1)
	}
}

func (w *shell) options(macBundle bool) application.Options {
	options := application.Options{
		Name:    "KiteHop",
		Mac:     application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: false},
		Windows: application.WindowsOptions{DisableQuitOnLastWindowClosed: true},
		Linux:   application.LinuxOptions{DisableQuitOnLastWindowClosed: true},
		// The ephemeral loopback origin is the only frontend. No Go bindings,
		// embedded pages or URL-bearing framework logs are needed here.
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Assets: application.AssetOptions{Handler: http.NotFoundHandler(), DisableLogging: true},
	}
	// Let macOS keep the bundle's multi-resolution Dock icon and its margins.
	if !macBundle {
		options.Icon = icons.App
	}
	if runtime.GOOS == "windows" {
		options.RawMessageHandler = w.caption
		options.Windows.WndProcInterceptor = resizeFrame
	}
	return options
}

func run(assets string, smoke bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return err
	}
	bin := filepath.Dir(exe)
	macBundle := runtime.GOOS == "darwin" && filepath.Base(bin) == "MacOS" && filepath.Base(filepath.Dir(bin)) == "Contents"
	packaged := assets == ""
	if packaged {
		assets = filepath.Join(bin, "web", "dist")
		if macBundle {
			assets = filepath.Join(filepath.Dir(bin), "Resources", "web", "dist")
		}
	}
	root, err := os.OpenRoot(assets)
	if err != nil {
		return errors.New(tr("check the web assets directory", "请检查网页资源目录"))
	}
	defer root.Close()
	if f, err := root.Stat("index.html"); err != nil || !f.Mode().IsRegular() {
		return errors.New(tr("missing web interface", "缺少网页界面"))
	}
	override := os.Getenv("KITEHOP_DIR")
	if smoke && !filepath.IsAbs(override) {
		return errors.New("smoketest requires an absolute KITEHOP_DIR")
	}
	dir, err := home.DataDir(override)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if smoke && !running(ctx, dir) {
		return errors.New("smoketest requires a running device")
	}
	if packaged && !smoke {
		if err := startService(ctx, dir, bin); err != nil {
			return err
		}
	}

	w := &shell{dir: dir, assets: root.FS(), requests: make(chan revealRequest, 1), activations: make(chan struct{}, 1), lock: applock.Open(dir)}
	if smoke {
		w.smoke = make(chan opened, 1)
	}
	options := w.options(macBundle)
	if !smoke && packaged {
		options.SingleInstance = &application.SingleInstanceOptions{
			UniqueID:               "app.kitehop.desktop",
			OnSecondInstanceLaunch: func(application.SecondInstanceData) { w.show() },
		}
	}
	app := application.New(options)
	w.app = app
	app.Window.OnCreate(w.bind)
	watchTray, stopNotifications := w.menu(ctx, packaged)
	app.OnShutdown(func() {
		cancel()
		if v := w.current.Load(); v != nil {
			w.close(v)
			if runtime.GOOS == "windows" {
				if win, ok := w.app.Window.GetByName(mainWindow); ok {
					closeWebPanel(win.NativeWindow())
				}
			}
		}
		stopNotifications()
	})
	if runtime.GOOS == "darwin" && !smoke {
		app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) { w.show() })
	}
	start := sync.OnceFunc(func() {
		if !smoke {
			w.startCaptureKey() // publish capabilities before the window loop starts
			transport := browser.LocalTransport(dir)
			context.AfterFunc(ctx, transport.CloseIdleConnections)
			w.clipboard = clipboard.New(ctx, dir, transport, boardFactory)
		}
		go w.run(ctx)
		if !smoke {
			go watchTray()
			w.show()
			return
		}
		if err := w.check(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "KiteHop smoke failed:", err)
			cancel()
			os.Exit(1)
		}
		fmt.Println("PASS: two native windows loaded and released, fresh sessions, device still running")
		app.Quit()
	})
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) { go start() })
	if err := app.Run(); err != nil {
		return errors.New(tr("desktop startup failed", "无法打开桌面应用"))
	}
	return nil
}
