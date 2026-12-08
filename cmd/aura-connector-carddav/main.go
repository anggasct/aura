package main

import (
	"context"
	"flag"
	"os"
	"os/signal"
	"syscall"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/carddav/connector"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	fs := flag.NewFlagSet("aura-connector-carddav", flag.ContinueOnError)
	baseURL := fs.String("base-url", "", "CardDAV server base HTTPS URL")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	svc, err := connector.New(*baseURL)
	if err != nil {
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := wire.Serve(ctx, os.Stdin, os.Stdout, svc); err != nil {
		return 1
	}
	return 0
}
