package main

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBrowserCommand(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	assets, dir := t.TempDir(), t.TempDir()
	if err := run(ctx, assets, dir, io.Discard); err == nil {
		t.Fatal("allowed missing index.html")
	}
	if err := os.WriteFile(filepath.Join(assets, "index.html"), []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	in, out := io.Pipe()
	defer in.Close()
	done := make(chan error, 1)
	go func() { done <- run(ctx, assets, dir, out); out.Close() }()
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(strings.TrimSpace(line))
	if err != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" || !strings.HasPrefix(u.Fragment, "token=") {
		t.Fatal("no local login address")
	}
	u.Fragment = ""
	client := http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(u.String())
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || string(b) != "ready" {
		t.Fatal("could not open the supplied assets")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("window still running")
	}
	if _, err := os.Stat(filepath.Join(dir, "local")); !os.IsNotExist(err) {
		t.Fatal("command started a service")
	}
}
