package registry

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/egress"
)

const (
	DefaultIndexURL        = "https://raw.githubusercontent.com/anggasct/aura-registry/main/index.json"
	DefaultCacheTTL        = configkit.Duration(15 * time.Minute)
	MaxCacheTTL            = configkit.Duration(24 * time.Hour)
	DefaultRequestTimeout  = configkit.Duration(30 * time.Second)
	MinRequestTimeout      = configkit.Duration(5 * time.Second)
	MaxRequestTimeout      = configkit.Duration(5 * time.Minute)
	DefaultMaxIndexBytes   = int64(2 << 20)
	MinMaxIndexBytes       = int64(64 << 10)
	MaxMaxIndexBytes       = int64(16 << 20)
	DefaultMaxArchiveBytes = int64(64 << 20)
	MinMaxArchiveBytes     = int64(1 << 20)
	MaxMaxArchiveBytes     = int64(128 << 20)
)

var dnsHostnamePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)

type Config struct {
	Enabled              bool               `json:"enabled"`
	IndexURL             string             `json:"index_url"`
	SignatureURL         string             `json:"signature_url,omitempty"`
	PublicKeys           []PublicKey        `json:"public_keys,omitempty"`
	AllowedDownloadHosts []string           `json:"allowed_download_hosts"`
	CacheTTL             configkit.Duration `json:"cache_ttl"`
	RequestTimeout       configkit.Duration `json:"request_timeout"`
	MaxIndexBytes        int64              `json:"max_index_bytes"`
	MaxArchiveBytes      int64              `json:"max_archive_bytes"`
}

func Default() *Config {
	return &Config{
		Enabled:  true,
		IndexURL: DefaultIndexURL,
		AllowedDownloadHosts: []string{
			"raw.githubusercontent.com",
			"github.com",
			"objects.githubusercontent.com",
			"release-assets.githubusercontent.com",
		},
		CacheTTL:        DefaultCacheTTL,
		RequestTimeout:  DefaultRequestTimeout,
		MaxIndexBytes:   DefaultMaxIndexBytes,
		MaxArchiveBytes: DefaultMaxArchiveBytes,
	}
}

func (c *Config) EffectiveSignatureURL() string {
	if c == nil {
		return ""
	}
	if strings.TrimSpace(c.SignatureURL) != "" {
		return strings.TrimSpace(c.SignatureURL)
	}
	if strings.TrimSpace(c.IndexURL) == "" {
		return ""
	}
	return strings.TrimSpace(c.IndexURL) + ".sig"
}

func (c *Config) Validate() error {
	if c == nil || !c.Enabled {
		return nil
	}
	var problems []error

	allowed := make(map[string]struct{}, len(c.AllowedDownloadHosts))
	if len(c.AllowedDownloadHosts) == 0 {
		problems = append(problems, configkit.Invalid("allowed_download_hosts", "must list at least one allowed download hostname"))
	}
	for i, host := range c.AllowedDownloadHosts {
		field := fmt.Sprintf("allowed_download_hosts[%d]", i)
		if !isValidAllowedHost(host) {
			problems = append(problems, configkit.Invalid(field, "must be a lowercase DNS hostname without wildcards, ports, or IP literals"))
			continue
		}
		allowed[host] = struct{}{}
	}

	if err := validateRegistryURL("index_url", c.IndexURL, allowed); err != nil {
		problems = append(problems, err)
	}
	if strings.TrimSpace(c.SignatureURL) != "" {
		if err := validateRegistryURL("signature_url", c.SignatureURL, allowed); err != nil {
			problems = append(problems, err)
		}
	}

	if _, err := EffectiveKeys(c.PublicKeys); err != nil {
		problems = append(problems, configkit.Invalid("public_keys", err.Error()))
	}

	if c.CacheTTL < 0 || c.CacheTTL > MaxCacheTTL {
		problems = append(problems, configkit.Invalid("cache_ttl", "must be between 0s and 24h"))
	}
	if c.RequestTimeout < MinRequestTimeout || c.RequestTimeout > MaxRequestTimeout {
		problems = append(problems, configkit.Invalid("request_timeout", "must be between 5s and 5m"))
	}
	if c.MaxIndexBytes < MinMaxIndexBytes || c.MaxIndexBytes > MaxMaxIndexBytes {
		problems = append(problems, configkit.Invalid("max_index_bytes", "must be between 65536 and 16777216 bytes"))
	}
	if c.MaxArchiveBytes < MinMaxArchiveBytes || c.MaxArchiveBytes > MaxMaxArchiveBytes {
		problems = append(problems, configkit.Invalid("max_archive_bytes", "must be between 1048576 and 134217728 bytes"))
	}

	return errors.Join(problems...)
}

func isValidAllowedHost(host string) bool {
	if host == "" || len(host) > 253 || strings.ContainsAny(host, "*: \t\r\n/") {
		return false
	}
	if net.ParseIP(host) != nil {
		return false
	}
	return dnsHostnamePattern.MatchString(host)
}

func validateRegistryURL(field, raw string, allowed map[string]struct{}) error {
	if strings.TrimSpace(raw) == "" {
		return configkit.Invalid(field, "must not be empty when registry.enabled is true")
	}
	if err := egress.ValidateDestinationShape(raw); err != nil {
		return configkit.Invalid(field, err.Error())
	}
	u, err := url.Parse(raw)
	if err != nil {
		return configkit.Invalid(field, "must be a valid https URL")
	}
	host := strings.ToLower(u.Hostname())
	if _, ok := allowed[host]; !ok {
		return configkit.Invalid(field, fmt.Sprintf("host %q must appear in allowed_download_hosts", host))
	}
	return nil
}
