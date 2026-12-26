// discover-demo advertises a temporary TCP listener and prints LAN peers.
// It accepts and closes connections without reading or sending application data.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/kitehop-app/kitehop/internal/discovery"
)

func main() {
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	port := flag.Int("port", 0, "TCP port to advertise (0 selects a free port)")
	iface := flag.String("interface", "", "use only this network interface (default: automatic)")
	flag.Parse()
	if err := run(*port, *iface); err != nil {
		log.Fatal(err)
	}
}

func run(port int, iface string) error {
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return err
	}
	defer ln.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				cancel()
				return
			}
			conn.Close()
		}
	}()
	cfg := discovery.Config{Port: uint16(ln.Addr().(*net.TCPAddr).Port), Interface: iface}
	log.Printf("listening on TCP %d; press Ctrl+C to stop", cfg.Port)
	return cfg.Run(ctx, func(e discovery.Event) {
		log.Printf("%s instance=%q host=%q v=%q addresses=%v", e.Kind, e.Instance, e.Host, e.Version, e.Addresses)
	})
}
