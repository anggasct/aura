package appchannel

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/relayproto"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	DefaultListenAddress      = "127.0.0.1:8285"
	DefaultPairingCodeTTL     = 5 * time.Minute
	MinPairingCodeTTL         = time.Minute
	MaxPairingCodeTTL         = 15 * time.Minute
	DefaultPairingRequestTTL  = 10 * time.Minute
	MinPairingRequestTTL      = time.Minute
	MaxPairingRequestTTL      = 30 * time.Minute
	DefaultDeviceIdleExpiry   = 720 * time.Hour
	MinDeviceIdleExpiry       = 24 * time.Hour
	MaxDeviceIdleExpiry       = 8760 * time.Hour
	DefaultTokenRotationGrace = 5 * time.Minute
	MinTokenRotationGrace     = time.Minute
	MaxTokenRotationGrace     = 15 * time.Minute
	DefaultMaxDevices         = 16
	MaxDevicesCeiling         = 64
	DefaultMaxWSPerDevice     = 2
	MaxWSPerDeviceCeiling     = 4
	DefaultMaxUploadBytes     = 25 << 20
	MinUploadBytes            = 1 << 20
	MaxUploadBytesCeiling     = 25 << 20
	DefaultRequestsPerMinute  = 120
	MinRequestsPerMinute      = 10
	MaxRequestsPerMinute      = 6000
	DefaultKeepaliveInterval  = 15 * time.Second
	MinKeepaliveInterval      = 5 * time.Second
	MaxKeepaliveInterval      = time.Minute

	DefaultRelayReconnectMinBackoff  = time.Second
	MinRelayReconnectMinBackoff      = 500 * time.Millisecond
	MaxRelayReconnectMinBackoff      = 30 * time.Second
	DefaultRelayReconnectMaxBackoff  = 30 * time.Second
	MinRelayReconnectMaxBackoff      = 5 * time.Second
	MaxRelayReconnectMaxBackoff      = 5 * time.Minute
	DefaultRelayMaxConcurrentClients = 8
	MinRelayMaxConcurrentClients     = 1
	MaxRelayMaxConcurrentClients     = 16
)

var (
	DefaultPublicRelayURL = ""
	OfficialServicesHost  = ""
)

func EffectiveOfficialServicesHost() string {
	if h := strings.TrimSpace(OfficialServicesHost); h != "" {
		return h
	}
	raw := strings.TrimSpace(DefaultPublicRelayURL)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(u.Host)
}

func OfficialRelayURL() string {
	if raw := strings.TrimSpace(DefaultPublicRelayURL); raw != "" {
		return raw
	}
	if host := strings.TrimSpace(OfficialServicesHost); host != "" {
		return "wss://" + host
	}
	return ""
}

func OfficialInstallPageURL() string {
	if host := EffectiveOfficialServicesHost(); host != "" {
		return "https://" + host + "/p"
	}
	return ""
}

func DerivePushGatewayURL(relayURL string) string {
	raw := strings.TrimSpace(relayURL)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || strings.TrimSpace(u.Host) == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "wss", "https":
		scheme = "https"
	case "ws", "http":
		scheme = "http"
	default:
		return ""
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	return scheme + "://" + u.Host + path
}

func EffectivePushGatewayURL(cfg *Config) string {
	if cfg == nil || !cfg.Push.GatewayAllowed {
		return ""
	}
	if cfg.Relay.Enabled {
		if derived := DerivePushGatewayURL(cfg.Relay.URL); derived != "" {
			return derived
		}
	}
	if host := EffectiveOfficialServicesHost(); host != "" {
		return "https://" + host
	}
	return DerivePushGatewayURL(cfg.Relay.URL)
}

type RelayConfig struct {
	Enabled              bool               `json:"enabled"`
	URL                  string             `json:"url"`
	ReconnectMinBackoff  configkit.Duration `json:"reconnect_min_backoff"`
	ReconnectMaxBackoff  configkit.Duration `json:"reconnect_max_backoff"`
	MaxConcurrentClients int                `json:"max_concurrent_clients"`
}

func DefaultRelayConfig() RelayConfig {
	return RelayConfig{
		Enabled:              false,
		URL:                  OfficialRelayURL(),
		ReconnectMinBackoff:  configkit.Duration(DefaultRelayReconnectMinBackoff),
		ReconnectMaxBackoff:  configkit.Duration(DefaultRelayReconnectMaxBackoff),
		MaxConcurrentClients: DefaultRelayMaxConcurrentClients,
	}
}

type APNsPushConfig struct {
	Enabled       bool       `json:"enabled"`
	KeyID         string     `json:"key_id"`
	TeamID        string     `json:"team_id"`
	BundleID      string     `json:"bundle_id"`
	PrivateKeyRef secret.Ref `json:"private_key_ref"`
	Sandbox       bool       `json:"sandbox"`
}

type FCMPushConfig struct {
	Enabled           bool       `json:"enabled"`
	ProjectID         string     `json:"project_id"`
	ServiceAccountRef secret.Ref `json:"service_account_ref"`
}

type PushConfig struct {
	GatewayAllowed bool           `json:"gateway_allowed"`
	APNs           APNsPushConfig `json:"apns"`
	FCM            FCMPushConfig  `json:"fcm"`
}

type Config struct {
	Enabled            bool               `json:"enabled"`
	ListenAddress      string             `json:"listen_address"`
	PublicBaseURL      string             `json:"public_base_url"`
	PhoneAddress       string             `json:"phone_address"`
	TLSCertFile        string             `json:"tls_cert_file"`
	TLSKeyFile         string             `json:"tls_key_file"`
	PairingCodeTTL     configkit.Duration `json:"pairing_code_ttl"`
	PairingRequestTTL  configkit.Duration `json:"pairing_request_ttl"`
	DeviceIdleExpiry   configkit.Duration `json:"device_idle_expiry"`
	TokenRotationGrace configkit.Duration `json:"token_rotation_grace"`
	MaxDevices         int                `json:"max_devices"`
	MaxWSPerDevice     int                `json:"max_ws_per_device"`
	MaxUploadBytes     int64              `json:"max_upload_bytes"`
	RequestsPerMinute  int                `json:"requests_per_minute"`
	KeepaliveInterval  configkit.Duration `json:"keepalive_interval"`
	Push               PushConfig         `json:"push"`
	Relay              RelayConfig        `json:"relay"`
}

func Default() Config {
	return Config{
		ListenAddress:      DefaultListenAddress,
		PairingCodeTTL:     configkit.Duration(DefaultPairingCodeTTL),
		PairingRequestTTL:  configkit.Duration(DefaultPairingRequestTTL),
		DeviceIdleExpiry:   configkit.Duration(DefaultDeviceIdleExpiry),
		TokenRotationGrace: configkit.Duration(DefaultTokenRotationGrace),
		MaxDevices:         DefaultMaxDevices,
		MaxWSPerDevice:     DefaultMaxWSPerDevice,
		MaxUploadBytes:     DefaultMaxUploadBytes,
		RequestsPerMinute:  DefaultRequestsPerMinute,
		KeepaliveInterval:  configkit.Duration(DefaultKeepaliveInterval),
		Push:               PushConfig{GatewayAllowed: true},
		Relay:              DefaultRelayConfig(),
	}
}

func isLoopbackURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	return isLoopbackHost(u.Hostname())
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("", "must not be nil")
	}
	var problems []error
	if err := configkit.ValidateListenAddress("listen_address", c.ListenAddress); err != nil {
		problems = append(problems, err)
	}
	hasCert := strings.TrimSpace(c.TLSCertFile) != ""
	hasKey := strings.TrimSpace(c.TLSKeyFile) != ""
	if hasCert != hasKey {
		problems = append(problems, configkit.Invalid("tls_cert_file", "tls_cert_file and tls_key_file must both be set when direct TLS is enabled"))
	}
	if rawURL := strings.TrimSpace(c.PublicBaseURL); rawURL != "" {
		canonical, err := appdevice.CanonicalPublicBaseURL(rawURL)
		if err != nil {
			problems = append(problems, configkit.Invalid("public_base_url", err.Error()))
		} else if parsed, parseErr := url.Parse(canonical); parseErr == nil {
			if parsed.Scheme == "http" {
				if hasCert || hasKey {
					problems = append(problems, configkit.Invalid("public_base_url", "must use https when tls_cert_file and tls_key_file are configured"))
				} else if !isLoopbackHost(parsed.Hostname()) {
					problems = append(problems, configkit.Invalid("public_base_url", "http scheme is only allowed for loopback hosts"))
				}
			}
		}
	} else if c.Enabled && !c.Relay.Enabled {
		problems = append(problems, configkit.Invalid("public_base_url", "is required when channels.app.enabled is true"))
	}
	if rawPhone := strings.TrimSpace(c.PhoneAddress); rawPhone != "" {
		canonical, err := appdevice.CanonicalPublicBaseURL(rawPhone)
		if err != nil {
			problems = append(problems, configkit.Invalid("phone_address", err.Error()))
		} else if parsed, parseErr := url.Parse(canonical); parseErr != nil || parsed.Scheme != "https" {
			problems = append(problems, configkit.Invalid("phone_address", "must use https scheme"))
		}
	}

	if d := time.Duration(c.PairingCodeTTL); d < MinPairingCodeTTL || d > MaxPairingCodeTTL {
		problems = append(problems, configkit.Invalid("pairing_code_ttl", fmt.Sprintf("must be between %s and %s", MinPairingCodeTTL, MaxPairingCodeTTL)))
	}
	if d := time.Duration(c.PairingRequestTTL); d < MinPairingRequestTTL || d > MaxPairingRequestTTL {
		problems = append(problems, configkit.Invalid("pairing_request_ttl", fmt.Sprintf("must be between %s and %s", MinPairingRequestTTL, MaxPairingRequestTTL)))
	}
	if d := time.Duration(c.DeviceIdleExpiry); d < MinDeviceIdleExpiry || d > MaxDeviceIdleExpiry {
		problems = append(problems, configkit.Invalid("device_idle_expiry", fmt.Sprintf("must be between %s and %s", MinDeviceIdleExpiry, MaxDeviceIdleExpiry)))
	}
	if d := time.Duration(c.TokenRotationGrace); d < MinTokenRotationGrace || d > MaxTokenRotationGrace {
		problems = append(problems, configkit.Invalid("token_rotation_grace", fmt.Sprintf("must be between %s and %s", MinTokenRotationGrace, MaxTokenRotationGrace)))
	}
	if c.MaxDevices < 1 || c.MaxDevices > MaxDevicesCeiling {
		problems = append(problems, configkit.Invalid("max_devices", fmt.Sprintf("must be between 1 and %d", MaxDevicesCeiling)))
	}
	if c.MaxWSPerDevice < 1 || c.MaxWSPerDevice > MaxWSPerDeviceCeiling {
		problems = append(problems, configkit.Invalid("max_ws_per_device", fmt.Sprintf("must be between 1 and %d", MaxWSPerDeviceCeiling)))
	}
	if c.MaxUploadBytes < MinUploadBytes || c.MaxUploadBytes > MaxUploadBytesCeiling {
		problems = append(problems, configkit.Invalid("max_upload_bytes", fmt.Sprintf("must be between %d and %d", MinUploadBytes, MaxUploadBytesCeiling)))
	}
	if c.RequestsPerMinute < MinRequestsPerMinute || c.RequestsPerMinute > MaxRequestsPerMinute {
		problems = append(problems, configkit.Invalid("requests_per_minute", fmt.Sprintf("must be between %d and %d", MinRequestsPerMinute, MaxRequestsPerMinute)))
	}
	if d := time.Duration(c.KeepaliveInterval); d < MinKeepaliveInterval || d > MaxKeepaliveInterval {
		problems = append(problems, configkit.Invalid("keepalive_interval", fmt.Sprintf("must be between %s and %s", MinKeepaliveInterval, MaxKeepaliveInterval)))
	}

	if c.Push.APNs.Enabled {
		if strings.TrimSpace(c.Push.APNs.KeyID) == "" {
			problems = append(problems, configkit.Invalid("push.apns.key_id", "is required when APNs push is enabled"))
		}
		if strings.TrimSpace(c.Push.APNs.TeamID) == "" {
			problems = append(problems, configkit.Invalid("push.apns.team_id", "is required when APNs push is enabled"))
		}
		if strings.TrimSpace(c.Push.APNs.BundleID) == "" {
			problems = append(problems, configkit.Invalid("push.apns.bundle_id", "is required when APNs push is enabled"))
		}
		if err := validateSecretRef("push.apns.private_key_ref", c.Push.APNs.PrivateKeyRef); err != nil {
			problems = append(problems, err)
		}
	} else if !c.Push.APNs.PrivateKeyRef.IsZero() {
		if err := validateSecretRef("push.apns.private_key_ref", c.Push.APNs.PrivateKeyRef); err != nil {
			problems = append(problems, err)
		}
	}

	if c.Push.FCM.Enabled {
		if strings.TrimSpace(c.Push.FCM.ProjectID) == "" {
			problems = append(problems, configkit.Invalid("push.fcm.project_id", "is required when FCM push is enabled"))
		}
		if err := validateSecretRef("push.fcm.service_account_ref", c.Push.FCM.ServiceAccountRef); err != nil {
			problems = append(problems, err)
		}
	} else if !c.Push.FCM.ServiceAccountRef.IsZero() {
		if err := validateSecretRef("push.fcm.service_account_ref", c.Push.FCM.ServiceAccountRef); err != nil {
			problems = append(problems, err)
		}
	}

	if err := c.Relay.Validate(); err != nil {
		problems = append(problems, err)
	}

	return errors.Join(problems...)
}

func (r *RelayConfig) Validate() error {
	if r == nil {
		return configkit.Invalid("relay", "must not be nil")
	}
	var problems []error
	minBackoff := time.Duration(r.ReconnectMinBackoff)
	maxBackoff := time.Duration(r.ReconnectMaxBackoff)
	if minBackoff < MinRelayReconnectMinBackoff || minBackoff > MaxRelayReconnectMinBackoff {
		problems = append(problems, configkit.Invalid("relay.reconnect_min_backoff", fmt.Sprintf("must be between %s and %s", MinRelayReconnectMinBackoff, MaxRelayReconnectMinBackoff)))
	}
	if maxBackoff < MinRelayReconnectMaxBackoff || maxBackoff > MaxRelayReconnectMaxBackoff {
		problems = append(problems, configkit.Invalid("relay.reconnect_max_backoff", fmt.Sprintf("must be between %s and %s", MinRelayReconnectMaxBackoff, MaxRelayReconnectMaxBackoff)))
	}
	if minBackoff > 0 && maxBackoff > 0 && minBackoff > maxBackoff {
		problems = append(problems, configkit.Invalid("relay.reconnect_min_backoff", "must not exceed relay.reconnect_max_backoff"))
	}
	if r.MaxConcurrentClients < MinRelayMaxConcurrentClients || r.MaxConcurrentClients > MaxRelayMaxConcurrentClients {
		problems = append(problems, configkit.Invalid("relay.max_concurrent_clients", fmt.Sprintf("must be between %d and %d", MinRelayMaxConcurrentClients, MaxRelayMaxConcurrentClients)))
	}
	rawURL := strings.TrimSpace(r.URL)
	if r.Enabled && rawURL == "" {
		problems = append(problems, configkit.Invalid("relay.url", "is required when channels.app.relay.enabled is true"))
	}
	if rawURL != "" {
		u, err := url.Parse(rawURL)
		if err != nil {
			problems = append(problems, configkit.Invalid("relay.url", "must be a valid websocket URL"))
		} else {
			scheme := strings.ToLower(u.Scheme)
			host := strings.TrimSpace(u.Hostname())
			switch {
			case scheme != "wss" && scheme != "ws":
				problems = append(problems, configkit.Invalid("relay.url", "must use wss:// scheme"))
			case host == "":
				problems = append(problems, configkit.Invalid("relay.url", "must include a host"))
			case u.User != nil:
				problems = append(problems, configkit.Invalid("relay.url", "must not contain credentials"))
			case u.RawQuery != "" || u.Fragment != "":
				problems = append(problems, configkit.Invalid("relay.url", "must not contain query or fragment"))
			case scheme == "ws" && !isLoopbackHost(host):
				problems = append(problems, configkit.Invalid("relay.url", "ws:// scheme is only allowed for loopback hosts"))
			}
		}
	}
	return errors.Join(problems...)
}

func matchesCanonicalRelayURL(rawA, rawB string) bool {
	a := strings.TrimSpace(rawA)
	b := strings.TrimSpace(rawB)
	if a == "" || b == "" {
		return false
	}
	hostA, errA := relayproto.CanonicalHostPort(a)
	hostB, errB := relayproto.CanonicalHostPort(b)
	if errA == nil && errB == nil {
		return hostA == hostB
	}
	return strings.EqualFold(strings.TrimRight(a, "/"), strings.TrimRight(b, "/"))
}

func validateSecretRef(field string, ref secret.Ref) error {
	if ref.IsZero() {
		return configkit.Invalid(field, "must be an env:// or file:// secret reference")
	}
	parsed := ref.Reference()
	if parsed.Env == "" && parsed.File == "" {
		return configkit.Invalid(field, "must use env:// or file:// scheme")
	}
	return nil
}
