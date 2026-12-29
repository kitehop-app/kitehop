package main

import (
	"context"
	"debug/buildinfo"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/kitehop-app/kitehop/internal/browser"
)

func running(ctx context.Context, dir string) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	transport := browser.LocalTransport(dir)
	defer transport.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/status", nil)
	if err != nil {
		return false
	}
	res, err := transport.RoundTrip(req)
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode == http.StatusOK
}

// Only a packaged installation may bootstrap its fixed sibling. The CLI
// serializes cold starts and owns the detached service; the shell never does.
func startService(ctx context.Context, dir, bin string) error {
	if running(ctx, dir) {
		return nil
	}
	p, err := companion(bin)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	// Listing chats starts the service without implicitly selecting a recipient.
	cmd := exec.CommandContext(ctx, p, "chats")
	background(cmd)
	if cmd.Run() != nil || !running(ctx, dir) {
		return errors.New(tr("could not start the device service, run kitehop run for details", "无法启动设备服务，请运行 kitehop run 查看原因"))
	}
	return nil
}

func companion(bin string) (string, error) {
	exe := "kitehop"
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	p := filepath.Join(bin, exe)
	invalid := errors.New(tr("install the matching KiteHop command beside the app", "请把配套的 KiteHop 命令行程序安装在应用旁"))
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() {
		return "", invalid
	}
	parent, err := os.Stat(bin)
	if err != nil || !trusted(info) || !trusted(parent) {
		return "", errors.New(tr("check the owner and write permissions of the KiteHop command and its directory", "请检查 KiteHop 命令行程序和所在目录的所有者及写入权限"))
	}
	infoCLI, err := buildinfo.ReadFile(p)
	if err != nil || infoCLI.Path != "github.com/kitehop-app/kitehop/cmd/kitehop" {
		return "", invalid
	}
	return p, nil
}
