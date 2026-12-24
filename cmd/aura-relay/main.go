package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/anggasct/aura/internal/platform/logging"
	"github.com/anggasct/aura/internal/platform/relayserver"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	fs := flag.NewFlagSet("aura-relay", flag.ContinueOnError)
	cfg := relayserver.DefaultConfig()
	var logLevel, logFormat string

	fs.StringVar(&cfg.ListenAddr, "listen", cfg.ListenAddr, "address to listen on for relay traffic")
	fs.StringVar(&cfg.PublicHost, "public-host", "", "canonical public hostname[:port] for anti-cross-relay verification")
	fs.StringVar(&cfg.MetricsListenAddr, "metrics-listen", cfg.MetricsListenAddr, "loopback address for Prometheus metrics (empty to disable)")
	fs.IntVar(&cfg.MaxDaemons, "max-daemons", cfg.MaxDaemons, "maximum concurrent online daemons")
	fs.IntVar(&cfg.MaxDaemonsPerIP, "max-daemons-per-ip", cfg.MaxDaemonsPerIP, "maximum concurrent daemons per source IP")
	fs.IntVar(&cfg.MaxSessionsPerDaemon, "max-sessions-per-daemon", cfg.MaxSessionsPerDaemon, "maximum concurrent client sessions per daemon")
	fs.IntVar(&cfg.MaxFrameBytes, "max-frame-bytes", cfg.MaxFrameBytes, "maximum frame size in bytes")
	fs.Int64Var(&cfg.RateBytesPerSec, "rate-bytes-per-sec", cfg.RateBytesPerSec, "sustained per-route bandwidth limit in bytes/sec")
	fs.Int64Var(&cfg.BurstBytes, "burst-bytes", cfg.BurstBytes, "per-route bandwidth burst in bytes")
	fs.IntVar(&cfg.PoWAutoThreshold, "pow-auto-threshold", cfg.PoWAutoThreshold, "online daemon threshold that activates adaptive proof-of-work")
	fs.BoolVar(&cfg.TrustProxyHeaders, "trust-proxy-headers", false, "trust X-Forwarded-For from reverse proxy")
	fs.StringVar(&logLevel, "log-level", "info", "log level (debug, info, warn, error)")
	fs.StringVar(&logFormat, "log-format", "json", "log format (text, json)")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	logger, err := logging.New(logLevel, logFormat, os.Stderr)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "aura-relay: %v\n", err)
		return 2
	}
	cfg.Logger = logger

	srv, err := relayserver.New(&cfg)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "aura-relay: %v\n", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	logger.InfoContext(ctx, "starting aura relay server", "listen", cfg.ListenAddr, "metrics_listen", cfg.MetricsListenAddr)
	if err := srv.Run(ctx); err != nil {
		logger.ErrorContext(ctx, "relay server exited with error", "error", err)
		return 1
	}
	return 0
}
