// Command kitehop-web serves a local browser window for an existing KiteHop service.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/kitehop-app/kitehop/internal/browser"
)

func main() {
	assets := flag.String("assets", "web/dist", "directory with the built web interface")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *assets, os.Getenv("KITEHOP_DIR"), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "kitehop-web:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, assets, dir string, out io.Writer) error {
	root, err := os.OpenRoot(assets)
	if err != nil {
		return errors.New("check the web assets directory")
	}
	defer root.Close()
	s, err := browser.Start(ctx, dir, root.FS())
	if err != nil {
		return errors.New("cannot open the local interface, check the assets and loopback access")
	}
	if _, err := fmt.Fprintln(out, s.URL()); err != nil {
		s.Close()
		return errors.New("cannot display the local address")
	}
	<-s.Done()
	if err := s.Close(); err != nil {
		return errors.New("local interface stopped unexpectedly")
	}
	return nil
}
