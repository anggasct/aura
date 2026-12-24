package relayserver

import (
	"log/slog"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/relayproto"
)

const (
	DefaultListenAddr           = ":8443"
	DefaultMetricsListenAddr    = "127.0.0.1:9100"
	DefaultMaxDaemons           = 10000
	DefaultMaxDaemonsPerIP      = 16
	DefaultMaxSessionsPerDaemon = 8
	DefaultMaxFrameBytes        = relayproto.DefaultMaxFrameBytes
	DefaultRateBytesPerSec      = 1 << 20
	DefaultBurstBytes           = 4 << 20
	DefaultIdleTimeout          = 90 * time.Second
	DefaultHeartbeatInterval    = 25 * time.Second
	DefaultHandshakeTimeout     = 10 * time.Second
	DefaultClientConnectTimeout = 5 * time.Second
	DefaultSessionQueueFrames   = 32
	DefaultPoWAutoThreshold     = 500
	DefaultPoWPerIPBurst        = 30
	DefaultPoWBitsBase          = 16
	DefaultPoWBitsMax           = 20
)

type Config struct {
	ListenAddr           string
	PublicHost           string
	MetricsListenAddr    string
	MaxDaemons           int
	MaxDaemonsPerIP      int
	MaxSessionsPerDaemon int
	MaxFrameBytes        int
	RateBytesPerSec      int64
	BurstBytes           int64
	IdleTimeout          time.Duration
	HeartbeatInterval    time.Duration
	HandshakeTimeout     time.Duration
	ClientConnectTimeout time.Duration
	SessionQueueFrames   int
	PoWAutoThreshold     int
	PoWPerIPBurst        int
	PoWBitsBase          int
	PoWForcedBits        int
	TrustProxyHeaders    bool
	Logger               *slog.Logger
}

func DefaultConfig() Config {
	return Config{
		ListenAddr:           DefaultListenAddr,
		MetricsListenAddr:    DefaultMetricsListenAddr,
		MaxDaemons:           DefaultMaxDaemons,
		MaxDaemonsPerIP:      DefaultMaxDaemonsPerIP,
		MaxSessionsPerDaemon: DefaultMaxSessionsPerDaemon,
		MaxFrameBytes:        DefaultMaxFrameBytes,
		RateBytesPerSec:      DefaultRateBytesPerSec,
		BurstBytes:           DefaultBurstBytes,
		IdleTimeout:          DefaultIdleTimeout,
		HeartbeatInterval:    DefaultHeartbeatInterval,
		HandshakeTimeout:     DefaultHandshakeTimeout,
		ClientConnectTimeout: DefaultClientConnectTimeout,
		SessionQueueFrames:   DefaultSessionQueueFrames,
		PoWAutoThreshold:     DefaultPoWAutoThreshold,
		PoWPerIPBurst:        DefaultPoWPerIPBurst,
		PoWBitsBase:          DefaultPoWBitsBase,
	}
}

func (c *Config) withDefaults() Config {
	out := *c
	if strings.TrimSpace(out.ListenAddr) == "" {
		out.ListenAddr = DefaultListenAddr
	}
	if out.MaxDaemons <= 0 {
		out.MaxDaemons = DefaultMaxDaemons
	}
	if out.MaxDaemonsPerIP <= 0 {
		out.MaxDaemonsPerIP = DefaultMaxDaemonsPerIP
	}
	if out.MaxSessionsPerDaemon <= 0 {
		out.MaxSessionsPerDaemon = DefaultMaxSessionsPerDaemon
	}
	if out.MaxFrameBytes <= 0 {
		out.MaxFrameBytes = DefaultMaxFrameBytes
	}
	if out.RateBytesPerSec <= 0 {
		out.RateBytesPerSec = DefaultRateBytesPerSec
	}
	if out.BurstBytes <= 0 {
		out.BurstBytes = DefaultBurstBytes
	}
	if out.IdleTimeout <= 0 {
		out.IdleTimeout = DefaultIdleTimeout
	}
	if out.HeartbeatInterval <= 0 {
		out.HeartbeatInterval = DefaultHeartbeatInterval
	}
	if out.HandshakeTimeout <= 0 {
		out.HandshakeTimeout = DefaultHandshakeTimeout
	}
	if out.ClientConnectTimeout <= 0 {
		out.ClientConnectTimeout = DefaultClientConnectTimeout
	}
	if out.SessionQueueFrames <= 0 {
		out.SessionQueueFrames = DefaultSessionQueueFrames
	}
	if out.PoWAutoThreshold <= 0 {
		out.PoWAutoThreshold = DefaultPoWAutoThreshold
	}
	if out.PoWPerIPBurst <= 0 {
		out.PoWPerIPBurst = DefaultPoWPerIPBurst
	}
	if out.PoWBitsBase <= 0 {
		out.PoWBitsBase = DefaultPoWBitsBase
	}
	if out.Logger == nil {
		out.Logger = slog.New(slog.DiscardHandler)
	}
	return out
}

func (c *Config) Validate() error {
	if c == nil {
		return errNew(ErrorCodeInvalidArgument, "relay server config must not be nil")
	}
	if strings.TrimSpace(c.PublicHost) == "" {
		return errNew(ErrorCodeInvalidArgument, "public host is required")
	}
	if _, err := relayproto.CanonicalHostPort(c.PublicHost); err != nil {
		return errWrap(ErrorCodeInvalidArgument, "invalid public host", err)
	}
	if c.MaxFrameBytes < relayproto.DaemonFrameHeaderSize+64 {
		return errNew(ErrorCodeInvalidArgument, "max frame bytes is too small")
	}
	if c.PoWForcedBits < 0 || c.PoWForcedBits > relayproto.MaxPoWBits {
		return errNew(ErrorCodeInvalidArgument, "pow forced bits out of range")
	}
	return nil
}
