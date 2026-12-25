package relayserver

import (
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/relayproto"
)

const (
	DefaultListenAddr            = ":8443"
	DefaultMetricsListenAddr     = "127.0.0.1:9100"
	DefaultMaxDaemons            = 10000
	DefaultMaxDaemonsPerIP       = 16
	DefaultMaxSessionsPerDaemon  = 8
	DefaultMaxFrameBytes         = relayproto.DefaultMaxFrameBytes
	DefaultRateBytesPerSec       = 1 << 20
	DefaultBurstBytes            = 4 << 20
	DefaultIdleTimeout           = 90 * time.Second
	DefaultHeartbeatInterval     = 25 * time.Second
	DefaultHandshakeTimeout      = 10 * time.Second
	DefaultClientConnectTimeout  = 5 * time.Second
	DefaultSessionQueueFrames    = 32
	DefaultPoWAutoThreshold      = 500
	DefaultPoWPerIPBurst         = 30
	DefaultPoWBitsBase           = 16
	DefaultPoWBitsMax            = 20
	DefaultHTTPReadHeaderTimeout = 5 * time.Second
	DefaultHTTPIdleTimeout       = 60 * time.Second
	DefaultHTTPBodyReadTimeout   = 5 * time.Second
	DefaultAppPackageName        = "dev.aura.mobile"
	DefaultPushGlobalPerMinute   = 10000
	DefaultPushMaxNonceEntries   = 65536
)

type Config struct {
	ListenAddr            string
	PublicHost            string
	PublicHosts           []string
	MetricsListenAddr     string
	MaxDaemons            int
	MaxDaemonsPerIP       int
	MaxSessionsPerDaemon  int
	MaxFrameBytes         int
	RateBytesPerSec       int64
	BurstBytes            int64
	IdleTimeout           time.Duration
	HeartbeatInterval     time.Duration
	HandshakeTimeout      time.Duration
	ClientConnectTimeout  time.Duration
	SessionQueueFrames    int
	PoWAutoThreshold      int
	PoWPerIPBurst         int
	PoWBitsBase           int
	PoWForcedBits         int
	ClientIPHeader        string
	TrustedProxies        []string
	AppURL                string
	AppCertSHA256         []string
	AppPackageName        string
	HTTPReadHeaderTimeout time.Duration
	HTTPIdleTimeout       time.Duration
	HTTPBodyReadTimeout   time.Duration
	PushCredentialsFile   string
	PushSecretFile        string
	PushGlobalPerMinute   int
	PushMaxNonceEntries   int
	PushFCMBaseURL        string
	PushFCMTokenURI       string
	PushHTTPClient        *http.Client
	PushClock             func() time.Time
	Logger                *slog.Logger
}

func DefaultConfig() Config {
	return Config{
		ListenAddr:            DefaultListenAddr,
		MetricsListenAddr:     DefaultMetricsListenAddr,
		MaxDaemons:            DefaultMaxDaemons,
		MaxDaemonsPerIP:       DefaultMaxDaemonsPerIP,
		MaxSessionsPerDaemon:  DefaultMaxSessionsPerDaemon,
		MaxFrameBytes:         DefaultMaxFrameBytes,
		RateBytesPerSec:       DefaultRateBytesPerSec,
		BurstBytes:            DefaultBurstBytes,
		IdleTimeout:           DefaultIdleTimeout,
		HeartbeatInterval:     DefaultHeartbeatInterval,
		HandshakeTimeout:      DefaultHandshakeTimeout,
		ClientConnectTimeout:  DefaultClientConnectTimeout,
		SessionQueueFrames:    DefaultSessionQueueFrames,
		PoWAutoThreshold:      DefaultPoWAutoThreshold,
		PoWPerIPBurst:         DefaultPoWPerIPBurst,
		PoWBitsBase:           DefaultPoWBitsBase,
		AppPackageName:        DefaultAppPackageName,
		HTTPReadHeaderTimeout: DefaultHTTPReadHeaderTimeout,
		HTTPIdleTimeout:       DefaultHTTPIdleTimeout,
		HTTPBodyReadTimeout:   DefaultHTTPBodyReadTimeout,
		PushGlobalPerMinute:   DefaultPushGlobalPerMinute,
		PushMaxNonceEntries:   DefaultPushMaxNonceEntries,
	}
}

func (c *Config) withDefaults() Config {
	out := *c
	out.PublicHosts = slices.Clone(c.PublicHosts)
	out.TrustedProxies = slices.Clone(c.TrustedProxies)
	out.AppCertSHA256 = slices.Clone(c.AppCertSHA256)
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
	if strings.TrimSpace(out.AppPackageName) == "" {
		out.AppPackageName = DefaultAppPackageName
	}
	if out.HTTPReadHeaderTimeout <= 0 {
		out.HTTPReadHeaderTimeout = DefaultHTTPReadHeaderTimeout
	}
	if out.HTTPIdleTimeout <= 0 {
		out.HTTPIdleTimeout = DefaultHTTPIdleTimeout
	}
	if out.HTTPBodyReadTimeout <= 0 {
		out.HTTPBodyReadTimeout = DefaultHTTPBodyReadTimeout
	}
	if out.PushGlobalPerMinute <= 0 {
		out.PushGlobalPerMinute = DefaultPushGlobalPerMinute
	}
	if out.PushMaxNonceEntries <= 0 {
		out.PushMaxNonceEntries = DefaultPushMaxNonceEntries
	}
	if out.Logger == nil {
		out.Logger = slog.New(slog.DiscardHandler)
	}
	return out
}

func (c *Config) normalizedPublicHosts() ([]string, error) {
	rawList := make([]string, 0, len(c.PublicHosts)+1)
	if strings.TrimSpace(c.PublicHost) != "" {
		rawList = append(rawList, c.PublicHost)
	}
	rawList = append(rawList, c.PublicHosts...)
	if len(rawList) == 0 {
		return nil, errNew(ErrorCodeInvalidArgument, "at least one public host is required")
	}
	seen := make(map[string]struct{}, len(rawList))
	hosts := make([]string, 0, len(rawList))
	for _, raw := range rawList {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		canonical, err := relayproto.CanonicalHostPort(trimmed)
		if err != nil {
			return nil, errWrap(ErrorCodeInvalidArgument, "invalid public host", err)
		}
		if _, dup := seen[canonical]; !dup {
			seen[canonical] = struct{}{}
			hosts = append(hosts, canonical)
		}
	}
	if len(hosts) == 0 {
		return nil, errNew(ErrorCodeInvalidArgument, "at least one public host is required")
	}
	return hosts, nil
}

func parseTrustedProxies(rawList []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(rawList))
	for _, entry := range rawList {
		for token := range strings.SplitSeq(entry, ",") {
			trimmed := strings.TrimSpace(token)
			if trimmed == "" {
				continue
			}
			if strings.Contains(trimmed, "/") {
				p, err := netip.ParsePrefix(trimmed)
				if err != nil {
					return nil, errNew(ErrorCodeInvalidArgument, "invalid trusted proxy CIDR: "+trimmed)
				}
				if p.Addr().Is4In6() {
					bits := max(0, p.Bits()-96)
					p = netip.PrefixFrom(p.Addr().Unmap(), bits)
				}
				out = append(out, p.Masked())
				continue
			}
			addr, err := netip.ParseAddr(trimmed)
			if err != nil {
				return nil, errNew(ErrorCodeInvalidArgument, "invalid trusted proxy IP: "+trimmed)
			}
			addr = addr.Unmap()
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	return out, nil
}

func isValidHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := range len(name) {
		b := name[i]
		if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '-' || b == '_' {
			continue
		}
		return false
	}
	return true
}

func normalizeAppCertSHA256(rawList []string) ([]string, error) {
	seen := make(map[string]struct{}, len(rawList))
	out := make([]string, 0, len(rawList))
	for _, entry := range rawList {
		for token := range strings.SplitSeq(entry, ",") {
			trimmed := strings.TrimSpace(token)
			if trimmed == "" {
				continue
			}
			compact := strings.ReplaceAll(trimmed, ":", "")
			if len(compact) != 64 {
				return nil, errNew(ErrorCodeInvalidArgument, "app-cert-sha256 must be a 32-byte SHA-256 hex fingerprint")
			}
			rawBytes, err := hex.DecodeString(compact)
			if err != nil || len(rawBytes) != 32 {
				return nil, errNew(ErrorCodeInvalidArgument, "app-cert-sha256 contains invalid hex")
			}
			upper := strings.ToUpper(hex.EncodeToString(rawBytes))
			var b strings.Builder
			b.Grow(95)
			for i := 0; i < len(upper); i += 2 {
				if i > 0 {
					b.WriteByte(':')
				}
				b.WriteString(upper[i : i+2])
			}
			formatted := b.String()
			if _, dup := seen[formatted]; !dup {
				seen[formatted] = struct{}{}
				out = append(out, formatted)
			}
		}
	}
	return out, nil
}

func validateAppURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", errNew(ErrorCodeInvalidArgument, "app-url contains control characters")
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || strings.TrimSpace(u.Hostname()) == "" || u.User != nil {
		return "", errNew(ErrorCodeInvalidArgument, "app-url must be a valid https URL")
	}
	return u.String(), nil
}

func (c *Config) Validate() error {
	if c == nil {
		return errNew(ErrorCodeInvalidArgument, "relay server config must not be nil")
	}
	if _, err := c.normalizedPublicHosts(); err != nil {
		return err
	}
	if c.MaxFrameBytes < relayproto.DaemonFrameHeaderSize+64 {
		return errNew(ErrorCodeInvalidArgument, "max frame bytes is too small")
	}
	if c.PoWForcedBits < 0 || c.PoWForcedBits > relayproto.MaxPoWBits {
		return errNew(ErrorCodeInvalidArgument, "pow forced bits out of range")
	}
	proxies, err := parseTrustedProxies(c.TrustedProxies)
	if err != nil {
		return err
	}
	hdr := strings.TrimSpace(c.ClientIPHeader)
	if hdr != "" {
		if !isValidHeaderName(hdr) {
			return errNew(ErrorCodeInvalidArgument, "invalid client-ip-header name")
		}
		if len(proxies) == 0 {
			return errNew(ErrorCodeInvalidArgument, "client-ip-header requires at least one trusted-proxies CIDR")
		}
	}
	if _, err := validateAppURL(c.AppURL); err != nil {
		return err
	}
	if _, err := normalizeAppCertSHA256(c.AppCertSHA256); err != nil {
		return err
	}
	hasCreds := strings.TrimSpace(c.PushCredentialsFile) != ""
	hasSecret := strings.TrimSpace(c.PushSecretFile) != ""
	if hasCreds != hasSecret {
		return errNew(ErrorCodeInvalidArgument, "push-credentials and push-secret-file must both be set to enable push gateway")
	}
	if c.PushGlobalPerMinute < 0 {
		return errNew(ErrorCodeInvalidArgument, "push-global-per-minute must not be negative")
	}
	if c.PushMaxNonceEntries < 0 {
		return errNew(ErrorCodeInvalidArgument, "push-max-nonce-entries must not be negative")
	}
	return nil
}
