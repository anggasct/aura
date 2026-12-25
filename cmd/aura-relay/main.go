package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/anggasct/aura/internal/platform/logging"
	"github.com/anggasct/aura/internal/platform/relayserver"
)

type stringListFlag []string

func (f *stringListFlag) String() string {
	return strings.Join(*f, ",")
}

func (f *stringListFlag) Set(val string) error {
	for token := range strings.SplitSeq(val, ",") {
		trimmed := strings.TrimSpace(token)
		if trimmed != "" {
			*f = append(*f, trimmed)
		}
	}
	return nil
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func parseConfig(args []string, errOut io.Writer) (cfg relayserver.Config, logLevel, logFormat string, err error) {
	fs := flag.NewFlagSet("aura-relay", flag.ContinueOnError)
	fs.SetOutput(errOut)
	cfg = relayserver.DefaultConfig()
	var publicHosts, trustedProxies, appCertSHA256 stringListFlag

	fs.StringVar(&cfg.ListenAddr, "listen", cfg.ListenAddr, "address to listen on for relay traffic")
	fs.Var(&publicHosts, "public-host", "canonical public hostname[:port] allowed for relay traffic (repeatable)")
	fs.StringVar(&cfg.MetricsListenAddr, "metrics-listen", cfg.MetricsListenAddr, "loopback address for Prometheus metrics (empty to disable)")
	fs.IntVar(&cfg.MaxDaemons, "max-daemons", cfg.MaxDaemons, "maximum concurrent online daemons")
	fs.IntVar(&cfg.MaxDaemonsPerIP, "max-daemons-per-ip", cfg.MaxDaemonsPerIP, "maximum concurrent daemons per source IP or IPv6 /64")
	fs.IntVar(&cfg.MaxSessionsPerDaemon, "max-sessions-per-daemon", cfg.MaxSessionsPerDaemon, "maximum concurrent client sessions per daemon")
	fs.IntVar(&cfg.MaxFrameBytes, "max-frame-bytes", cfg.MaxFrameBytes, "maximum frame size in bytes")
	fs.Int64Var(&cfg.RateBytesPerSec, "rate-bytes-per-sec", cfg.RateBytesPerSec, "sustained per-route bandwidth limit in bytes/sec")
	fs.Int64Var(&cfg.BurstBytes, "burst-bytes", cfg.BurstBytes, "per-route bandwidth burst in bytes")
	fs.IntVar(&cfg.PoWAutoThreshold, "pow-auto-threshold", cfg.PoWAutoThreshold, "online daemon threshold that activates adaptive proof-of-work")
	fs.StringVar(&cfg.ClientIPHeader, "client-ip-header", "", "HTTP header containing the client IP (honored only from --trusted-proxies)")
	fs.Var(&trustedProxies, "trusted-proxies", "CIDR or IP list of trusted reverse proxies allowed to set --client-ip-header (repeatable)")
	fs.StringVar(&cfg.AppURL, "app-url", "", "HTTPS download URL shown on the static /p install page")
	fs.Var(&appCertSHA256, "app-cert-sha256", "Android signing certificate SHA-256 fingerprint for /.well-known/assetlinks.json (repeatable)")
	fs.StringVar(&cfg.PushCredentialsFile, "push-credentials", "", "path to Firebase service account JSON file (enables encrypted push gateway with --push-secret-file)")
	fs.StringVar(&cfg.PushSecretFile, "push-secret-file", "", "path to file containing 1 or 2 32-byte push handle secrets for rotation")
	fs.IntVar(&cfg.PushGlobalPerMinute, "push-global-per-minute", cfg.PushGlobalPerMinute, "global push gateway deliveries per minute cap")
	fs.StringVar(&logLevel, "log-level", "info", "log level (debug, info, warn, error)")
	fs.StringVar(&logFormat, "log-format", "json", "log format (text, json)")

	if err := fs.Parse(args); err != nil {
		return cfg, "", "", err
	}
	cfg.PublicHosts = publicHosts
	cfg.TrustedProxies = trustedProxies
	cfg.AppCertSHA256 = appCertSHA256
	if err := cfg.Validate(); err != nil {
		return cfg, "", "", err
	}
	return cfg, logLevel, logFormat, nil
}

func run(args []string) int {
	cfg, logLevel, logFormat, err := parseConfig(args, os.Stderr)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "aura-relay: %v\n", err)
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

	logger.InfoContext(ctx, "starting aura relay server", "listen", cfg.ListenAddr, "metrics_listen", cfg.MetricsListenAddr, "public_hosts", cfg.PublicHosts, "push_gateway_enabled", srv.PushEnabled())
	if err := srv.Run(ctx); err != nil {
		logger.ErrorContext(ctx, "relay server exited with error", "error", err)
		return 1
	}
	return 0
}
